// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"syscall"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dcctl/dcdir"
	"github.com/fatih/color"
)

// errDestroyAborted signals that the OPERATOR declined, as distinct from a completed
// operation. They are different outcomes and used to be the same return value, which let
// a declined uninstall fall through to deleting the instance's local state.
var errDestroyAborted = errors.New("aborted by operator")

// DestroyOptions drives an instance destroy.
type DestroyOptions struct {
	Options
	bindingSource BindingSource
	// WithoutState removes the instance without running `tofu destroy` over its
	// infrastructure state: the chart release, the database and login, and the
	// namespace. For an instance whose state is lost, or cannot be destroyed from.
	WithoutState bool
	// KeepBackups keeps the instance's event-store backups in the cluster's in-cluster
	// object store, which destroy otherwise removes once the instance is gone. Backups in
	// an object store the operator supplied are never removed either way.
	KeepBackups bool
}

// Destroy removes one DeviceChain instance — the inverse of bootstrap: its Helm release,
// its own infrastructure (`tofu destroy` over the instance root), its database and login
// on the shared relational store, its namespace, its event-store backups in the cluster's
// in-cluster object store (never in one the operator supplied; kept with --keep-backups),
// and its local state (root-key escrow spared).
//
// 🔴 IT NEVER DELETES THE CLUSTER, OR ANYTHING ELSE THE CLUSTER'S OTHER INSTANCES SHARE.
// A cluster holds many instances and the prerequisites `dcctl install` put there serve
// all of them, so no single instance's teardown may take them down — whether or not dcctl
// created the cluster. Deleting a cluster is done with the tool that made it.
func Destroy(ctx context.Context, provider Provider, opts DestroyOptions) error {
	if err := ValidateDestroyableInstanceName(opts.Instance); err != nil {
		return err
	}
	fmt.Println(GreenUnderline(fmt.Sprintf("\nDestroy instance %q on provider %q", opts.Instance, provider.Name())))

	binding, source := ResolveBinding(opts.Options)
	opts.bindingSource = source
	announceBinding(binding, source, opts.Instance)
	if err := refuseUnreadable(source, opts.Instance); err != nil {
		return err
	}
	if err := RefuseConflictingContext(source, binding, opts.KubeContext, opts.Instance); err != nil {
		return err
	}

	// 🔴 THE DRY-RUN GUARD SITS ABOVE EVERY BRANCH, AND IT MUST. An earlier version of
	// this function put the adopted branch first and the guard after it, so
	// `--dry-run` on any instance bootstrapped with --kube-context fell into the adopted
	// path and REMOVED ~/.devicechain/instances/<instance> — tfstate and all — under a flag whose
	// entire promise is "print what would happen without destroying anything". A flag
	// that destroys is worse than no flag.
	if opts.DryRun {
		infra := "run tofu destroy over the instance's infrastructure state (its broker and event store) — " +
			"skipped when that state lists nothing, and refused before anything is changed when the state " +
			"cannot be read, still holds the cluster prerequisites, or is missing or empty while a broker or " +
			"event store is running — then "
		if opts.WithoutState {
			infra = "SKIP tofu destroy (--without-state), "
		}
		// Two values, not one repeated: the namespace this would delete comes through
		// InstanceNamespace, the local state directory is named for the instance itself.
		backups := "remove the instance's event-store backups from the cluster's in-cluster object store " +
			"(never from an object store you supplied), "
		if opts.KeepBackups {
			backups = "KEEP the instance's event-store backups (--keep-backups), "
		}
		wouldDo(fmt.Sprintf(
			"uninstall the instance release, %sdrop its database and login from the shared relational store, "+
				"delete namespace %s and wait until it is gone, %sand remove ~/.devicechain/instances/%s "+
				"(root-key escrow kept), LEAVING cluster %s running",
			infra, InstanceNamespace(opts.Instance), backups, opts.Instance, binding.describe()))
		return nil
	}

	// 🔴 THE ORDER MATTERS, AND GETTING IT WRONG RE-CREATES THE ORPHAN. A cluster is very
	// often ALREADY GONE — a rig deletes its own cluster on the way out and leaves the
	// instance's state behind, which is how nine orphaned directories accumulated.
	// Uninstalling first would then fail on an unreachable cluster and abort before the
	// state was cleared, so the one command that could tidy up would refuse to, for
	// exactly the instances that need it.
	//
	// So: ask first. Cluster gone ⇒ there is nothing to uninstall and clearing the state
	// is the whole job. Cluster present ⇒ uninstall, and a failure there is REAL — the
	// instance is still deployed, so the state must survive to describe it, and the error
	// is returned rather than swallowed.
	//
	// 🔴 ONLY A RECORDED BINDING WHOSE RECORDED CONTEXT NO LONGER ANSWERS MAY BE DECLARED
	// GONE. For a binding carrying no cluster name, ClusterExists falls back to "is this
	// context still in kubeconfig", and a kubeconfig entry's absence is not a cluster's
	// absence. A GUESSED binding (no record), or one named only by --kube-context, is no
	// evidence either: a live instance installed into a cluster of another name would
	// lose its tfstate on that reading. And kind's listing is only what the Docker daemon
	// kind reaches can see, so even a recorded binding is declared gone only after its
	// recorded context fails to answer (corroborateClusterGone). Every other binding
	// skips the shortcut and goes through the uninstall, which fails loudly if the
	// cluster really is unreachable.
	if source == BindingFromRecord && binding.Cluster != "" {
		exists, err := provider.ClusterExists(ctx, binding)
		if err != nil {
			return fail("checking whether the cluster exists", err)
		}
		if !exists {
			gone, err := corroborateClusterGone(ctx, binding)
			if err != nil {
				return err
			}
			if !gone {
				fmt.Println(color.YellowString("kind's listing disagrees with the recorded context %s, which still answers; continuing uninstall.", operatorValue(binding.KubeContext)))
			}
			exists = !gone
		}
		if !exists {
			fmt.Println(color.YellowString(
				"Cluster %s is not there any more — nothing to uninstall. Clearing local state only.", binding.describe()))
			if err := removeInstanceState(opts); err != nil {
				return err
			}
			if err := removeGoneClusterState(binding); err != nil {
				return err
			}
			// 🔴 NOT "destroyed". "Destroyed" over a cluster nobody touched is precisely
			// the sentence this command was first fixed for.
			fmt.Println(color.HiGreenString("\nInstance %q removed; its cluster %s was already gone.",
				opts.Instance, binding.describe()))
			return nil
		}
	}

	opts.KubeContext = binding.KubeContext
	operationCtx, cancelOperationCheck := context.WithTimeout(ctx, 10*time.Second)
	operationErr := pendingOperationForDestroy(operationCtx, opts.KubeContext, opts.Instance, "a destroy")
	cancelOperationCheck()
	if operationErr != nil {
		return destroyBindingError(operationErr, source, opts.Instance)
	}

	// 🔴 THE STATE REFUSALS COME BEFORE THE FIRST CHANGE — before the prompt, the lock and
	// the uninstall — because a refusal after any of them has already removed part of what
	// it refuses to remove, and cannot truthfully say otherwise. See
	// refuseUndestroyableInstance.
	stateHasResources := false
	if opts.WithoutState {
		// 🔴 A STATE THAT CANNOT BE READ IS WARNED ABOUT TOO. The override exists for a
		// state that is lost or unusable, and an unparseable one is exactly that — so it
		// proceeds, but it does not proceed silently over a record it never looked into.
		// (A pre-split state needs no clause of its own: every address it is fenced on is a
		// managed resource, so it always counts one — withoutStateWarning names it.)
		st, err := readInstanceRootState(opts.Instance)
		if err != nil || st.Resources > 0 {
			fmt.Println(withoutStateWarning(opts.Instance, st, err))
		}
	} else {
		var err error
		if stateHasResources, err = refuseUndestroyableInstance(ctx, opts.KubeContext, opts.Instance); err != nil {
			return destroyBindingError(err, source, opts.Instance)
		}
	}

	// 🔴 AND WHICH ARCHIVE IS THIS INSTANCE'S IS READ HERE, BEFORE THE FIRST CHANGE: the
	// only trustworthy record of it is the live event store, which the steps below delete.
	// A failure to read it is not a failure of the destroy — see settleInstanceArchive.
	archive := archivePlan{Action: archiveUnknown}
	if dyn, typed, err := teardownClients(opts.KubeContext); err != nil {
		archive.Reason = fmt.Sprintf("the cluster could not be reached to read where they are (%v)", err)
	} else {
		archive = readArchivePlan(ctx, dyn, typed, opts.Instance, opts.KeepBackups)
	}
	if archive.Action == archiveRemove {
		// Said before anything is changed, and even under --yes, so that a scripted
		// destroy leaves a line naming what it is about to delete.
		fmt.Println(color.YellowString("Its event-store backups at %s in the cluster's in-cluster object store will be "+
			"REMOVED once the instance is gone. Pass --keep-backups to keep them — for example to rebuild this "+
			"instance from them with --restore-tsdb-from.", archive.location()))
	}
	if archive.Snapshots {
		fmt.Println(color.YellowString("Its event store's volume-snapshot base backups are in namespace %s and are "+
			"deleted with it, --keep-backups or not. No restore reads them: --restore-tsdb-from reads the backup "+
			"store's archive, which --keep-backups keeps.", InstanceNamespace(opts.Instance)))
	}

	// 🔴 RETURNING ON AN OUTCOME IS WHAT KEEPS THE CLOSING LINE TRUE. An abort is not a
	// completed uninstall: uninstallInstance once returned nil for both, so declining the
	// confirmation still fell through to removeInstanceState — deleting the tfstate of an
	// instance the operator had just said to leave alone. And the nothing-here outcome has
	// already removed the local state and said what happened; falling through would remove
	// it a second time and then claim a destroy over a cluster nothing touched.
	leftDatabase, leftArchive, err := uninstallInstance(ctx, opts, stateHasResources, archive)
	if err != nil {
		if destroyNeedsNoFurtherWork(err) {
			return nil
		}
		return destroyBindingError(err, source, opts.Instance)
	}
	// LAST, and only here: every failure above returns first, so a destroy that did not
	// finish keeps the state a re-run resumes from.
	if err := removeInstanceState(opts); err != nil {
		return err
	}
	fmt.Println(destroyedLine(opts.Instance, binding.describe(), leftDatabase, leftArchive, opts.WithoutState))
	return nil
}

// kubeContexts is the disk-only context lookup seam used before corroborating loss.
var kubeContexts = KubeContexts

func corroborateClusterGone(ctx context.Context, binding ClusterBinding) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	names, _, err := kubeContexts()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err != nil {
		return false, fail("reading kubeconfig contexts", err)
	}
	for _, name := range names {
		if name != binding.KubeContext {
			continue
		}
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		uid, err := identifyCluster(probe, binding.KubeContext)
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err != nil {
			if clusterUnreachable(err) {
				return true, nil
			}
			return false, fmt.Errorf("recorded context %q answered but its identity could not be read, so local state was kept: %w", binding.KubeContext, err)
		}
		if binding.ClusterUID != "" && uid != binding.ClusterUID {
			return false, fmt.Errorf("recorded context %q answers as a different cluster (UID %q, recorded %q); refusing destroy; local state kept", binding.KubeContext, uid, binding.ClusterUID)
		}
		return false, nil
	}
	return true, nil
}

// clusterUnreachable recognizes transport failures through the identity probe's wrappers.
// The caller must check the parent context before treating a probe timeout as evidence.
func clusterUnreachable(err error) bool {
	var op *net.OpError
	var dns *net.DNSError
	var request *url.Error
	return errors.As(err, &op) || errors.As(err, &dns) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) ||
		errors.Is(err, context.DeadlineExceeded) ||
		(errors.As(err, &request) && request.Timeout())
}

func destroyBindingError(err error, source BindingSource, instance string) error {
	if source != BindingGuessed || errors.Is(err, errDestroyAborted) {
		return err
	}
	return fmt.Errorf("%w\n  dcctl has no record of this instance's cluster, so it will not treat the missing cluster as proof; pass --kube-context to name the cluster, or, if the cluster really is gone, delete ~/.devicechain/instances/%s by hand", err, instance)
}

// destroyedLine is the closing line of a destroy that uninstalled the instance.
func destroyedLine(instance, cluster, leftDatabase, leftArchive string, withoutState bool) string {
	if withoutState {
		// 🔴 NOT GREEN EITHER. Nothing checked that the instance's infrastructure was
		// all in its namespace; the operator asked for that, and the line says so.
		return color.YellowString("\nInstance %q removed WITHOUT tofu destroy (--without-state); cluster %s left running. "+
			"Anything of its infrastructure outside namespace %s was not removed.%s%s",
			instance, cluster, InstanceNamespace(instance), leftDatabaseNote(leftDatabase), leftArchiveNote(leftArchive))
	}
	if leftDatabase != "" || leftArchive != "" {
		// 🔴 NOT GREEN. Something of this instance is still on a shared store, and a
		// closing line that says it is gone is the sentence this command keeps being
		// fixed for.
		return color.YellowString("\nInstance %q uninstalled; cluster %s left running.%s%s",
			instance, cluster, leftDatabaseNote(leftDatabase), leftArchiveNote(leftArchive))
	}
	return color.HiGreenString("\nInstance %q destroyed; cluster %s left running.", instance, cluster)
}

// announceBinding prints where the cluster name came from, and is the reason this whole
// change is not just a bug fix.
//
// 🔴 THE ORIGINAL DEFECT WAS NOT A WRONG ANSWER, IT WAS A CONFIDENT ONE. `destroy` derived
// `kind delete cluster --name <instance>`, kind's delete is idempotent so a cluster that
// does not exist exits 0, and the command printed `Instance "harig" destroyed.` while four
// containers kept running. Nothing in that output distinguished a real teardown from a
// no-op. So every path below names the cluster it is about to act on and says how it knows
// — and the guess says out loud that it is a guess.
// recordedWhere names where an instance is recorded without saying the context twice:
// describe() already reads "(context X)" when no cluster name is recorded.
func recordedWhere(b ClusterBinding) string {
	if b.Cluster == "" {
		return "cluster " + b.describe()
	}
	return fmt.Sprintf("cluster %s (context %s)", operatorValue(b.Cluster), operatorValue(b.KubeContext))
}

func announceBinding(binding ClusterBinding, source BindingSource, instance string) {
	switch source {
	case BindingFromRecord:
		fmt.Println(color.WhiteString("Instance %s is recorded in %s.",
			color.GreenString(instance), color.GreenString("%s", recordedWhere(binding))))
	case BindingFromFlag:
		fmt.Println(color.WhiteString("Targeting context %s, as given.", color.GreenString("%s", operatorValue(binding.KubeContext))))
	case BindingConflict:
		// Refused by RefuseConflictingContext right after; named here so the output says why.
		fmt.Println(color.RedString("--kube-context does not match the cluster instance %q is recorded in (%s).",
			instance, operatorValue(binding.KubeContext)))
	case BindingUnreadable:
		// Handled by refuseUnreadable before anything acts; announced here so the reason
		// appears in the same place as every other source.
		fmt.Println(color.RedString(
			"Instance %q HAS a cluster record and it could not be read.", instance))
	case BindingGuessed:
		fmt.Println(color.YellowString(
			"No record of which cluster instance %q lives in — GUESSING cluster %q (context %s) from its name.\n"+
				"  This instance predates dcctl recording that, or its record was removed. If it was bootstrapped\n"+
				"  with --kube-context, this guess targets the WRONG cluster: pass --kube-context to name the right one.",
			instance, binding.Cluster, operatorValue(binding.KubeContext)))
	}
}

// leftDatabaseNote is the database half of a closing line, empty when it was dropped.
func leftDatabaseNote(leftDatabase string) string {
	if leftDatabase == "" {
		return ""
	}
	return " Its database, if it has one, was LEFT on the shared relational store: " + leftDatabase
}

// leftArchiveNote is the event-store backups half of a closing line, empty when nothing
// of them was left that destroy was meant to remove.
func leftArchiveNote(leftArchive string) string {
	if leftArchive == "" {
		return ""
	}
	return " Its event-store backups " + leftArchive
}

// uninstallInstance removes the instance from its cluster, in this order: the chart
// release, the instance root's infrastructure (`tofu destroy`, unless there is nothing in
// state or the operator said --without-state), its database and login on the shared
// relational store, its namespace — waited on until it is gone — and then its
// event-store backups in the in-cluster object store, as the archive plan says. It returns
// a non-empty reason when the database, or the backups, were left.
func uninstallInstance(ctx context.Context, opts DestroyOptions, stateHasResources bool,
	archive archivePlan) (leftDatabase, leftArchive string, err error) {
	kubeContext := opts.KubeContext
	backups := ""
	switch archive.Action {
	case archiveRemove:
		backups = fmt.Sprintf(", and its backups in the cluster's in-cluster object store (%s) — which is what "+
			"--restore-tsdb-from would rebuild it from; pass --keep-backups to keep them", archive.location())
	case archiveExternal:
		backups = "; its backups in the object store you supplied are kept"
	}
	if !opts.AssumeYes && !confirm(fmt.Sprintf(
		"Destroy instance %q? This deletes the instance and ALL ITS DATA%s; the cluster and its shared prerequisites stay",
		opts.Instance, backups)) {
		fmt.Println(color.YellowString("Aborted."))
		return "", "", errDestroyAborted
	}
	// Lock and intent BEFORE the first deletion. See beginDestroy.
	claim, retractMarker, err := beginDestroy(ctx, kubeContext, opts.Instance)
	if err != nil {
		return "", "", err
	}
	var target destroyTarget
	defer func() { endDestroy(ctx, claim, target, opts.Instance, true, &err) }()
	if err := pendingOperationForDestroy(ctx, kubeContext, opts.Instance, "a destroy"); err != nil {
		retractMarker()
		return "", "", fmt.Errorf("%w: %w", errDestroyPlanStale, err)
	}
	dyn, typed, err := teardownClients(kubeContext)
	if err != nil {
		return "", "", fmt.Errorf("connecting to the cluster for destroy: %w", err)
	}
	target.dyn = dyn
	target.original, err = readInstanceCR(ctx, dyn, opts.Instance)
	if err != nil {
		return "", "", err
	}
	// What was confirmed is bound to the declaration found under the lease. See
	// sameDeclaration. target.original stays nil on a refusal, so nothing is released.
	if err := archive.sameDeclaration(opts.Instance, target.original); err != nil {
		target.original = nil
		retractMarker()
		return "", "", err
	}
	// What was settled is written down before the first change, so a destroy that dies
	// after the event store is gone can still finish the job. See recordedArchiveFile.
	// Under the lease and after the check above, so a refused run records no plan.
	if archive.Action == archiveRemove && !archive.FromRecorded {
		if err := recordArchivePlan(opts.Instance, archive); err != nil {
			fmt.Println(color.YellowString("  warning: could not record which archive this destroy removes (%v); "+
				"if the destroy is interrupted, a re-run will not be able to remove it", err))
		}
	}
	if target.original != nil {
		if err := claim.confirmDestroy(ctx); err != nil {
			return "", "", err
		}
		if err := patchInstancePhase(ctx, dyn, target.original, dcv1beta1.PhaseDestroying, true); err != nil {
			return "", "", err
		}
	}

	doing("uninstalling instance release (Helm)")
	if err := helmUninstall(ctx, kubeContext, opts.Instance, claim.confirmDestroy); err != nil {
		// nil from the outcome is the one non-failure a refusal can resolve to: this
		// instance's release is already gone and the instance still has its footprint
		// here, so this is a resumed destroy and the steps below finish it.
		if err := uninstallOutcome(err, func() error {
			return resolveForeignRelease(ctx, kubeContext, opts, err)
		}); err != nil {
			return "", "", err
		}
	} else {
		done()
	}

	// 🔴 AN INTERRUPT DURING THE UNINSTALL STOPS HERE, AND SAYS SO. Helm's uninstall cannot
	// be cancelled, so it was waited out (see awaitUninstall) and reported done — and the
	// next step to honour the cancelled context is `tofu init`, which failed with "tofu
	// init: context canceled". That reads as a broken infrastructure root, not as the
	// operator's own Ctrl-C. Still a context.Canceled underneath, for anything that asks.
	if err := ctx.Err(); err != nil {
		return "", "", fmt.Errorf("stopped after uninstalling the instance's chart release because the command "+
			"was interrupted; nothing after it has been removed, and re-running `dcctl destroy` resumes "+
			"from here: %w", err)
	}

	// 🔴 THE INSTANCE'S OWN INFRASTRUCTURE, AFTER THE CHART AND BEFORE THE DATABASE. The
	// services are gone, so nothing is publishing to the broker or writing to the event
	// store while they are destroyed; and the namespace delete below stays as the
	// backstop for anything in it that tofu never managed.
	switch {
	case opts.WithoutState:
		fmt.Println(color.YellowString("  tofu destroy SKIPPED (--without-state): the instance's infrastructure is removed only with its namespace"))
	case !stateHasResources:
		fmt.Println(color.WhiteString("  the instance's infrastructure state lists nothing — no tofu destroy to run"))
	default:
		fmt.Println(color.WhiteString("destroying the instance's infrastructure (tofu destroy)..."))
		if err := destroyInstanceInfrastructure(ctx, kubeContext, opts.Instance, claim.confirmDestroy); err != nil {
			return "", "", fmt.Errorf("destroying the instance's infrastructure: %w", err)
		}
	}
	// 🔴 AND THE NAMESPACE, WHICH THE UNINSTALL DOES NOT ALWAYS REACH. dcctl writes the
	// instance configuration Secret — the root key with it — before Helm installs
	// anything, so a run that died in between leaves a namespace with no release to
	// uninstall, and the uninstall above reports that as success. See
	// removeInstanceNamespace for why the leftover makes this very command the remedy
	// that does not work.
	// 🔴 AND ITS DATABASE AND LOGIN ON THE SHARED STORE, which nothing above reaches: the
	// store is the cluster's, so uninstalling the instance leaves both behind — and a
	// later instance by the same name would be refused over a database it did not create.
	// After the uninstall, which ends the services' sessions on it.
	doing("dropping the instance's database and login")
	leftDatabase, err = removeInstanceRelationalLogin(ctx, typed, &State{KubeContext: kubeContext, Claim: claim}, opts.Instance)
	if err != nil {
		return "", "", fail("removing the instance's database and login", err)
	}
	done()
	doing(fmt.Sprintf("deleting namespace %s and waiting until it is gone", InstanceNamespace(opts.Instance)))
	torn, err := removeInstanceNamespaces(ctx, typed, opts.Instance, claim.confirmDestroy)
	if err != nil {
		return "", "", fail("removing the instance namespace", err)
	}
	// 🔑 WAITED ON ONLY WHEN THIS RUN DELETED IT, AND ON THE ONE IT ACTUALLY DELETED. A
	// namespace left alone because it is not labelled as this instance's is not going
	// anywhere, and was already reported. Waiting on a name re-derived here rather than on
	// the one that was torn down is exactly how the line printed above and the namespace
	// acted on came apart: they were the same string until an instance's namespace gained
	// a prefix, and nothing in between would have said so.
	if torn.Deleted {
		if err := waitForNamespaceGone(ctx, typed, torn.Namespace, namespaceGoneTimeout, namespaceGonePollEach); err != nil {
			return "", "", fail("waiting for the instance namespace to be deleted", err)
		}
	}
	done()
	// After the line is closed, because it is about the run rather than about the step: an
	// instance built before instance namespaces were prefixed has just had its UNPREFIXED
	// namespace removed, and an operator reading a transcript that says dci-<id> throughout
	// should not be left wondering which namespace actually went.
	if torn.Legacy {
		fmt.Println(color.HiBlackString(
			"  namespace %s was removed: this instance was built before instance namespaces "+
				"carried the %s prefix. A new instance of the same name is built in %s.",
			torn.Namespace, instanceNamespacePrefix, InstanceNamespace(opts.Instance)))
	}
	// 🔴 LAST ON THE CLUSTER, once the namespace is gone: until then the event store may
	// still be archiving into the path being removed.
	leftArchive, err = settleInstanceArchive(ctx, kubeContext, dyn, typed, opts.Instance, archive, claim.confirmDestroy)
	if err != nil {
		return "", "", err
	}
	return leftDatabase, leftArchive, nil
}

// removeInstanceState removes the instance's persisted local state, sparing root-key
// escrow, and reports what it spared.
//
// Every path that finishes a destroy reaches it, including the ones that leave a cluster
// running: the OpenTofu state, the instance record and everything else under
// ~/.devicechain/instances/<instance> describe an instance that no longer exists, and
// leaving them behind is how nine orphaned state directories accumulated on one machine
// with nothing able to report them.
func removeInstanceState(opts DestroyOptions) error {
	if err := ValidateDestroyableInstanceName(opts.Instance); err != nil {
		return err
	}
	doing(fmt.Sprintf("removing local state (~/.devicechain/instances/%s)", opts.Instance))
	var keptEscrow []string
	var removeErr error
	if dir, err := instanceRoot(opts.Instance); err == nil {
		keptEscrow, removeErr = removeStatePreservingEscrow(dir)
	}
	// Anything spared is named BEFORE the error is returned. A partially removed tree
	// is exactly when an operator needs to know what survived in it, and reporting
	// only on the success path meant the failure case said nothing.
	for _, p := range keptEscrow {
		fmt.Println(color.YellowString("  kept root-key escrow %s — the instance is gone but this still opens its database backups", p))
	}
	if removeErr != nil {
		return fail("removing local state", removeErr)
	}
	done()

	// The artifact dcctl actually wrote lives OUTSIDE this tree by design, so the
	// walk above never sees it. Naming it here is the point: destroy is the one
	// command that knows the instance is gone, and an operator who is told nothing
	// will hit the "already exists" refusal on their next bootstrap of the same name
	// with no idea where the file came from.
	if p, err := DefaultEscrowPath(opts.Instance); err == nil {
		if _, err := os.Stat(p); err == nil {
			fmt.Println(color.YellowString(
				"  the root-key escrow for %q is still at %s — it is not part of the cluster and was not removed.\n"+
					"  Keep it for as long as you keep any backup of this instance's databases; delete it only when those are gone.",
				opts.Instance, p))
		}
	}
	return nil
}

// removeGoneClusterState removes ~/.devicechain/clusters/<uid> for a cluster that no
// longer exists. Call it ONLY once the cluster is gone.
//
// 🔴 THE SPLIT MADE THIS NECESSARY. While the prerequisites were applied from the
// instance's own root, removeInstanceState took all of the infrastructure state with it.
// Once they moved to a root keyed on the cluster, that half outlived the cluster, and
// each kind rebuild — a new cluster, so a new UID — left one more behind. Found on the
// first live round-trip; no test was looking.
//
// 🔑 KEYED ON WHETHER THE CLUSTER IS GONE, NOT ON WHICH COMMAND RAN. State filed under a
// dead cluster's UID describes nothing and the UID cannot recur. A cluster that is still
// running still has its prerequisites installed, and this state is the only description
// of them — so a destroy that finds the cluster present never calls this.
//
// No UID recorded ⇒ nothing is removed. The instance predates the identity, so no
// directory was ever filed under it; and an empty key must never reach dcdir.Cluster's
// caller as a path, because it joins to the clusters directory itself.
func removeGoneClusterState(binding ClusterBinding) error {
	if binding.ClusterUID == "" {
		return nil
	}
	dir, err := dcdir.Cluster(binding.ClusterUID)
	if err != nil {
		return fail("resolving the cluster's local state", err)
	}
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	doing(fmt.Sprintf("removing the gone cluster's local state (~/.devicechain/clusters/%s)", binding.ClusterUID))
	if err := os.RemoveAll(dir); err != nil {
		return fail("removing the cluster's local state", err)
	}
	done()
	return nil
}

// refuseUnreadable stops a command that has a record it cannot trust.
//
// 🔴 REFUSING IS THE POINT. The alternative — falling back to the kind-<instance> guess —
// is what made a corrupt record dangerous: destroy would act on a cluster named after the
// instance, which for a rig instance is either nothing at all — so its state is cleared
// as "already gone" over a live instance — or somebody else's cluster. There is a safe manual route out (name the context,
// or delete the record and accept the guess knowingly), and the error says both.
func refuseUnreadable(source BindingSource, instance string) error {
	if source != BindingUnreadable {
		return nil
	}
	return fmt.Errorf(
		"instance %q has a cluster record that cannot be read, so which cluster it lives in is unknown.\n"+
			"  Refusing to fall back to guessing %q from the instance name — that guess would act on whatever cluster\n"+
			"  happens to carry that name. Either pass --kube-context to say where it is, or remove\n"+
			"  ~/.devicechain/instances/%s/%s to accept the guess deliberately",
		instance, instance, instance, instanceRecordFile)
}

// RefuseConflictingContext stops a command whose --kube-context names a different cluster
// than the one the instance is recorded in. Exported for `dcctl sim`, the third caller
// of ResolveBinding, so all three refuse in the same words.
//
// 🔴 LOUD, BECAUSE THE ALTERNATIVE IS A DIFFERENT INSTANCE UNDER THE SAME NAME. The flag
// used to override the record silently, and the override also rebuilt the binding by hand,
// so what was rendered or torn down depended on whether a flag naming the SAME cluster was
// typed. The way out when the record is what is wrong is stated, as in refuseUnreadable.
func RefuseConflictingContext(source BindingSource, recorded ClusterBinding, flag, instance string) error {
	if source != BindingConflict {
		return nil
	}
	return fmt.Errorf(
		"--kube-context %q names a different cluster than the one instance %q is recorded in (context %q).\n"+
			"  Refusing to act on the instance through a cluster it is not bound to. Drop --kube-context to use the\n"+
			"  recorded one, or, if the record is what is wrong (the cluster was rebuilt, or its context renamed),\n"+
			"  remove ~/.devicechain/instances/%s/%s and re-run with --kube-context %s",
		flag, instance, recorded.KubeContext, instance, instanceRecordFile, operatorValue(flag))
}
