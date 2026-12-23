// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"helm.sh/helm/v3/pkg/release"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

type ProviderRotateOptions struct {
	ProviderInstallOptions
	Credential, CandidateFile, CandidateSecret string
	Compromised                                bool
	// Origins carries the operator's finding, from the API audit log, for
	// a Secret this rotation retires whose creation the receipt cannot
	// prove: "dcctl" or "foreign", by Secret name. Only a new rotation
	// reads it, before its first write.
	Origins map[string]string
	// Abort undoes an open rotation that has not switched anything: the
	// same request, plan and escrow, the current CA and pin files and no
	// candidate.
	Abort bool
}

var errOrigins = errors.New("--confirm-origin applies only when starting a new rotation, before its first write")

type rotationRun struct {
	r        *providerRollout
	o        ProviderRotateOptions
	fresh    bool
	run      *providerRun
	key, fp  string
	next     map[string][]byte
	proposed providerReceipt
	checkDB  func(context.Context, bool) error
	// unswitched is the read-only proof an abort needs. It uses the current
	// inputs alone and never a candidate. decide, when set, runs while the
	// database excludes every switch of this rotation, so a durable abort
	// decision cannot cross a commit.
	unswitched func(ctx context.Context, decide func(context.Context) error) error
	// stale holds staged Secrets confirmed absent (see forgetAbsent). An
	// abort forgets them in the receipt under the lease and the exclusion; a
	// forward run stages them again, only after its database pass found the
	// switch landed.
	stale []string
	// finishing is a completed rotation whose Helm revision is still
	// pending; closed names its recorded routes found absent.
	finishing bool
	closed    []string
	// externalProbe replaces the live external issuer refresh in tests.
	externalProbe func(context.Context) error
	// landed reports that the last database pass found a switch of this
	// rotation in place. Only a forward run of an aborting rotation uses it.
	landed bool
}

// RotateProvider only acts on a completed dcctl installation or its own
// interrupted operation. Preserve the original installation scope across
// new requests, including all Helm records and both routes.
func RotateProvider(ctx context.Context, o ProviderRotateOptions, out io.Writer) error {
	o.Operation = "rotate"
	p, err := o.load()
	if err != nil || !validProviderNamespace(o.Namespace) || !o.Abort && len(o.replacements()) == 0 {
		return errTarget
	}
	if o.Abort && (o.Compromised || o.CandidateFile != "" || o.CandidateSecret != "" || o.Credential != "" && len(o.replacements()) == 0) {
		return errAbortInputs
	}
	console, problems := p.installProblems(o.Namespace)
	if len(problems) != 0 || len(o.inputProblems(p, true, console)) != 0 {
		return errCandidate
	}
	c, err := connectProviderInstall(o.Context)
	if err != nil || !c.ownsObserver(ctx, p.Namespace) {
		return errTarget
	}
	images, issues := providerInstallImages(StampedReleaseManifest())
	if len(issues) != 0 {
		return errRevision
	}
	r, err := newProviderRollout(o.ProviderInstallOptions, p, c, images)
	if err != nil {
		return err
	}
	x := &rotationRun{r: r, o: o}
	x.checkDB, x.unswitched = x.database, x.nothingSwitched
	return x.execute(ctx, out)
}

func (x *rotationRun) execute(ctx context.Context, out io.Writer) error {
	if err := x.inspect(ctx); err != nil {
		return err
	}
	if !x.fresh && x.r.fence.lifecycle.state.Operation.Phase == completedPhase {
		line, e := x.finished()
		if e != nil {
			return e
		}
		if x.finishing {
			if err := x.r.c.requireNodeAccess(ctx); err != nil {
				return err
			}
			return x.leased(ctx, x.o.Context, out, x.finishPublication)
		}
		if len(x.closed) > 0 {
			return x.reportCompletion(out, line)
		}
		_, err := fmt.Fprintln(out, line)
		return err
	}
	return x.leased(ctx, x.o.Context, out, x.held)
}

// The completion CAS already recorded the publication proof. This retry
// reconciles Helm status only. start rechecks the exact inspected inventory
// under the lease, including which routes were missing.
func (x *rotationRun) finishPublication(ctx context.Context) error {
	if err := x.r.start(ctx); err != nil {
		return err
	}
	return x.r.markDeployed(ctx)
}

func (x *rotationRun) reportCompletion(out io.Writer, line string) error {
	if _, err := fmt.Fprintln(out, line, "Service availability was not verified."); err != nil {
		return err
	}
	for _, key := range x.closed {
		if _, err := fmt.Fprintf(out, "%s is absent. Use a new rotation request to verify and republish both routes before upgrading.\n", key); err != nil {
			return err
		}
	}
	return nil
}

// leased runs work under the cluster lease and reports success only if this
// run still held the lease when it gave it back.
func (x *rotationRun) leased(ctx context.Context, kubeContext string, out io.Writer, work func(context.Context) error) error {
	r := x.r
	if err := r.fence.acquireSettled(ctx, kubeContext); err != nil {
		return err
	}
	held, cancel := context.WithCancel(ctx)
	defer cancel()
	r.fence.claim.cancelWorkOnLoss(cancel)
	err := work(held)
	// Lost alone cannot tell: the renewal loop may not have looked since the
	// lease was taken over. Only a lease this run still held counts.
	if releaseErr := r.fence.claim.ReleaseHeld(context.WithoutCancel(ctx)); releaseErr != nil {
		return errors.Join(err, errors.New("provider cluster lease lost or release unverified"))
	}
	if err != nil {
		return err
	}
	if x.finishing {
		return x.reportCompletion(out, "Provider rotation already recorded. Helm revision marked deployed.")
	}
	if x.o.Abort {
		if _, e := fmt.Fprintln(out, "Provider rotation aborted. The current credentials remain in use."); e != nil {
			return e
		}
	}
	return r.report(out, nil)
}

func (x *rotationRun) inspect(ctx context.Context) error {
	r, o := x.r, x.o
	if err := r.fence.inspect(ctx, r.p, o.Request, "rotate", r.img.operator.Tag); err != nil {
		return err
	}
	l := r.fence.lifecycle
	if l.current == nil {
		if err := checkProviderHistory(ctx, r.c.typed.CoreV1().Secrets(r.p.Namespace)); err != nil {
			return err
		}
		return errReceipt
	}
	s := l.state
	if s.ReservationUID == "" || s.EscrowFingerprint == "" || !s.validRotation() {
		return errReceipt
	}
	r.o.Request = s.installID()
	// After an upgrade the release carries that upgrade's scope and keeps
	// the observer image it pinned.
	if last := s.lastUpgrade(); last != nil {
		r.inheritUpgrade(last)
	}
	x.fresh = s.Operation.Request != o.Request
	if len(o.Origins) != 0 && (!x.fresh || o.Abort) {
		return errOrigins
	}
	if o.Abort {
		if x.fresh {
			return errAbortNothing
		}
		if s.Rotation != nil && s.Operation.Phase == completedPhase {
			x.o.Compromised = s.Rotation.Compromised
		} else if s.Rotation != nil && s.Rotation.Compromised {
			return errAbortCompromised
		}
		if s.Rotation != nil && x.o.Credential == "" {
			x.o.Credential = s.Rotation.Credential
		}
		o = x.o
	}
	if !x.fresh && (s.Rotation == nil || s.Rotation.Credential != o.Credential || s.Rotation.Compromised != o.Compromised) {
		return errReceipt
	}
	open := !x.fresh && s.Operation.Phase != completedPhase
	if open {
		if err := x.direction(s.Rotation.Step); err != nil {
			return err
		}
	}
	r.refs = s.Generations
	if open {
		r.refs = s.Rotation.From
		r.retiredPods = s.Rotation.OldPods
		if o.Abort {
			// Nothing was drained for good. The pods of the original
			// generation, or their successors, are the ones to restore.
			r.retiredPods = map[types.UID]bool{}
		}
	}
	if err := r.render(r.chart); err != nil {
		return err
	}
	// Only the switch writes a revision that changes Secret references. An
	// abort never reaches it.
	if open && !undoing(s.Rotation.Step) {
		last, e := r.history(ctx, nil).Last(s.Release)
		if e != nil {
			return errRevision
		}
		if last.Version >= s.Rotation.BaseRevision+2 {
			if err := r.renderRotation(); err != nil {
				return err
			}
		}
	}
	if err := r.readRevision(ctx); err != nil {
		return err
	}
	if !open && r.last.Info.Status == release.StatusPendingUpgrade && r.record.Rotation != o.Request {
		return errRevision
	}
	r.fence.observer = r.checkRelease
	if err := r.checkRelease(ctx); err != nil {
		return err
	}
	if open && (o.Abort || x.mayRestage()) {
		// A staged Secret the receipt records but that is confirmed absent is
		// forgotten in memory here. An abort persists that repair under the
		// lease and the database exclusion, before anything else. A forward
		// run goes on only if its database pass finds the switch landed, and
		// then stages the Secret again from the same candidate.
		if err := x.forgetAbsent(ctx); err != nil {
			return err
		}
	}
	live, err := r.ownership(ctx)
	if err != nil {
		return err
	}
	// A lost reply to markDeployed must be retryable too. Keep the last
	// acknowledged UIDs in both records. A new rotation after this one can
	// withdraw the survivor and run the full private proof before publishing.
	completedRotation := s.Operation.Phase == completedPhase && s.Operation.Kind == "rotate"
	x.finishing = !x.fresh && completedRotation && r.last.Info.Status == release.StatusPendingUpgrade
	if err = l.compareInventory(live, x.fresh && o.Compromised || completedRotation); err != nil {
		return err
	}
	r.before = live
	if !x.fresh && completedRotation {
		for key := range s.Objects {
			if routeKey(key) && live.Objects[key] == "" {
				x.closed = append(x.closed, key)
			}
		}
		slices.Sort(x.closed)
		// The operator may have replaced its input Secret since completion.
		// Authenticate the original intent, never repeat the mutation.
		_, _, fp, e := r.custody(ctx)
		if e != nil || fp != s.EscrowFingerprint {
			return errInstallEscrow
		}
		return nil
	}
	if err = x.inputs(ctx); err != nil {
		return err
	}
	if !x.fresh && !o.Abort && x.tag() != s.Rotation.Tag {
		return errCandidate
	}
	if err = x.validate(ctx); err != nil {
		return err
	}
	if open && !o.Abort && s.Rotation.Step == "aborting" && !x.landed {
		return errAborting
	}
	if err = x.restageable(); err != nil {
		return err
	}
	if x.fresh {
		pods, e := x.oldConsumers(ctx)
		if e != nil {
			return e
		}
		x.proposed, err = s.nextRotation(o, x.tag(), r.signer, pods)
		if err != nil {
			return err
		}
		trial := *r
		trial.refs = x.proposed.Generations
		if err = trial.render(r.chart); err != nil {
			return err
		}
	}
	return nil
}

func (x *rotationRun) validate(ctx context.Context) error {
	r := x.r
	if err := r.c.requireNodeAccess(ctx); err != nil {
		return err
	}
	s := r.fence.lifecycle.state
	from := s.Generations
	if x.fresh {
		if r.phase != providerPublishPhase || r.last.Info.Status != release.StatusDeployed && r.record.Rotation != x.o.Request {
			return errRevision
		}
		for _, name := range x.o.replacements() {
			next := providerGenerations{name: x.o.Request}
			if _, e := x.run.s.api.Get(ctx, next.name(name), metav1.GetOptions{}); !apierrors.IsNotFound(e) {
				return ownershipError("Secret/" + next.name(name))
			}
		}
		// Accept a closed route after a completed rotation, or during
		// compromise recovery. Foreign and alternate exposure still stop it.
		if err := r.exposureOf(ctx, 2, x.o.Compromised || s.Operation.Kind == "rotate"); err != nil {
			return err
		}
	} else {
		from = s.Rotation.From
		// An abort holds no candidate to compare the staged Secrets with. It
		// deletes them by the UIDs the receipt recorded, whatever they hold.
		if !x.o.Abort {
			if err := x.outputs(ctx, s.Generations, true, false); err != nil {
				return err
			}
		}
	}
	if err := x.outputs(ctx, from, false, false); err != nil {
		return err
	}
	if err := x.trustChange(ctx, from); err != nil {
		return err
	}
	var err error
	if r.proof, err = r.gateway(ctx); err != nil {
		return x.trustFailure(err)
	}
	if err = r.backendTLS(ctx, r.proof); err != nil {
		return x.trustFailure(err)
	}
	if x.o.Abort {
		if err = x.unswitched(ctx, nil); err != nil {
			return err
		}
		r.signer = s.Rotation.OldSigner
		if err = x.externalTrust(ctx); err != nil {
			return x.externalFailure(err)
		}
		return nil
	}
	if err = x.checkDB(ctx, false); err != nil {
		return err
	}
	return x.externalTrust(ctx)
}

func (r *providerRollout) renderRotation() error {
	s := r.fence.lifecycle.state
	old := *r
	r.previous = &old
	r.firstRevision = s.Rotation.BaseRevision + 2
	r.refs = s.Generations
	return r.render(r.chart)
}

// The v1.18 uninstaller ignores receipts and leases. Fence it before
// opening the request, including when resuming a legacy open receipt.
func (x *rotationRun) fenceUninstall(ctx context.Context) error {
	r := x.r
	if r.last.Info.Status == release.StatusDeployed {
		r.record.Rotation = x.o.Request
		if err := r.status(ctx, r.last.Version, release.StatusPendingUpgrade); err != nil {
			return err
		}
		r.last.Info.Status = release.StatusPendingUpgrade
		if r.phase == providerPublishPhase {
			r.last.Info.Notes = r.record.notes()
		}
	}
	return nil
}

func (x *rotationRun) held(ctx context.Context) error {
	if x.o.Abort {
		return x.abort(ctx)
	}
	r := x.r
	l := r.fence.lifecycle
	tag, kid, user := x.tag(), r.signer, x.run.operator
	if err := x.inputs(ctx); err != nil {
		return err
	}
	if tag != x.tag() || user != x.run.operator {
		return errCandidate
	}
	if err := x.validate(ctx); err != nil {
		return err
	}
	if kid != r.signer {
		return errRotateDB
	}
	if !x.fresh {
		if err := x.direction(l.state.Rotation.Step); err != nil {
			return err
		}
		// The database pass above ran under this lease. Only a switch it
		// found in place lets a forward run take an abort back.
		if l.state.Rotation.Step == "aborting" && !x.landed {
			return errAborting
		}
		if err := x.restageable(); err != nil {
			return err
		}
	}
	if err := r.start(ctx); err != nil {
		return err
	}
	if err := x.fenceUninstall(ctx); err != nil {
		return err
	}
	if x.fresh {
		// The withdrawal CAS records the new request and both route UIDs
		// together. There must never be an open rotation without that intent.
		l.state = x.proposed
		x.fresh = false
		r.retiredPods = l.state.Rotation.OldPods
	}
	if r.phase == providerPublishPhase {
		if err := r.withdraw(ctx); err != nil {
			return err
		}
	}
	if r.phase != providerPrivatePhase {
		return errRevision
	}
	if err := r.until(ctx, func(ctx context.Context) error { return r.boundary(ctx, 0) }); err != nil {
		return err
	}
	if l.state.Rotation.Step == "aborting" {
		if err := x.resume(ctx); err != nil {
			return err
		}
	}
	if l.state.Rotation.Step == "staging" {
		if err := r.finish(ctx); err != nil {
			return err
		}
		if err := x.outputs(ctx, l.state.Generations, true, true); err != nil {
			return err
		}
		if err := x.advance(ctx, "draining"); err != nil {
			return err
		}
	}
	if len(x.stale) != 0 {
		// Check for unexpected consumers before recreating a live Secret.
		if err := x.drain(ctx); err != nil {
			return err
		}
		if err := r.finish(ctx); err != nil {
			return err
		}
		if err := x.outputs(ctx, l.state.Generations, true, true); err != nil {
			return err
		}
		x.stale = nil
	}
	if l.state.Rotation.Step == "draining" {
		if err := x.drain(ctx); err != nil {
			return err
		}
		live, e := r.ownership(ctx)
		if e != nil {
			return e
		}
		if e = l.compare(live); e != nil {
			return e
		}
		if err := x.checkDB(ctx, true); err != nil {
			return err
		}
		if err := x.advance(ctx, "switching"); err != nil {
			return err
		}
	}
	if l.state.Rotation.Step == "switching" && r.previous == nil {
		if err := x.offline(ctx); err != nil {
			return err
		}
		if err := r.renderRotation(); err != nil {
			return err
		}
		if err := r.begin(ctx, providerPrivatePhase); err != nil {
			return err
		}
	}
	if err := x.checkDB(ctx, false); err != nil {
		return err
	}
	if err := x.outputs(ctx, l.state.Generations, true, false); err != nil {
		return err
	}
	var err error
	if r.versions, err = r.secretVersions(ctx); err != nil {
		return err
	}
	if live, e := r.ownership(ctx); e != nil {
		return e
	} else if e = l.compare(live); e != nil {
		return e
	}
	// A replacement Secret recreated after rollout has a new UID. Drain
	// stale templates before repinning and wait for interrupted drains too.
	if r.previous != nil {
		if err = x.settle(ctx); err != nil {
			return err
		}
	}
	if err = r.stage(ctx); err != nil {
		return err
	}
	if l.state.Rotation.Step == "switching" {
		if err = x.advance(ctx, "proving"); err != nil {
			return err
		}
	}
	return r.proveAndPublish(ctx, x.retire)
}

func (x *rotationRun) advance(ctx context.Context, step string) error {
	l := x.r.fence.lifecycle
	s := l.state
	rot := *s.Rotation
	rot.Step = step
	s.Rotation = &rot
	return l.save(ctx, s)
}

func (x *rotationRun) drain(ctx context.Context) error {
	r := x.r
	for _, name := range []string{providerService, identityService} {
		key := "Deployment/" + name
		want := r.phases[providerPrivatePhase].objects[key]
		api := r.c.dyn.Resource(providerResource(want)).Namespace(r.p.Namespace)
		live, e := api.Get(ctx, name, metav1.GetOptions{})
		if e != nil || !r.owned(live) || live.GetUID() != r.fence.lifecycle.state.Objects[key] {
			return ownershipError(key)
		}
		n, ok, e := unstructured.NestedInt64(live.Object, "spec", "replicas")
		if e != nil || !ok || n < 0 {
			return ownershipError(key)
		}
		if n == 0 {
			continue
		}
		if e = unstructured.SetNestedField(live.Object, int64(0), "spec", "replicas"); e != nil {
			return errReceipt
		}
		if e = r.boundary(ctx, 0); e != nil {
			return e
		}
		if e = providerWrite(ctx, r.fence.claim, key, func(ctx context.Context) error {
			_, err := api.Update(ctx, live, metav1.UpdateOptions{})
			return err
		}); e != nil {
			return ownershipError(key)
		}
	}
	return r.until(ctx, x.offline)
}

func (x *rotationRun) retire(ctx context.Context) error {
	r := x.r
	l := r.fence.lifecycle
	if err := x.checkDB(ctx, false); err != nil {
		return err
	}
	if err := x.externalTrust(ctx); err != nil {
		return err
	}
	live, err := r.ownership(ctx)
	if err != nil {
		return err
	}
	if err = l.compare(live); err != nil {
		return err
	}
	if l.state.Rotation.Step == "retired" {
		return nil
	}
	if err := x.advance(ctx, "retiring"); err != nil {
		return err
	}
	for _, base := range x.o.replacements() {
		name := l.state.Rotation.From.name(base)
		key := "Secret/" + name
		api := x.run.s.api
		retain := slices.Contains(l.state.Rotation.Retain, key)
		obj, err := api.Get(ctx, name, metav1.GetOptions{})
		if l.state.Objects[key] == "" && (apierrors.IsNotFound(err) || retain && err == nil) {
			continue
		}
		if err != nil || obj.UID == "" || obj.UID != l.state.Objects[key] || obj.ResourceVersion == "" || obj.DeletionTimestamp != nil {
			return ownershipError(key)
		}
		if err = l.plan(ctx, "delete "+key, ""); err != nil {
			return err
		}
		if retain {
			// The operator acknowledged the missing proof. Release it
			// from the receipt and leave it where it is.
			if err = l.observed(ctx, key, "", ""); err != nil {
				return err
			}
			continue
		}
		// The rotation's preflight proved or retained every original. Only a receipt
		// opened by an earlier build gets here without the proof. Leave the
		// deletion intent pending so a retry can observe a manually resolved
		// absence. Never delete a Secret whose creation is unproven.
		if l.state.Created[key] != obj.UID {
			return fmt.Errorf("cannot prove that dcctl created %s: this rotation was started by an earlier dcctl. Find its creator in the Kubernetes API audit log. Remove it only if dcctl created it, then repeat this rotation without --abort", key)
		}
		if err = providerWrite(ctx, r.fence.claim, key, func(ctx context.Context) error {
			return api.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &obj.UID, ResourceVersion: &obj.ResourceVersion}})
		}); err != nil {
			return ownershipError(key)
		}
		if _, err = api.Get(ctx, name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			return ownershipError(key)
		}
		if err = l.observed(ctx, key, "", ""); err != nil {
			return err
		}
	}
	return x.advance(ctx, "retired")
}
