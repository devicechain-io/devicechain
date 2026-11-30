// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"strings"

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
//  3. The four Secrets dcctl wrote for it. The migrate document carries the instance owner's
//     database credential, so leaving it for an area nothing runs is a credential with no
//     consumer. Only a Secret THIS instance's dcctl generation wrote is deleted.
//
// The area's schema and rows are not on the list, and nothing here can reach them.

// disabledAreaSecretNames is the four Secrets dcctl writes for an area-bound area: its mint
// credential, its database login, and its runtime and migrate configuration documents.
func disabledAreaSecretNames(instance, area string) []string {
	return []string{
		areaMintSecretName(instance, area),
		areaDatabaseSecretName(instance, area),
		areaConfigSecretName(instance, area, config.PurposeRuntime),
		areaConfigSecretName(instance, area, config.PurposeMigrate),
	}
}

// areaHookSelector selects the migration Job (and its pods) of one area of one instance: the
// labels the chart stamps on both (templates/area-migrate-job.yaml).
func areaHookSelector(instance, area string) string {
	return fmt.Sprintf("devicechain.io/instance=%s,devicechain.io/component=area-migrate,devicechain.io/area=%s",
		instance, area)
}

// presentAreaSecrets reads the area's four Secrets and returns the ones that exist, refusing
// (nothing deleted) when any of them is not this instance's generation's own.
//
// 🔴 A SECRET dcctl DID NOT WRITE IS NOT DELETED. The mint Secret may be an operator's own
// credential (the refusal in ensureAreaMintSecrets invites exactly that), and a Secret left
// by a previous generation of an instance of the same name is not this one's to remove either:
// the same test every other dcctl-written credential is held to (foreignReason).
func presentAreaSecrets(ctx context.Context, typed kubernetes.Interface, st *State, area string) ([]string, error) {
	ns := InstanceNamespace(st.Instance)
	var present []string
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
				"this instance's dcctl did not write; nothing has been deleted", ns, name, area, reason)
		}
		present = append(present, name)
	}
	return present, nil
}

// failedAreaHooks lists the area's retained FAILED migration Jobs and the pods it left
// (Failed or Succeeded; a running or pending one is somebody's live work and is left alone).
func failedAreaHooks(ctx context.Context, typed kubernetes.Interface, instance, area string) (jobs, pods []string, err error) {
	ns := InstanceNamespace(instance)
	sel := metav1.ListOptions{LabelSelector: areaHookSelector(instance, area)}
	js, err := typed.BatchV1().Jobs(ns).List(ctx, sel)
	if err != nil {
		return nil, nil, fmt.Errorf("listing the migration Jobs of area %s: %w", area, err)
	}
	for _, j := range js.Items {
		if jobFailed(&j) {
			jobs = append(jobs, j.Name)
		}
	}
	ps, err := typed.CoreV1().Pods(ns).List(ctx, sel)
	if err != nil {
		return nil, nil, fmt.Errorf("listing the migration pods of area %s: %w", area, err)
	}
	for _, p := range ps.Items {
		if p.Status.Phase == corev1.PodFailed || p.Status.Phase == corev1.PodSucceeded {
			pods = append(pods, p.Name)
		}
	}
	return jobs, pods, nil
}

// removeFailedAreaHooks deletes what failedAreaHooks found and returns one action line for
// each kind that had something.
func removeFailedAreaHooks(ctx context.Context, typed kubernetes.Interface, instance, area string) ([]string, error) {
	jobs, pods, err := failedAreaHooks(ctx, typed, instance, area)
	if err != nil {
		return nil, err
	}
	ns := InstanceNamespace(instance)
	var actions []string
	bg := metav1.DeletePropagationBackground
	for _, name := range jobs {
		err := typed.BatchV1().Jobs(ns).Delete(ctx, name, metav1.DeleteOptions{PropagationPolicy: &bg})
		if err != nil && !apierrors.IsNotFound(err) {
			return actions, fmt.Errorf("deleting the failed migration Job %s/%s: %w", ns, name, err)
		}
	}
	if len(jobs) > 0 {
		actions = append(actions, "deleted the retained failed migration Job "+strings.Join(jobs, ", "))
	}
	for _, name := range pods {
		err := typed.CoreV1().Pods(ns).Delete(ctx, name, metav1.DeleteOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return actions, fmt.Errorf("deleting the migration pod %s/%s: %w", ns, name, err)
		}
	}
	if len(pods) > 0 {
		actions = append(actions, "deleted the migration pod "+strings.Join(pods, ", "))
	}
	return actions, nil
}

// removeAreaSecrets deletes the area's Secrets that exist and returns the action line. Ownership
// is judged again here, over the whole set, before the first delete: a Secret that appeared or
// changed hands since the precheck refuses the run with nothing deleted.
func removeAreaSecrets(ctx context.Context, typed kubernetes.Interface, st *State, area string) ([]string, error) {
	present, err := presentAreaSecrets(ctx, typed, st, area)
	if err != nil {
		return nil, err
	}
	ns := InstanceNamespace(st.Instance)
	for _, name := range present {
		err := typed.CoreV1().Secrets(ns).Delete(ctx, name, metav1.DeleteOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("deleting Secret %s/%s: %w", ns, name, err)
		}
	}
	if len(present) == 0 {
		return nil, nil
	}
	return []string{"deleted the Secrets " + strings.Join(present, ", ")}, nil
}

// upgradeDatabaseSession opens a session as the provisioner on the named database. Indirected
// like upgradeLoginSession, for the same reason; the only caller that asks for a database other
// than "postgres" is the guarded login drop.
var upgradeDatabaseSession = func(ctx context.Context, st *State, database string, fn func(instanceDBQuerier) error) error {
	return withProvisionerSessionOn(ctx, st.KubeContext, st.Install.Outputs.Rdb, database, fn)
}

// precheckAreaRemoval refuses, before the first write, what a disable-area run would otherwise
// refuse after the area was already taken out of the release: a Secret this generation did not
// write, and a database login that is not the one dcctl made, or that owns something. It reads
// and writes nothing. Under --dry-run it reads no database (a session converges the
// provisioner first, which is a write) and says what the real run checks.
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

	hooks, err := removeFailedAreaHooks(ctx, typed, st.Instance, area)
	actions = append(actions, hooks...)
	if err != nil {
		return actions, err
	}

	var roleActions []string
	err = upgradeLoginSession(ctx, st, func(q instanceDBQuerier) error {
		open := func(ctx context.Context, database string, fn func(instanceDBQuerier) error) error {
			return upgradeDatabaseSession(ctx, st, database, fn)
		}
		var rerr error
		roleActions, rerr = dropAreaLoginGuarded(ctx, q, open, st.Instance, area)
		return rerr
	})
	actions = append(actions, roleActions...)
	if err != nil {
		return actions, err
	}

	secrets, err := removeAreaSecrets(ctx, typed, st, area)
	actions = append(actions, secrets...)
	return actions, err
}

// runSettledAreaRemoval is a disable-area run over an instance whose release no longer has the
// area: it re-checks and removes what the area left outside the release, and says "nothing to
// do" when there is none. No version is recorded and no phase is stamped, so a run that finds
// nothing leaves the declaration exactly as it was (the rule the enable-area no-op keeps), and
// the cluster lock is taken only around the cleanup, since that is the only thing it writes.
func runSettledAreaRemoval(ctx context.Context, st *State, typed kubernetes.Interface, take func(context.Context) (*Claim, error)) error {
	area := st.AreaChange.Removed
	if st.DryRun {
		present, err := presentAreaSecrets(ctx, typed, st, area)
		if err != nil {
			return err
		}
		jobs, pods, err := failedAreaHooks(ctx, typed, st.Instance, area)
		if err != nil {
			return err
		}
		wouldDo(fmt.Sprintf("leave the release alone: %s is already out of it", area))
		wouldDo(fmt.Sprintf("remove what is left of %s outside the release: %d failed migration Job(s), %d pod(s), "+
			"the database login %s if it exists, and %d of its Secrets", area, len(jobs), len(pods),
			areaRoleName(st.Instance, area), len(present)))
		return nil
	}
	claim, err := take(ctx)
	if err != nil {
		return err
	}
	defer giveBackUpgradeClaim(ctx, claim)

	actions, err := cleanupDisabledArea(ctx, typed, st)
	if err != nil {
		return err
	}
	if len(actions) == 0 {
		sayAreaRemovalSettled(out(ctx), area, st.Instance)
		return nil
	}
	fmt.Println(color.HiGreenString("\nArea disabled."))
	sayAreaRemovalDone(out(ctx), st, actions)
	return nil
}

// beginAreaRemoval is the opening of a disable-area run, up to the first write: it says what was
// asked, makes the refusals that can be made while the area is still deployed (precheckAreaRemoval),
// and, when the release no longer has the area, finishes the run itself (runSettledAreaRemoval).
// finished is true when the run is over and Upgrade should return err.
//
// Its own function so that Upgrade, whose source order the infrastructure and mount gates read,
// keeps one branch per kind of run, and so that the claim a settled run takes is named here.
func beginAreaRemoval(ctx context.Context, st *State, typed kubernetes.Interface, provider Provider, binding ClusterBinding, kubeContext string) (finished bool, err error) {
	fmt.Println(GreenUnderline(fmt.Sprintf(
		"\nDisable %s on instance %q, provider %q", st.AreaChange.Removed, st.Instance, provider.Name())))
	fmt.Printf("  %s %s\n", color.WhiteString("Context:"), color.GreenString(kubeContext))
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
	return true, runSettledAreaRemoval(ctx, st, typed, func(ctx context.Context) (*Claim, error) {
		return takeSettledRemovalClaim(ctx, kubeContext, st.Instance, provider, binding)
	})
}

// takeSettledRemovalClaim is the cluster lock a settled disable-area run holds around its cleanup,
// taken the way an upgrade takes it (and with the same operator check, asked again under it).
func takeSettledRemovalClaim(ctx context.Context, kubeContext, instance string, provider Provider, binding ClusterBinding) (*Claim, error) {
	return takeUpgradeClaim(ctx, kubeContext, instance, func(ctx context.Context) error {
		return requireOperatorFor(ctx, kubeContext, "an upgrade", InstallCommand(provider.Name(), binding))
	})
}
