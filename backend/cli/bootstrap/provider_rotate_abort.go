// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/secrets"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
	errAbortRefused     = errors.New("provider rotation abort refused: dcctl could not prove that no credential of this rotation has switched. Retry the same request with --abort once both databases accept the current credentials. If a switch has landed, finish the rotation with the same request and inputs, without --abort")
	errAborting         = errors.New("provider rotation is being aborted. Finish the abort with the same request and --abort")
	errAborted          = errors.New("provider rotation request was aborted and changed no credential. Start a new rotation with a new request")
)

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

// nothingSwitched proves, reading only, with the current inputs and never a
// candidate, that this rotation has changed nothing outside Kubernetes: both
// runtime logins still accept their current passwords, the current adoption
// key still verifies and the signer has no record of this request.
func (x *rotationRun) nothingSwitched(ctx context.Context) error {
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
	var keys map[string]string
	if json.Unmarshal(x.run.inputs["adoption-keys.json"], &keys) != nil || len(keys) != 1 {
		return errCustody
	}
	if report := p.installDatabases(x.run.inputs).VerifyAdoption(ctx, p.Project, keys[p.Project]); len(report.Problems) != 0 || report.State != "adoption verified" {
		return errAbortRefused
	}
	kid, done, err := accounts.ProviderSigner(ctx, x.o.Request, rot.OldSigner, false, false)
	if err != nil || done || kid != rot.OldSigner {
		return errAbortRefused
	}
	return nil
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
	if err := r.start(ctx); err != nil {
		return err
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
	if step := l.state.Rotation.Step; step == "staging" || step == "draining" {
		if err := x.unswitched(ctx); err != nil {
			return err
		}
		if err := x.advance(ctx, "aborting"); err != nil {
			return err
		}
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
// the receipt recorded for it as a precondition, then names the original
// generation again. A Secret of the expected name that the receipt does not
// record is foreign and stops the abort.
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
	rot.Step = "restoring"
	s.Rotation = &rot
	s.Generations = maps.Clone(rot.From)
	return l.save(ctx, s)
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
	return x.advance(ctx, "draining")
}
