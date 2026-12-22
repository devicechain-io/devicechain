// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"io"

	"helm.sh/helm/v3/pkg/release"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// UpgradeProvider accepts the same public plan and custody files as install.
// No bootstrap, enrollment, secret replacement or managed instance client.
func UpgradeProvider(ctx context.Context, o ProviderInstallOptions, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	o.Operation = "upgrade"
	p, err := o.load()
	if err != nil {
		return err
	}
	console, problems := p.installProblems(o.Namespace)
	if o.DryRun || o.ReplacePendingTrust || o.TemporaryFile != "" || len(problems) != 0 || len(o.inputProblems(p, true, console)) != 0 {
		return errors.New("provider upgrade requires the original plan, escrow, passphrase file and trust files and a unique request ID")
	}
	img, issues := providerInstallImages(StampedReleaseManifest())
	if len(issues) > 0 {
		return errUpgradePair
	}
	c, err := connectProviderInstall(o.Context)
	if err != nil {
		return errTarget
	}
	r, err := newProviderRollout(o, p, c, img)
	if err != nil {
		return err
	}
	u := providerUpgrade{r: r, request: o.Request, pairs: qualifiedProviderPairs, database: r.upgradeDatabase}
	if err = u.inspect(ctx); err != nil {
		return err
	}
	return u.leased(ctx, o.Context, out, u.held)
}

// leased runs work under the cluster lease and reports its outcome only if
// the lease was still this run's own when it was given back.
func (u *providerUpgrade) leased(ctx context.Context, kubeContext string, out io.Writer, work func(context.Context) error) error {
	if u.completed() {
		if _, e := io.WriteString(out, "Provider upgrade already completed. No changes made.\n"); e != nil {
			return errors.New("could not report completed provider upgrade")
		}
		return nil
	}
	f := u.r.fence
	if err := f.acquireSettled(ctx, kubeContext); err != nil {
		return err
	}
	held, cancel := context.WithCancel(ctx)
	defer cancel()
	f.claim.cancelWorkOnLoss(cancel)
	err := work(held)
	// Lost alone cannot tell: the renewal loop may not have looked since the
	// lease was taken over. Only a lease this run still held counts.
	if e := f.claim.ReleaseHeld(context.WithoutCancel(ctx)); e != nil {
		return errors.Join(err, errors.New("provider cluster lease lost or release unverified"))
	}
	return u.r.report(out, err)
}

type providerUpgrade struct {
	r        *providerRollout
	request  string
	pairs    providerPairs
	plan     *providerUpgradeReceipt
	database func(context.Context, int, bool) error
}

func (u *providerUpgrade) completed() bool {
	op := u.r.fence.lifecycle.state.Operation
	return op.Phase == completedPhase && op.Kind == "upgrade" && op.Request == u.request
}

func (u *providerUpgrade) inspect(ctx context.Context) error {
	r := u.r
	if err := r.fence.inspect(ctx, r.p, u.request, "upgrade", r.img.operator.Tag); err != nil {
		return err
	}
	l := r.fence.lifecycle
	var err error
	if u.plan, err = r.upgradeCharts(l.state, u.request, u.pairs); err != nil {
		return err
	}
	if err = r.readRevision(ctx); err != nil {
		return err
	}
	if r.phase != providerPublishPhase && r.phase != providerPrivatePhase {
		return errRevision
	}
	if err = r.checkRelease(ctx); err != nil {
		return err
	}
	r.fence.observer = r.checkRelease
	if r.before, err = r.ownership(ctx); err != nil {
		return err
	}
	if err = l.compare(r.before); err != nil {
		return err
	}
	return u.preflight(ctx)
}

func (u *providerUpgrade) preflight(ctx context.Context) error {
	r := u.r
	if err := r.c.requireNodeAccess(ctx); err != nil {
		return err
	}
	if err := r.fence.target(ctx); err != nil {
		return err
	}
	if err := r.fence.lifecycle.unchanged(ctx); err != nil {
		return err
	}
	var err error
	if r.trust, err = r.o.consoleTrust(r.p); err != nil {
		return err
	}
	if err = r.certificates(ctx); err != nil {
		return err
	}
	if r.proof, err = r.gateway(ctx); err != nil {
		return err
	}
	if err = r.backendTLS(ctx, r.proof); err != nil {
		return err
	}
	if r.versions, err = r.secretVersions(ctx); err != nil {
		return err
	}
	if _, err = r.inputVersions(ctx); err != nil {
		return err
	}
	if err = u.installed(ctx); err != nil {
		return err
	}
	if err = u.routes(ctx); err != nil {
		return err
	}
	if err = u.liveRollout(ctx); err != nil {
		return err
	}
	// Includes escrow, role and marker checks, read-only adoption proof
	// and the original finalization receipt. Never re-finalize a project.
	if err = r.verify(ctx, true); err != nil {
		return err
	}
	return nil
}

// Check the full deployment pins while the existing revision is still
// public. During a pending rollout only the two qualified templates can
// explain live state. Older history cannot hold another active release.
func (u *providerUpgrade) installed(ctx context.Context) error {
	r := u.r
	history, err := r.history(ctx, nil).History(FleetManagerReleaseName)
	if err != nil {
		return errRevision
	}
	for _, rel := range history {
		if rel.Info == nil || rel.Version > r.last.Version || rel.Version < r.last.Version-1 && rel.Info.Status != release.StatusSuperseded {
			return errRevision
		}
	}
	r.source.phase = providerPrivatePhase
	r.source.trust, r.source.versions, r.source.certs = r.trust, r.versions, r.certs
	for _, name := range []string{identityService, providerService} {
		dep, e := r.c.typed.AppsV1().Deployments(r.p.Namespace).Get(ctx, name, metav1.GetOptions{})
		if e != nil || !r.owned(dep) || dep.UID != r.before.Objects["Deployment/"+name] {
			return ownershipError("Deployment/" + name)
		}
		if r.sourceRevision(r.last.Version) || r.phase == providerPrivatePhase && r.last.Info.Status == release.StatusPendingUpgrade {
			if _, e = r.source.verifiedTemplate(dep); e == nil {
				continue
			}
			if r.sourceRevision(r.last.Version) {
				return e
			}
		}
		if _, e = r.verifiedTemplate(dep); e != nil {
			return e
		}
	}
	return nil
}

// Before the first write of a new upgrade, the published release must be a
// complete rollout of the revision Helm records: the broker settled, and every
// identity and console pod, ReplicaSet and EndpointSlice matching that
// revision's verified templates. A mixed or stale rollout is refused here,
// while the console is still published and both databases are untouched.
// A resumed upgrade has already written, so its later phases prove the
// rollout of the revision they install instead.
func (u *providerUpgrade) liveRollout(ctx context.Context) error {
	r := u.r
	if r.fence.lifecycle.state.Operation.Phase != completedPhase || r.phase != providerPublishPhase || u.completed() {
		return nil
	}
	live := r
	if r.sourceRevision(r.last.Version) {
		live = r.source
	}
	// The workload must also be the one the publication recorded, as a
	// recheck of the published release already requires. The issuer
	// policy is one object for both revisions, just verified on r.
	live.policyCA, live.policyHistory = r.policyCA, r.policyHistory
	live.brokerVersion = r.brokerVersion
	return live.publishedWorkload(ctx, r.record.Workload)
}

func (r *providerRollout) publishedWorkload(ctx context.Context, expected string) error {
	if err := r.brokerReady(ctx); err != nil {
		return err
	}
	inventory, err := r.snapshot(ctx)
	if err != nil {
		return err
	}
	return inventory.matchesPublication(expected)
}

func (u *providerUpgrade) routes(ctx context.Context) error {
	r := u.r
	op := r.fence.lifecycle.state.Operation
	if r.phase == providerPrivatePhase {
		return r.exposure(ctx, 0)
	}
	if op.Phase == completedPhase {
		return r.exposure(ctx, 2)
	}
	// Either POST or DELETE may have been the last acknowledged write.
	// Never infer ownership from a matching route spec or request alone.
	w := op.Withdrawal
	if w != nil && w.Operation != r.record.Operation {
		return errReceipt
	}
	open := 0
	for i, t := range r.routes {
		obj, err := r.c.dyn.Resource(t.gvr).Namespace(r.p.Namespace).Get(ctx, t.name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil || w == nil || w.UID[i] == "" || w.UID[i] != obj.GetUID() || !r.routeOwner(obj, i) {
			return ambiguousRoute(t.kind + "/" + t.name)
		}
		open = i + 1
	}
	return r.exposure(ctx, open)
}

func (u *providerUpgrade) held(ctx context.Context) error {
	r := u.r
	l := r.fence.lifecycle
	// A new upgrade records its plan in the same write that withdraws the
	// published routes. A completed receipt beside any other Helm phase has
	// no such write, so it would reach migration with no upgrade record.
	if l.state.Operation.Phase == completedPhase && !u.completed() && r.phase != providerPublishPhase {
		return errReceipt
	}
	if err := u.preflight(ctx); err != nil {
		return err
	}
	if err := r.start(ctx); err != nil {
		return err
	}
	op := l.state.Operation
	if op.Phase == completedPhase {
		if u.completed() {
			return nil
		}
		op = providerOperation{Kind: "upgrade", Request: u.request, Target: r.p.digest(), Upgrade: u.plan}
	}
	if r.phase == providerPublishPhase {
		// Record the new request and withdrawal intent in a single CAS.
		if err := l.withdrawOperation(ctx, r.c.dyn, r.withdrawal(), op); err != nil {
			return err
		}
	}
	if err := r.until(ctx, func(ctx context.Context) error { return r.boundary(ctx, 0) }); err != nil {
		return errors.Join(errors.New("Gateway closure unconfirmed"), err)
	}
	if err := u.migrate(ctx); err != nil {
		return err
	}
	if r.phase == providerPublishPhase {
		// Complete the existing withdrawal protocol, including Helm's
		// predecessor status and the pending private revision.
		if err := r.returnPrivate(ctx, l.state.Operation.Withdrawal); err != nil {
			return err
		}
	}
	return r.run(ctx)
}

func (u *providerUpgrade) migrate(ctx context.Context) error {
	r, l := u.r, u.r.fence.lifecycle
	if l.state.Operation.Upgrade == nil {
		return errReceipt
	}
	for i := 0; i < 2; i++ {
		done := l.state.Operation.Upgrade.Migrated
		if done > i {
			continue
		}
		if err := r.boundary(ctx, 0); err != nil {
			return err
		}
		if err := u.database(ctx, i, true); err != nil {
			return err
		}
		next := l.state
		progress := *next.Operation.Upgrade
		progress.Migrated = i + 1
		next.Operation.Upgrade = &progress
		if err := l.save(ctx, next); err != nil {
			return err
		}
	}
	for i := 0; i < 2; i++ {
		if err := u.database(ctx, i, false); err != nil {
			return err
		}
	}
	return r.guard(ctx)
}
