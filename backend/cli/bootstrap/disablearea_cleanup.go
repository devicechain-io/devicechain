// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/fatih/color"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// What a disabled area leaves behind that Helm never owned, and the order it goes in.
//
//  1. Its RETAINED failed hook Jobs and their pods. The migration Job keeps a failed run so
//     its log can be read (hook-succeeded is the only deletion policy), and removing the area
//     from the rendering does not clean it. A kept pod spec for an area that is off would keep
//     a credential-bearing document mounted.
//  2. Its database login, behind a guard (disablearea_role.go).
//  3. The Secrets dcctl wrote for it. The migrate document carries the instance owner's
//     database credential, so leaving it for an area nothing runs is a credential with no
//     consumer. Only a Secret THIS instance's dcctl generation wrote is deleted.
//
// The area's schema and rows are not on the list, and nothing here can reach them.

// disabledAreaSecretNames lists the Secrets dcctl writes for an area-bound area.
func disabledAreaSecretNames(instance, area string) []string {
	names := []string{
		areaMintSecretName(instance, area),
		areaDatabaseSecretName(instance, area),
		areaConfigSecretName(instance, area, config.PurposeRuntime),
		areaConfigSecretName(instance, area, config.PurposeMigrate),
	}
	if area == "automation" {
		names = append(names, intentEventKeysSecretName(instance))
	}
	return names
}

// areaHookSelector selects the migration Job (and its pods) of one area of one instance: the
// labels the chart stamps on both (templates/area-migrate-job.yaml).
func areaHookSelector(instance, area string) string {
	return fmt.Sprintf("devicechain.io/instance=%s,devicechain.io/component=area-migrate,devicechain.io/area=%s",
		instance, area)
}

// presentAreaSecrets reads the area's Secrets and returns the ones that exist, refusing
// (nothing deleted) when any of them is not this instance's generation's own.
//
// 🔴 A SECRET dcctl DID NOT WRITE IS NOT DELETED. The mint Secret may be an operator's own
// credential (the refusal in ensureAreaMintSecrets invites exactly that), and a Secret left
// by a previous generation of an instance of the same name is not this one's to remove either:
// the same test every other dcctl-written credential is held to (foreignReason).
func presentAreaSecrets(ctx context.Context, typed kubernetes.Interface, st *State, area string) ([]*corev1.Secret, error) {
	ns := InstanceNamespace(st.Instance)
	var present []*corev1.Secret
	for _, name := range disabledAreaSecretNames(st.Instance, area) {
		s, err := typed.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			continue
		case err != nil:
			return nil, fmt.Errorf("reading Secret %s/%s: %w", ns, name, err)
		}
		if reason := foreignReason(readOwnership(s), instanceOwner(st.Instance, st.InstanceUID)); reason != "" {
			return nil, fmt.Errorf("Secret %s/%s belongs to area %s, but %s. Refusing to delete a Secret "+
				"this instance's dcctl did not write; no Secret has been deleted", ns, name, area, reason)
		}
		present = append(present, s)
	}
	return present, nil
}

// failedAreaHooks lists the area's retained FAILED migration Jobs and the pods it left
// (Failed or Succeeded; a running or pending one is somebody's live work and is left alone).
func failedAreaHooks(ctx context.Context, typed kubernetes.Interface, instance, area string) (jobs, pods []metav1.ObjectMeta, err error) {
	ns := InstanceNamespace(instance)
	sel := metav1.ListOptions{LabelSelector: areaHookSelector(instance, area)}
	js, err := typed.BatchV1().Jobs(ns).List(ctx, sel)
	if err != nil {
		return nil, nil, fmt.Errorf("listing the migration Jobs of area %s: %w", area, err)
	}
	for _, j := range js.Items {
		if jobFailed(&j) {
			jobs = append(jobs, j.ObjectMeta)
		}
	}
	ps, err := typed.CoreV1().Pods(ns).List(ctx, sel)
	if err != nil {
		return nil, nil, fmt.Errorf("listing the migration pods of area %s: %w", area, err)
	}
	for _, p := range ps.Items {
		if p.Status.Phase == corev1.PodFailed || p.Status.Phase == corev1.PodSucceeded {
			pods = append(pods, p.ObjectMeta)
		}
	}
	return jobs, pods, nil
}

// removeFailedAreaHooks deletes what failedAreaHooks found and returns one action line for
// each kind that had something.
func removeFailedAreaHooks(ctx context.Context, typed kubernetes.Interface, st *State, area string) ([]string, error) {
	jobs, pods, err := failedAreaHooks(ctx, typed, st.Instance, area)
	if err != nil {
		return nil, err
	}
	ns := InstanceNamespace(st.Instance)
	var actions []string
	bg := metav1.DeletePropagationBackground
	var jobNames, podNames []string
	for _, job := range jobs {
		if err := stillHoldsTheCluster(ctx, st, "deleting failed migration Job "+job.Name); err != nil {
			return actions, err
		}
		err := typed.BatchV1().Jobs(ns).Delete(ctx, job.Name, metav1.DeleteOptions{
			PropagationPolicy: &bg, Preconditions: deletePreconditions(job),
		})
		if err != nil && !apierrors.IsNotFound(err) {
			return actions, fmt.Errorf("deleting the failed migration Job %s/%s: %w", ns, job.Name, err)
		}
		jobNames = append(jobNames, job.Name)
	}
	if len(jobNames) > 0 {
		actions = append(actions, "deleted the retained failed migration Job "+strings.Join(jobNames, ", "))
	}
	for _, pod := range pods {
		if err := stillHoldsTheCluster(ctx, st, "deleting migration pod "+pod.Name); err != nil {
			return actions, err
		}
		err := typed.CoreV1().Pods(ns).Delete(ctx, pod.Name, metav1.DeleteOptions{Preconditions: deletePreconditions(pod)})
		if err != nil && !apierrors.IsNotFound(err) {
			return actions, fmt.Errorf("deleting the migration pod %s/%s: %w", ns, pod.Name, err)
		}
		podNames = append(podNames, pod.Name)
	}
	if len(podNames) > 0 {
		actions = append(actions, "deleted the migration pod "+strings.Join(podNames, ", "))
	}
	return actions, nil
}

func deletePreconditions(meta metav1.ObjectMeta) *metav1.Preconditions {
	return &metav1.Preconditions{UID: &meta.UID, ResourceVersion: &meta.ResourceVersion}
}

// removeAreaSecrets deletes the area's Secrets that exist and returns the action line. Ownership
// is judged again here, over the whole set, before the first delete: a Secret that appeared or
// changed hands since the precheck refuses the run with no Secret deleted.
//
// 🔴 EACH DELETE NAMES THE OBJECT THAT WAS JUDGED (its UID and resourceVersion, as preconditions).
// A delete by name alone removes whatever holds the name when it arrives: a Secret replaced by
// an operator's own between the read and the delete would be judged as dcctl's and deleted as
// theirs. The API server refuses the delete instead, and the run stops saying which.
func removeAreaSecrets(ctx context.Context, typed kubernetes.Interface, st *State, area string) ([]string, error) {
	present, err := presentAreaSecrets(ctx, typed, st, area)
	if err != nil {
		return nil, err
	}
	ns := InstanceNamespace(st.Instance)
	var deleted []string
	said := func() []string {
		if len(deleted) == 0 {
			return nil
		}
		return []string{"deleted the Secrets " + strings.Join(deleted, ", ")}
	}
	for _, sec := range present {
		if err := stillHoldsTheCluster(ctx, st, "deleting Secret "+sec.Name); err != nil {
			return said(), err
		}
		err := typed.CoreV1().Secrets(ns).Delete(ctx, sec.Name, metav1.DeleteOptions{
			Preconditions: deletePreconditions(sec.ObjectMeta),
		})
		switch {
		case apierrors.IsNotFound(err):
			continue
		case apierrors.IsConflict(err):
			return said(), fmt.Errorf("Secret %s/%s changed after this run read it, so it is not the Secret that was "+
				"checked to be this instance's and it has not been deleted. Run disable-area again: %w", ns, sec.Name, err)
		case err != nil:
			return said(), fmt.Errorf("deleting Secret %s/%s: %w", ns, sec.Name, err)
		}
		deleted = append(deleted, sec.Name)
	}
	return said(), nil
}

// upgradeDatabaseSession opens a session as the provisioner on the named database. Indirected
// like upgradeLoginSession, for the same reason; the only caller that asks for a database other
// than "postgres" is the guarded login drop.
var upgradeDatabaseSession = func(ctx context.Context, st *State, database string, fn func(instanceDBQuerier) error) error {
	return withProvisionerSessionOn(ctx, st, st.Install.Outputs.Rdb, database, fn)
}

// precheckAreaRemoval refuses, before the first write, what a disable-area run would otherwise
// refuse after the area was already taken out of the release: a Secret this generation did not
// write. It reads and writes nothing. The database login's half (one that is not the one dcctl
// made, or that owns something) is precheckAreaRemovalLogin, asked under the cluster lock, because
// opening a session converges the provisioner role, a write. Under --dry-run it reads no database
// and says what the real run checks.
func precheckAreaRemoval(ctx context.Context, typed kubernetes.Interface, st *State) error {
	area := st.AreaChange.Removed
	if _, err := presentAreaSecrets(ctx, typed, st, area); err != nil {
		return err
	}
	if st.DryRun {
		wouldDo(fmt.Sprintf("check that the database login %s is the one dcctl made and owns nothing, and refuse "+
			"before any change if it does", areaRoleName(st.Instance, area)))
		return nil
	}
	return nil
}

// precheckAreaRemovalLogin is the database half of precheckAreaRemoval, asked once the cluster lock
// is held and before the first write to the instance: the session it opens converges the
// provisioner role first, a write to the shared store that must not be made by a run that does not
// hold the lock. Not asked under --dry-run, which opens no session.
func precheckAreaRemovalLogin(ctx context.Context, st *State) error {
	if err := stillHoldsTheCluster(ctx, st, "checking the area's database login"); err != nil {
		return err
	}
	area := st.AreaChange.Removed
	doing("checking the area's database login")
	err := upgradeLoginSession(ctx, st, func(q instanceDBQuerier) error {
		role, found, err := validateAreaLoginForDrop(ctx, q, st.Instance, area)
		if err != nil || !found {
			return err
		}
		return refuseIfAreaLoginOwns(ctx, q, role)
	})
	if err != nil {
		return fail("checking the area's database login", err)
	}
	done()
	return nil
}

// cleanupDisabledArea removes what a disabled area left outside the release, in the order the
// block comment at the top of this file gives, and returns one line per thing it actually did.
// A run with nothing to remove returns no actions and writes nothing: that is how a second
// disable-area is known to be a no-op.
func cleanupDisabledArea(ctx context.Context, typed kubernetes.Interface, st *State) ([]string, error) {
	area := st.AreaChange.Removed
	// Judged first, over every Secret, so a foreign one refuses the run before the login is
	// touched: nothing is deleted, nothing is dropped.
	if _, err := presentAreaSecrets(ctx, typed, st, area); err != nil {
		return nil, err
	}
	var actions []string

	// 🔴 EVERY BATCH OF THE CLEANUP ASKS THE LOCK AGAIN (hooks, then the login, then the Secrets):
	// each is a write, and the login session between them can take a while.
	if err := stillHoldsTheCluster(ctx, st, "removing the area's failed migration Jobs"); err != nil {
		return actions, err
	}
	hooks, err := removeFailedAreaHooks(ctx, typed, st, area)
	actions = append(actions, hooks...)
	if err != nil {
		return actions, err
	}

	if err := stillHoldsTheCluster(ctx, st, "dropping the area's database login"); err != nil {
		return actions, err
	}
	var roleActions []string
	err = upgradeLoginSession(ctx, st, func(q instanceDBQuerier) error {
		confirm := lockFence(st, "changing the area's database login")
		unlock, err := lockLoginChanges(ctx, q, confirm)
		if err != nil {
			return err
		}
		defer unlock()
		open := func(ctx context.Context, database string, fn func(instanceDBQuerier) error) error {
			return upgradeDatabaseSession(ctx, st, database, func(s instanceDBQuerier) error {
				return fn(fencedLoginSession{s, confirm})
			})
		}
		var rerr error
		roleActions, rerr = dropAreaLoginGuarded(ctx, fencedLoginSession{q, confirm}, open, st.Instance, area)
		return rerr
	})
	actions = append(actions, roleActions...)
	if err != nil {
		return actions, err
	}

	if err := stillHoldsTheCluster(ctx, st, "removing the area's Secrets"); err != nil {
		return actions, err
	}
	secrets, err := removeAreaSecrets(ctx, typed, st, area)
	actions = append(actions, secrets...)
	return actions, err
}

// removalStopped is the error of a cleanup that stopped part-way, with what it had already done
// said after it: a run that refuses after it switched a login to NOLOGIN or deleted a failed
// Job has changed something, and the operator is told exactly what.
func removalStopped(err error, actions []string) error {
	if err == nil || len(actions) == 0 {
		return err
	}
	return fmt.Errorf("%w\n  Before it stopped, this run: %s", err, strings.Join(actions, "; "))
}

// areaRemovalSettled is whether a declaration says the area's removal finished: the area is not
// declared on top of the profile, and the last run over the instance ended Ready.
func areaRemovalSettled(inst *v1beta1.Instance, area string) bool {
	if inst == nil || inst.Annotations[v1beta1.AnnotationPhase] != v1beta1.PhaseReady {
		return false
	}
	for _, a := range inst.Spec.ExtraFunctionalAreas {
		if strings.TrimSpace(a) == area {
			return false
		}
	}
	return true
}

// areaLeftInRelease names what of the area the CLUSTER still runs: its Deployment, any of its
// pods, and user-management's mount of its mint credential. Empty means the release no longer
// has the area.
//
// 🔴 THE DECLARATION IS NOT THE RELEASE. "Not declared, last run Ready" is what a finished
// disable leaves, and it is also what a declaration edited by hand, restored from a backup, or
// written by a run whose Helm step was rolled back leaves over a release that still runs the
// area. Dropping the login and deleting the Secrets of an area whose pods are running takes a
// live service's credentials away, so the settled path asks the cluster before it does.
// A user-management Deployment that cannot be found is not an instance at rest either.
func areaLeftInRelease(ctx context.Context, typed kubernetes.Interface, instance, area string) ([]string, error) {
	ns := InstanceNamespace(instance)
	var left []string
	switch _, err := typed.AppsV1().Deployments(ns).Get(ctx, area, metav1.GetOptions{}); {
	case err == nil:
		left = append(left, fmt.Sprintf("the Deployment %s/%s", ns, area))
	case !apierrors.IsNotFound(err):
		return nil, fmt.Errorf("reading the Deployment %s/%s: %w", ns, area, err)
	}
	pods, err := typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: fmt.Sprintf(
		"devicechain.io/instance=%s,devicechain.io/functional-area=%s", instance, area)})
	if err != nil {
		return nil, fmt.Errorf("listing the pods of area %s: %w", area, err)
	}
	if n := len(pods.Items); n > 0 {
		left = append(left, fmt.Sprintf("%d pod(s) of the area", n))
	}
	um := string(functionalarea.UserManagement)
	switch d, err := typed.AppsV1().Deployments(ns).Get(ctx, um, metav1.GetOptions{}); {
	case apierrors.IsNotFound(err):
		left = append(left, fmt.Sprintf("no Deployment %s/%s to read the mounts of", ns, um))
	case err != nil:
		return nil, fmt.Errorf("reading the Deployment %s/%s: %w", ns, um, err)
	default:
		for _, v := range d.Spec.Template.Spec.Volumes {
			if v.Name == "mint-"+area {
				left = append(left, fmt.Sprintf("%s's mount of the area's mint credential", um))
			}
		}
	}
	return left, nil
}

// runSettledAreaRemoval is a disable-area run over an instance whose declaration says the area is
// already out: it re-checks and removes what the area left outside the release, and says "nothing
// to do" when there is none. No version is recorded and no phase is stamped, so a run that finds
// nothing leaves the declaration exactly as it was (the rule the enable-area no-op keeps), and
// the cluster lock is taken only around the cleanup, since that is the only thing it writes.
//
// 🔴 THE DECLARATION IS BELIEVED ONLY AFTER THE CLUSTER AGREES, UNDER THE LOCK. The declaration
// this run read was read before the lock, and it is evidence of what was asked for, not of what
// is running (areaLeftInRelease). So, holding the lock, the declaration is read again (a change
// since the first read refuses the run, nothing changed) and the cluster is asked whether the
// area is really gone. If it is not, finished is false: nothing was removed here, and the caller
// runs the whole disable, which takes the area out of the release before it removes anything.
func runSettledAreaRemoval(
	ctx context.Context, st *State, typed kubernetes.Interface,
	take func(context.Context) (*Claim, error),
	reread func(context.Context) (*v1beta1.Instance, error),
) (finished bool, err error) {
	area := st.AreaChange.Removed
	disagrees := func(left []string) {
		out(ctx).printf("  %s the declaration says %s is off, but the cluster still has %s. Running the whole disable.\n",
			color.YellowString("Note:"), area, strings.Join(left, ", "))
	}
	if st.DryRun {
		left, err := areaLeftInRelease(ctx, typed, st.Instance, area)
		if err != nil {
			return true, err
		}
		if len(left) > 0 {
			disagrees(left)
			return false, nil
		}
		present, err := presentAreaSecrets(ctx, typed, st, area)
		if err != nil {
			return true, err
		}
		jobs, pods, err := failedAreaHooks(ctx, typed, st.Instance, area)
		if err != nil {
			return true, err
		}
		wouldDo(fmt.Sprintf("leave the release alone: %s is already out of it", area))
		wouldDo(fmt.Sprintf("remove what is left of %s outside the release: %d failed migration Job(s), %d pod(s), "+
			"the database login %s if it exists, and %d of its Secrets", area, len(jobs), len(pods),
			areaRoleName(st.Instance, area), len(present)))
		return true, nil
	}
	claim, err := take(ctx)
	if err != nil {
		return true, err
	}
	defer giveBackUpgradeClaim(ctx, claim)
	// The fences inside the cleanup read the claim from the state; it is put back to nothing
	// before the lock is given back, so a run that falls through to the whole disable never
	// asks a released claim.
	st.Claim = claim
	defer func() { st.Claim = nil }()

	inst, err := reread(ctx)
	if err != nil {
		return true, fmt.Errorf("reading the declaration of instance %q again under the cluster lock: %w", st.Instance, err)
	}
	if !areaRemovalSettled(inst, area) {
		return true, fmt.Errorf("the declaration of instance %q changed while this run was starting: it no longer "+
			"says that %s is off and that the last run ended Ready. Nothing has been changed; run disable-area again",
			st.Instance, area)
	}
	left, err := areaLeftInRelease(ctx, typed, st.Instance, area)
	if err != nil {
		return true, err
	}
	if len(left) > 0 {
		disagrees(left)
		return false, nil
	}

	// The database login is judged under the lock, once the cluster has agreed the area is gone and
	// before anything is removed, as the plain disable judges it before its first write.
	if err := precheckAreaRemovalLogin(ctx, st); err != nil {
		return true, err
	}

	actions, err := cleanupDisabledArea(ctx, typed, st)
	if err != nil {
		return true, removalStopped(err, actions)
	}
	if len(actions) == 0 {
		sayAreaRemovalSettled(out(ctx), area, st.Instance)
		return true, nil
	}
	fmt.Println(color.HiGreenString("\nArea disabled."))
	sayAreaRemovalDone(out(ctx), st, actions)
	return true, nil
}

// beginAreaRemoval is the opening of a disable-area run, up to the first write: it says what was
// asked, makes the refusals that can be made while the area is still deployed (precheckAreaRemoval),
// and, when the declaration says the area is already out and the cluster agrees, finishes the run
// itself (runSettledAreaRemoval). finished is true when the run is over and Upgrade should return
// err.
//
// Its own function so that Upgrade, whose source order the infrastructure and mount gates read,
// keeps one branch per kind of run, and so that the claim a settled run takes is named here.
func beginAreaRemoval(ctx context.Context, st *State, typed kubernetes.Interface, provider Provider, binding ClusterBinding, kubeContext string) (finished bool, err error) {
	fmt.Println(GreenUnderline(fmt.Sprintf(
		"\nDisable %s on instance %q, provider %q", st.AreaChange.Removed, st.Instance, provider.Name())))
	announceUpgradeContext(kubeContext)
	sayAreaRemoval(out(ctx), st)
	// 🔴 BEFORE THE FIRST WRITE, INCLUDING THE LOCK: a Secret this generation did not write, and a
	// database login that is not dcctl's or owns something, are refused while the area is still
	// deployed and nothing has moved. Asked of a settled run too, so a second disable reads the
	// same state the first left.
	if err := precheckAreaRemoval(ctx, typed, st); err != nil {
		return true, err
	}
	if !st.AreaChange.Settled {
		return false, nil
	}
	finished, err = runSettledAreaRemoval(ctx, st, typed,
		func(ctx context.Context) (*Claim, error) {
			return takeSettledRemovalClaim(ctx, kubeContext, st, provider, binding)
		},
		func(ctx context.Context) (*v1beta1.Instance, error) {
			return readInstanceDeclaration(ctx, kubeContext, st.Instance)
		})
	if err != nil {
		return true, err
	}
	if !finished {
		// The cluster still runs the area: from here this is an ordinary disable.
		st.AreaChange.Settled = false
	}
	return finished, nil
}

// takeSettledRemovalClaim is the cluster lock a settled disable-area run holds around its cleanup,
// taken the way an upgrade takes it, with the same rechecks asked again under it: the operator,
// and a Helm release left pending. 🔴 THIS RUN NEVER REACHES THE UPGRADE'S OWN LOCK, so a release
// that went pending between Upgrade's first check and this lock is caught here or not at all, and
// the cleanup that follows drops the area's database login and deletes its Secrets.
func takeSettledRemovalClaim(ctx context.Context, kubeContext string, st *State, provider Provider, binding ClusterBinding) (*Claim, error) {
	return takeUpgradeClaim(ctx, kubeContext, st.Instance, func(ctx context.Context) error {
		if err := requireOperatorFor(ctx, kubeContext, "an upgrade", InstallCommand(provider.Name(), binding)); err != nil {
			return err
		}
		if err := precheckPendingRelease(st); err != nil {
			return err
		}
		return refusePendingOperationFor(ctx, kubeContext, st.Instance, "an area removal")
	})
}
