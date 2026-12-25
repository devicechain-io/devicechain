// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"gorm.io/gorm"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// An abort moves an open rotation through three steps of its own:
//
//	aborting   recorded under the lease only after the read-only proof that
//	           nothing switched; the staged Secrets are being deleted
//	restoring  the receipt names the original generation again; the release
//	           is reconciled and published with it
//	aborted    the completed receipt; the request stays used
//
// "aborting" is never a dead end: a forward run whose own database pass finds
// a switch in place stages the Secrets again and returns to "draining".
var (
	errAbortInputs      = errors.New("provider rotation abort takes the original request, plan and escrow and the current CA and pin files. Omit --candidate-file, --candidate-secret and --compromised")
	errAbortNothing     = errors.New("no open provider rotation has this request. Abort only an unfinished rotation, with its own request")
	errAbortCompromised = errors.New("a compromised provider rotation cannot be aborted. Finish it with the same request and inputs")
	errAbortSwitched    = errors.New("provider rotation has already switched a credential and cannot be aborted. Finish it with the same request and inputs, without --abort")
	errAbortCompleted   = errors.New("provider rotation already completed. Nothing to abort")
	errAbortRefused     = errors.New("provider rotation abort refused: dcctl could not prove that no credential of this rotation has switched or is still switching. Retry the same request with --abort. If a switch has landed, finish the rotation with the same request and inputs, without --abort")
	errAbortLocked      = errors.New("provider rotation abort refused: another database session holds the lock a dcctl credential switch holds until it commits. A switch may be committing: retry the same request with --abort. If this persists, find the session in pg_locks (an advisory lock in that provider database for a runtime password; a lock on provider_realms in identity for signing or provider_projects in Fleet for the adoption key, often a transaction left idle in transaction), make sure it is not a dcctl run in progress, end it with pg_terminate_backend, and retry")
	errAbortHoldLost    = errors.New("provider rotation abort stopped: the database session that excluded credential switches ended before the abort decision did. Retry the same request with --abort: it proves the credentials again before deleting anything")
	errAborting         = errors.New("provider rotation is being aborted. Finish the abort with the same request and --abort")
	errAborted          = errors.New("provider rotation request was aborted and changed no credential. Start a new rotation with a new request")
)

// ambiguousStaged refuses to delete a staged Secret whose create reply was
// lost. Its name and annotations cannot tell dcctl's Secret from a foreign
// one created in the same window.
func ambiguousStaged(key string, legacy bool) error {
	why := "was created by a request whose reply was lost"
	if legacy {
		why = "was recorded by an earlier dcctl build that does not mark lost create replies (one open rotation must be run with one dcctl build)"
	}
	return fmt.Errorf("provider rotation abort stopped: %s %s, so dcctl cannot prove that it created this object and will not delete it. Find its creator in the API server audit log and remove it only if it is dcctl's, then retry the same request with --abort", key, why)
}

// undoing reports the steps an abort owns once it has been recorded.
func undoing(step string) bool {
	return step == "aborting" || step == "restoring"
}

// direction refuses a run that the open rotation's step does not allow. An
// abort is possible only before the switch is recorded. A forward run of an
// aborting rotation is judged later, by its database pass under the lease.
func (x *rotationRun) direction(step string) error {
	if x.o.Abort {
		switch step {
		case "staging", "draining", "aborting", "restoring":
			return nil
		}
		return errAbortSwitched
	}
	if step == "restoring" {
		return errAborting
	}
	return nil
}

// finished answers a run of a request whose rotation has completed.
func (x *rotationRun) finished() (string, error) {
	aborted := x.r.fence.lifecycle.state.Rotation.Step == "aborted"
	switch {
	case aborted && x.o.Abort:
		return "Provider rotation already aborted. No changes made.", nil
	case aborted:
		return "", errAborted
	case x.o.Abort:
		return "", errAbortCompleted
	}
	return "Provider rotation already completed. No changes made.", nil
}

// nothingSwitched proves, with the current inputs and never a candidate,
// that this rotation has changed nothing outside Kubernetes: both runtime
// logins still accept their current passwords, the current adoption key
// still verifies and the signer has no record of this request.
//
// Reads alone cannot decide an abort: a switch whose transaction is open,
// its COMMIT in flight, is invisible to them and lands after. So decide, the
// durable abort decision, runs while the database excludes every switch of
// this credential by a cooperating dcctl writer. A dcctl password or
// adoption switch holds its advisory or row lock until it commits, and the
// hold takes that lock without waiting: a switch still open refuses the
// abort as lock contention. Signing takes a separate hold before opening
// the signer snapshot. Every later dcctl writer checks its
// receipt and this lease under its own lock, and finds both changed.
//
// The hold binds only writers that take the lock, and only while its session
// lives: the runtime role can change its own password without it, and a
// lost session (reported as such) releases it. abort therefore proves again
// after the decision, before anything it cannot take back.
func (x *rotationRun) nothingSwitched(ctx context.Context, decide func(context.Context) error) error {
	p := x.r.p
	rot := x.r.fence.lifecycle.state.Rotation
	ca, err := os.ReadFile(os.Getenv("PGSSLROOTCERT"))
	if err != nil || len(ca) == 0 || !bytes.Equal(ca, x.run.inputs["db-ca.crt"]) {
		return errCustody
	}
	run := *x.run
	run.um, run.fleet, err = p.connections(x.run.inputs)
	if err != nil {
		return errCustody
	}
	defer run.close()
	if run.connect(ctx) != nil || run.um.verify(ctx) != nil || run.fleet.verify(ctx) != nil {
		return errAbortRefused
	}
	store, err := secrets.NewFromConfig(ctx, config.SecretsConfiguration{RootKey: x.key}, run.um.db)
	if err != nil {
		return errCustody
	}
	accounts, grants := run.operators(store, x.fp)
	if ok, e := grants.Completed(ctx); e != nil || !ok {
		return errAbortRefused
	}
	adoption, err := providerAdoption(x.run.inputs["adoption-keys.json"], p.Project)
	if err != nil {
		return errCustody
	}
	var keys map[string]string
	if json.Unmarshal(x.run.inputs["adoption-keys.json"], &keys) != nil || len(keys) != 1 {
		return errCustody
	}
	dbs := p.installDatabases(x.run.inputs)
	if report := dbs.VerifyAdoption(ctx, p.Project, keys[p.Project]); len(report.Problems) != 0 || report.State != "adoption verified" {
		return adoptionRefusal(report, errAbortRefused)
	}
	return x.exclude(ctx, abortHolds{
		signing: func(ctx context.Context, fn func(context.Context) error) error {
			return holdSigning(ctx, run.um.db, fn)
		},
		password: func(ctx context.Context, area string, fn func(context.Context) error) error {
			d := dbs.Fleet
			if area == "user-management" {
				d = dbs.Identity
			}
			return d.HoldRuntimePassword(ctx, ca, area, fn)
		},
		adoption: func(ctx context.Context, fn func(context.Context) error) error {
			return grants.HoldAdoption(ctx, adoption, fn)
		},
	}, func(ctx context.Context) error {
		kid, done, err := accounts.ProviderSigner(ctx, x.o.Request, rot.OldSigner, false, false)
		if err != nil || done || kid != rot.OldSigner {
			return errAbortRefused
		}
		if decide != nil {
			return decide(ctx)
		}
		return nil
	})
}

// ROW SHARE conflicts with the signer's EXCLUSIVE through COMMIT but
// allows sign-in and the independent read-only snapshots. Take it before
// the first snapshot so a commit preceding the lock is visible.
func holdSigning(ctx context.Context, db *gorm.DB, fn func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var proof error
	held := false
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("LOCK TABLE provider_realms IN ROW SHARE MODE NOWAIT").Error; err != nil {
			if rdb.IsLockNotAvailable(err) {
				return provider.ErrSwitchLocked
			}
			return provider.ErrSwitchUnexcluded
		}
		held = true
		proof = fn(ctx)
		return tx.Exec("SELECT 1").Error
	})
	if err != nil {
		if held {
			return errors.Join(proof, provider.ErrHoldLost)
		}
		if errors.Is(err, provider.ErrSwitchLocked) {
			return provider.ErrSwitchLocked
		}
		return provider.ErrSwitchUnexcluded
	}
	return proof
}

// abortHolds are the database holds an abort decision can run under.
type abortHolds struct {
	password func(ctx context.Context, area string, fn func(context.Context) error) error
	adoption func(ctx context.Context, fn func(context.Context) error) error
	signing  func(ctx context.Context, fn func(context.Context) error) error
}

// exclude runs decide under the hold of this rotation's credential and
// names what a refusal means.
func (x *rotationRun) exclude(ctx context.Context, holds abortHolds, decide func(context.Context) error) error {
	if decide == nil {
		decide = func(context.Context) error { return nil }
	}
	var err error
	switch x.o.Credential {
	case "identity-db":
		err = holds.password(ctx, "user-management", decide)
	case "fleet-db":
		err = holds.password(ctx, "fleet", decide)
	case "adoption":
		err = holds.adoption(ctx, decide)
	case "signing":
		err = holds.signing(ctx, decide)
	case "trust":
		err = decide(ctx)
	default:
		return errAbortRefused
	}
	switch {
	case errors.Is(err, provider.ErrHoldLost):
		return errors.Join(err, errAbortHoldLost)
	case errors.Is(err, provider.ErrSwitchLocked):
		return errAbortLocked
	case errors.Is(err, provider.ErrSwitchUnexcluded):
		return errAbortRefused
	}
	return err
}

// abort runs under the cluster lease. The proof that nothing switched and
// the "aborting" CAS share that one lease, proof first.
func (x *rotationRun) abort(ctx context.Context) error {
	r := x.r
	l := r.fence.lifecycle
	user := x.run.operator
	if err := x.inputs(ctx); err != nil {
		return err
	}
	if user != x.run.operator {
		return errCandidate
	}
	if err := x.direction(l.state.Rotation.Step); err != nil {
		return err
	}
	if err := x.validate(ctx); err != nil {
		return err
	}
	if len(x.stale) != 0 {
		// Forget the staged Secrets confirmed absent, still under the
		// exclusion, before anything else is written.
		if err := x.unswitched(ctx, x.repair); err != nil {
			return err
		}
	}
	if err := r.start(ctx); err != nil {
		return err
	}
	if err := x.fenceUninstall(ctx); err != nil {
		return err
	}
	rechecked := false
	if step := l.state.Rotation.Step; step == "staging" || step == "draining" {
		// The durable decision is taken while the database excludes every
		// switch: a commit cannot land between the last proof and this CAS.
		if err := x.unswitched(ctx, func(ctx context.Context) error {
			if err := x.advance(ctx, "aborting"); err != nil {
				return err
			}
			// Keep the original signing hold across the CAS and the fresh
			// proof. A retry starting at aborting takes its own hold below.
			if x.o.Credential == "signing" {
				rechecked = true
				return x.unswitched(ctx, nil)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	// The original signer stays. Publication proves the endpoints still
	// advertise it.
	r.signer = l.state.Rotation.OldSigner
	if l.state.Rotation.Step == "aborting" && !rechecked {
		// The hold excluded cooperating dcctl writers, and only while its
		// session lived. The runtime role can change its own password without
		// the lock. Prove again before the first step that cannot be taken
		// back: a switch found now leaves "aborting" for the forward run.
		if err := x.unswitched(ctx, nil); err != nil {
			return err
		}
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
		if err := x.discard(ctx); err != nil {
			return err
		}
	}
	if l.state.Rotation.Step != "restoring" {
		return errReceipt
	}
	var err error
	if r.versions, err = r.secretVersions(ctx); err != nil {
		return err
	}
	if err = x.settle(ctx); err != nil {
		return err
	}
	if live, e := r.ownership(ctx); e != nil {
		return e
	} else if e = l.compare(live); e != nil {
		return e
	}
	if err = r.stage(ctx); err != nil {
		return err
	}
	return r.proveAndPublish(ctx, nil)
}

// discard deletes the Secrets this rotation staged, each only with the UID
// the receipt recorded for it from a create reply, and its resourceVersion,
// as preconditions, then names the original generation again. A Secret of
// the expected name that the receipt does not record is foreign and stops
// the abort. One whose create reply was lost is ambiguous and stops it too.
func (x *rotationRun) discard(ctx context.Context) error {
	l := x.r.fence.lifecycle
	api := x.run.s.api
	for _, base := range x.o.replacements() {
		if l.state.Generations[base] != l.state.Operation.Request {
			return errReceipt
		}
		name := l.state.Generations.name(base)
		key := "Secret/" + name
		uid := l.state.Objects[key]
		obj, err := api.Get(ctx, name, metav1.GetOptions{})
		// A receipt without the mark cannot tell an acknowledged UID from one
		// an earlier build took after a lost reply.
		if !l.state.Rotation.Marked || slices.Contains(l.state.Rotation.Unacknowledged, key) {
			if !apierrors.IsNotFound(err) {
				return ambiguousStaged(key, !l.state.Rotation.Marked)
			}
			if err = x.forget(ctx, key); err != nil {
				return err
			}
			continue
		}
		if apierrors.IsNotFound(err) && uid == "" {
			continue
		}
		if err != nil || uid == "" || obj.UID != uid || obj.ResourceVersion == "" || obj.DeletionTimestamp != nil {
			return ownershipError(key)
		}
		version := obj.ResourceVersion
		if err = l.plan(ctx, "delete "+key, ""); err != nil {
			return err
		}
		if err = providerWrite(ctx, x.r.fence.claim, key, func(ctx context.Context) error {
			return api.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &version}})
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
	s := l.state
	rot := *s.Rotation
	if len(rot.Unacknowledged) != 0 {
		return errReceipt
	}
	rot.Step = "restoring"
	s.Rotation = &rot
	s.Generations = maps.Clone(rot.From)
	return l.save(ctx, s)
}

// settle drains a running provider Deployment whose template no longer
// matches the one the restored release computes, and waits out any drain
// already under way until every old consumer has exited. Its inputs changed while
// the rotation was open: an immutable Secret recreated with the original
// content carries a new UID, and so a new template annotation. Reconcile
// then restores a drained Deployment, as the forward rotation does.
func (x *rotationRun) settle(ctx context.Context) error {
	r := x.r
	for _, name := range []string{providerService, identityService} {
		key := "Deployment/" + name
		want := r.phases[providerPrivatePhase].objects[key]
		if want == nil {
			return errRevision
		}
		live, err := r.c.dyn.Resource(providerResource(want)).Namespace(r.p.Namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil || !r.owned(live) || live.GetUID() != r.fence.lifecycle.state.Objects[key] {
			return ownershipError(key)
		}
		n, ok, err := unstructured.NestedInt64(live.Object, "spec", "replicas")
		if err != nil || !ok || n < 0 {
			return ownershipError(key)
		}
		desired := want.DeepCopy()
		r.pinTemplate(desired)
		r.stamp(desired, 0)
		// A drain already under way (replicas 0, old pods still terminating)
		// must also finish before reconcile may scale anything back up.
		if n == 0 || !containsDesired(live.Object, desired.Object) {
			return x.drain(ctx)
		}
	}
	return nil
}

// forgetAbsent finds the staged Secrets that are confirmed absent and
// forgets them in memory so the inventory accepts their absence. An abort
// looks at the ones the receipt records, with no write pending on them, and
// repair persists what it finds under the lease and the exclusion.
//
// A forward run also looks at every staged Secret the receipt names by its
// generation, recorded or not, and at one whose create is still pending.
// Its re-staging is several writes: the inventory without the UID, then the
// create intent, then the create. So what it owes must follow from the
// receipt alone, never from what an interrupted run held in memory. It goes
// on only if its database pass finds the switch landed; a Secret present
// under a staged name that the receipt does not record still refuses, as
// foreign, in the inventory comparison.
func (x *rotationRun) forgetAbsent(ctx context.Context) error {
	l := x.r.fence.lifecycle
	s := l.state
	keys := slices.Sorted(maps.Keys(s.Objects))
	keys = append(keys, s.Rotation.Unacknowledged...)
	if !x.o.Abort {
		keys = append(keys, s.stagedKeys()...)
	}
	for _, key := range keys {
		if !s.stagedKey(key) || slices.Contains(x.stale, key) {
			continue
		}
		if strings.HasSuffix(s.Operation.Pending, " "+key) && (x.o.Abort || s.Operation.Pending != "create "+key) {
			continue
		}
		_, err := x.r.c.typed.CoreV1().Secrets(x.r.p.Namespace).Get(ctx, strings.TrimPrefix(key, "Secret/"), metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			x.stale = append(x.stale, key)
		} else if err != nil {
			return ownershipError(key)
		}
	}
	for _, key := range x.stale {
		l.state = withoutStaged(l.state, key)
	}
	return nil
}

// repair persists what forgetAbsent found, after confirming each Secret is
// still absent.
func (x *rotationRun) repair(ctx context.Context) error {
	for _, key := range x.stale {
		if _, err := x.r.c.typed.CoreV1().Secrets(x.r.p.Namespace).Get(ctx, strings.TrimPrefix(key, "Secret/"), metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			return ownershipError(key)
		}
	}
	l := x.r.fence.lifecycle
	if err := l.save(ctx, l.state); err != nil {
		return err
	}
	x.stale = nil
	return nil
}

// forget drops one confirmed-absent staged Secret from the receipt.
func (x *rotationRun) forget(ctx context.Context, key string) error {
	l := x.r.fence.lifecycle
	return l.save(ctx, withoutStaged(l.state, key))
}

func withoutStaged(s providerReceipt, key string) providerReceipt {
	s.Objects = maps.Clone(s.Objects)
	delete(s.Objects, key)
	rot := *s.Rotation
	rot.Unacknowledged = slices.DeleteFunc(slices.Clone(rot.Unacknowledged), func(k string) bool { return k == key })
	if len(rot.Unacknowledged) == 0 {
		rot.Unacknowledged = nil
	}
	s.Rotation = &rot
	return s
}

// resume takes an aborting rotation back to "draining" after the forward
// run's database pass, under this lease, found a switch in place. The staged
// Secrets are derived from the same request and candidate, so any the abort
// already deleted are created again exactly.
func (x *rotationRun) resume(ctx context.Context) error {
	if !x.landed {
		return errAborting
	}
	r := x.r
	l := r.fence.lifecycle
	if err := r.finish(ctx); err != nil {
		return err
	}
	g := providerGenerations{}
	maps.Copy(g, l.state.Rotation.From)
	for _, base := range x.o.replacements() {
		g[base] = l.state.Operation.Request
	}
	if !maps.Equal(g, l.state.Generations) {
		return errReceipt
	}
	if err := x.outputs(ctx, g, true, true); err != nil {
		return err
	}
	x.stale = nil
	return x.advance(ctx, "draining")
}
