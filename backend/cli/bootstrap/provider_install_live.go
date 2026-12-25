// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dcctl/operator"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const consoleTrust = "fleet-console-trust"

var errInstallEscrow = errors.New("fleet-provider-intent binds this request to one escrow. Restore the original --escrow from the publishing host or its verified encrypted .escrow-*.tmp file and retry with the same request")

func providerPublishLock(path string) error {
	return fmt.Errorf("%w: %q. Stop retries and check every host and job sharing the directory. Only if no publisher is running, both database markers are pending and neither fleet-provider-intent nor escrow exists, remove just the empty lock file and retry. If intent exists, recover the original encrypted escrow from the publishing host", errEscrowPublishLocked, path+".publishing")
}

type providerInstallFence struct {
	k         kubernetes.Interface
	uid       string
	claim     *Claim
	observer  func(context.Context) error
	lifecycle *providerLifecycle
}

func (f *providerInstallFence) target(ctx context.Context) error {
	if uid, err := ClusterUID(ctx, f.k); err != nil || uid != f.uid {
		return errors.New("provider install stopped, management cluster UID unverified")
	}
	return ctx.Err()
}

func (f *providerInstallFence) check(ctx context.Context) error {
	if err := f.target(ctx); err != nil {
		return err
	}
	if f.observer != nil {
		if err := f.observer(ctx); err != nil {
			return err
		}
	}
	if f.lifecycle != nil {
		if err := f.lifecycle.unchanged(ctx); err != nil {
			return err
		}
	}
	if f.claim == nil || f.claim.ConfirmHeldFor(ctx, fenceWriteWindow) != nil {
		return errors.New("provider install stopped, dcctl cluster lease unverified")
	}
	return nil
}

// Use the same cluster-wide lock as ClaimCluster, on the already selected
// client. An observer-only cluster may not yet have the operator namespace.
func (f *providerInstallFence) acquire(ctx context.Context, kubeContext string) error {
	ns, err := operator.Namespace()
	if err != nil {
		return errTarget
	}
	held, err := PeekClaim(ctx, f.k, ns)
	if held != nil {
		return fmt.Errorf("dcctl cluster lease unavailable: %w", heldError(held, kubeContext))
	}
	if err != nil {
		return errors.New("dcctl cluster lease unavailable")
	}
	namespaces := f.k.CoreV1().Namespaces()
	_, err = namespaces.Get(ctx, ns, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		if err := f.target(ctx); err != nil {
			return err
		}
		_, err = namespaces.Create(ctx, &v1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			err = nil
		}
	}
	if err != nil {
		return errTarget
	}
	var targetErr error
	check := func(ctx context.Context) error {
		targetErr = f.target(ctx)
		return targetErr
	}
	f.claim, err = acquireClaim(ctx, f.k, ns, "", kubeContext, check, nil)
	if err == nil {
		return nil
	}
	f.claim = nil
	// The API server's reply is not dcctl's to print. Keep dcctl's own target
	// refusal and a held lock's coordinates. Say everything else in our words.
	var busy *ClaimHeldError
	switch {
	case targetErr != nil && errors.Is(err, targetErr), errors.As(err, &busy):
		return err
	case apierrors.IsForbidden(err):
		return fmt.Errorf("cannot acquire dcctl cluster lease: this account cannot create Leases (coordination.k8s.io) in namespace %q", ns)
	}
	return errors.New("cannot acquire dcctl cluster lease. Check the management cluster and retry")
}

// Every live entry point waits out a predecessor's last bounded request
// before inspecting state for mutation. Check the receipt and lease again
// after the wait, including on recovery without Helm.
func (f *providerInstallFence) acquireSettled(ctx context.Context, kubeContext string) error {
	if err := f.acquire(ctx, kubeContext); err != nil {
		return err
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	f.claim.cancelWorkOnLoss(cancel)
	if err := f.settle(work); err != nil {
		releaseErr := f.claim.ReleaseChecked(context.WithoutCancel(ctx))
		f.claim = nil
		return errors.Join(err, releaseErr)
	}
	return nil
}

// Only PostgreSQL is substituted in the interruption tests. Custody,
// authorization, lease handling and create-only publication still run.
type providerInstallSteps struct {
	offlineOnly bool
	rollout     *providerRollout
	verify      func(context.Context, *providerRun, provider.MarkerStage) provider.DatabaseReport
	connect     func(*providerRun, context.Context) error
	seed        func(*providerRun, context.Context, string, string, io.Writer) error
	adoption    func(context.Context, *providerRun, bool) provider.DatabaseReport
}

func liveProviderSteps() providerInstallSteps {
	return providerInstallSteps{
		verify: func(ctx context.Context, r *providerRun, stage provider.MarkerStage) provider.DatabaseReport {
			return r.verifyDatabases(ctx, stage)
		},
		connect: (*providerRun).connect,
		seed:    (*providerRun).seed,
		adoption: func(ctx context.Context, r *providerRun, verifyOnly bool) provider.DatabaseReport {
			return r.p.checkProviderAdoption(ctx, r.k, r.inputs, verifyOnly, r.s.install)
		},
	}
}

func (o ProviderInstallOptions) prepareProvider(ctx context.Context, p providerPlan, c providerInstallCluster, out io.Writer, steps providerInstallSteps) error {
	if !providerWritersOffline(ctx, c.typed, p.Namespace) {
		return errors.New("provider workloads must be absent before installation")
	}
	user, inputs, err := providerAuthorization(ctx, c.typed, p, "bootstrap")
	if err != nil {
		return errTarget
	}
	um, fleet, err := p.connections(inputs)
	if err != nil {
		return err
	}
	ca, err := os.ReadFile(os.Getenv("PGSSLROOTCERT"))
	if err != nil || len(ca) == 0 || !bytes.Equal(ca, inputs["db-ca.crt"]) {
		return errors.New("PGSSLROOTCERT must point to the operator database CA")
	}
	if _, err := providerAdoption(inputs["adoption-keys.json"], p.Project); err != nil {
		return providerSecretError("fleet-provider-operator")
	}
	temporary, err := o.temporaryPassword()
	if err != nil {
		return err
	}
	trust, err := o.consoleTrust(p)
	if err != nil {
		return err
	}

	fence := &providerInstallFence{k: c.typed, uid: p.ClusterUID}
	if steps.rollout != nil {
		fence = steps.rollout.fence
		fence.observer = steps.rollout.checkRelease
	}
	r := &providerRun{o: o.ProviderOptions, p: p, k: c.typed, um: um, fleet: fleet, operator: user, inputs: inputs, temporary: temporary,
		s: providerSecrets{api: c.typed.CoreV1().Secrets(p.Namespace), cluster: p.ClusterUID, binding: p.binding(), target: p.digest(), request: o.Request, install: fence, inspect: true}}
	if err := p.checkTLS(ctx, r.s, inputs, trust["builtin.crt"]); err != nil {
		return err
	}
	stage, err := r.inspectBootstrap(ctx)
	if err != nil {
		return err
	}
	// An absent trust Secret is not permission to replace lost trust on
	// an initialized database. Require empty, pending targets for either.
	existing, err := r.s.api.Get(ctx, consoleTrust, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		existing = nil
		stage = provider.Pending
	case err != nil || existing == nil || existing.Name != consoleTrust:
		return providerSecretError(consoleTrust)
	case o.ReplacePendingTrust:
		if _, err := r.s.check(existing, existing.Data); err != nil || existing.UID == "" || existing.ResourceVersion == "" {
			return providerSecretError(consoleTrust)
		}
		stage = provider.Pending
	default:
		if _, err := r.s.check(existing, trust); err != nil {
			return providerSecretError(consoleTrust)
		}
	}
	if report := steps.verify(ctx, r, stage); len(report.Problems) != 0 {
		return errProviderDB
	}
	acquire := fence.acquireSettled
	if steps.offlineOnly {
		acquire = fence.acquire
	}
	if err := acquire(ctx, r.o.Context); err != nil {
		return err
	}
	err = r.installHeld(ctx, c, steps, trust, existing, o.ReplacePendingTrust)
	if steps.rollout != nil {
		// The caller retains this lease through rollout and publication.
		return err
	}
	if releaseErr := fence.claim.ReleaseHeld(ctx); errors.Is(releaseErr, errClaimNotHeld) {
		return errors.Join(err, errors.New("provider install stopped, dcctl cluster lease lost"))
	} else if releaseErr != nil {
		return errors.Join(err, errors.New("could not release dcctl cluster lease. Check the lease before retrying"))
	}
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out, "Provider databases bootstrapped, trust Secrets prepared and adoption isolation verified. No provider workloads or public route deployed. Enrollment and finalization remain. Sign-in is unavailable."); err != nil {
		return errors.New("could not write provider install summary")
	}
	return nil
}

func (r *providerRun) installHeld(ctx context.Context, c providerInstallCluster, steps providerInstallSteps, trust map[string][]byte, existing *v1.Secret, replace bool) error {
	fence := r.s.install
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	fence.claim.cancelWorkOnLoss(cancel)
	if err := r.bootstrapForInstall(ctx, c, steps, trust, existing, replace); err != nil {
		return err
	}
	// Bootstrap's runtime sessions must be gone before taking the
	// database activation lock. Keep the cluster lease through both proofs.
	for _, verifyOnly := range []bool{false, true} {
		if err := fence.check(ctx); err != nil {
			return err
		}
		if !providerWritersOffline(ctx, c.typed, r.p.Namespace) {
			return errors.New("provider workloads returned during installation")
		}
		report := steps.adoption(ctx, r, verifyOnly)
		if len(report.Problems) != 0 || report.State != "adoption verified" {
			if slices.Contains(report.Problems, "another fleet runtime session exists") {
				return errors.New("another fleet runtime session exists. Stop runtime connections and retry with the same request and escrow")
			}
			if report.State == "enabled, proof pending" {
				return adoptionRefusal(report, errors.New("provider adoption enabled, proof pending. Retry with the same request and escrow"))
			}
			return adoptionRefusal(report, errors.New("provider adoption isolation not verified. Keep workloads offline and retry with the same request and escrow"))
		}
	}
	return fence.check(ctx)
}

func (r *providerRun) bootstrapForInstall(ctx context.Context, c providerInstallCluster, steps providerInstallSteps, trust map[string][]byte, existing *v1.Secret, replace bool) error {
	defer r.close()
	if !providerWritersOffline(ctx, r.k, r.p.Namespace) || !c.ownsObserver(ctx, r.p.Namespace) {
		return errTarget
	}
	// Repeat the pending check under the lease. Another installer could
	// have completed between preflight and acquisition.
	if replace || existing == nil && r.o.Operation == "resume" {
		if report := steps.verify(ctx, r, provider.Pending); len(report.Problems) != 0 {
			return errProviderDB
		}
	}
	if err := steps.connect(r, ctx); err != nil {
		return errProviderDB
	}
	if steps.rollout != nil {
		user, inputs, err := providerAuthorization(ctx, r.k, r.p, "bootstrap")
		if err != nil || user != r.operator || !reflect.DeepEqual(inputs, r.inputs) {
			return errTarget
		}
		if err = steps.rollout.start(ctx); err != nil {
			return err
		}
	}
	r.s.inspect = false
	return r.run(ctx, io.Discard, func(r *providerRun, ctx context.Context, key, fp string, out io.Writer) error {
		// Publication has now proved the actual escrow destination writable.
		// Only the exact reservation inspected before acquisition may be removed.
		if existing != nil && replace {
			if err := r.s.beforeWrite(ctx); err != nil {
				return err
			}
			l := fenceFromSecrets(r.s)
			if l != nil {
				if l.state.Objects["Secret/"+consoleTrust] != existing.UID {
					return providerSecretError(consoleTrust)
				}
				if err := l.plan(ctx, "delete Secret/"+consoleTrust, ""); err != nil {
					return err
				}
			}
			pre := &metav1.Preconditions{UID: &existing.UID, ResourceVersion: &existing.ResourceVersion}
			if err := providerWrite(ctx, r.s.install.claim, "replacing provider trust", func(ctx context.Context) error {
				return r.s.api.Delete(ctx, consoleTrust, metav1.DeleteOptions{Preconditions: pre})
			}); err != nil {
				return providerSecretError(consoleTrust)
			}
			if l != nil {
				if err := l.observed(ctx, "Secret/"+consoleTrust, "", ""); err != nil {
					return err
				}
			}
		}
		s := r.s
		s.inspect = existing != nil && !replace
		if obj, err := s.ensure(ctx, consoleTrust, trust); err != nil || obj == nil {
			return providerSecretError(consoleTrust)
		}
		return steps.seed(r, ctx, key, fp, out)
	})
}

// This is a read-only pass over the same output inventory used by bootstrap.
// A matching marker, escrow or request reservation alone never permits Resuming.
func (r *providerRun) inspectBootstrap(ctx context.Context) (provider.MarkerStage, error) {
	r.o.Operation = "bootstrap"
	var key, fp string
	_, err := os.Lstat(r.o.Escrow)
	if os.IsNotExist(err) {
		if _, err := os.Lstat(r.o.Escrow + ".publishing"); !os.IsNotExist(err) {
			return provider.Pending, providerPublishLock(r.o.Escrow)
		}
		_, err = ResolveEscrowPlan("fleet:"+r.s.binding, EscrowFlags{File: r.o.Escrow, PassphraseFile: r.o.PassphraseFile})
	} else if err == nil {
		key, fp, err = providerEscrow(r.o.Escrow, r.o.PassphraseFile, r.s.binding, false)
	}
	if err != nil {
		return provider.Pending, errCustody
	}
	if err := r.s.authenticate(ctx, fp); err != nil {
		return provider.Pending, err
	}
	if err := r.publish(ctx, key); err != nil {
		return provider.Pending, err
	}
	if len(r.s.seed) != 0 {
		r.o.Operation = "resume"
		return provider.Resuming, nil
	}
	return provider.Pending, nil
}

func (s *providerSecrets) authenticate(ctx context.Context, fp string) error {
	const name = "fleet-provider-intent"
	ticket, err := s.api.Get(ctx, name, metav1.GetOptions{})
	if s.inspect && apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil || ticket == nil || ticket.Name != name {
		return providerSecretError(name)
	}
	if fp == "" || !bytes.Equal(ticket.Data["fingerprint"], []byte(fp)) {
		return errInstallEscrow
	}
	if _, err = s.check(ticket, map[string][]byte{"fingerprint": []byte(fp), "target": []byte(s.target)}, "key-seed"); err != nil {
		return providerSecretError(name)
	}
	if s.seed != nil && !bytes.Equal(s.seed, ticket.Data["key-seed"]) {
		return providerSecretError(name)
	}
	s.seed = ticket.Data["key-seed"]
	return nil
}

func (o ProviderInstallOptions) consoleTrust(p providerPlan) (map[string][]byte, error) {
	builtin, err := os.ReadFile(o.BuiltinCA)
	if err != nil || !x509.NewCertPool().AppendCertsFromPEM(builtin) {
		return nil, errors.New("invalid --builtin-ca bundle")
	}
	managed, err := json.Marshal(p.Managed)
	if err != nil {
		return nil, errTarget
	}
	data := map[string][]byte{"builtin.crt": builtin, "managed.json": managed}
	if p.ExternalIssuer != "" {
		ca, err := os.ReadFile(o.ExternalCA)
		roots := x509.NewCertPool()
		if err != nil || !roots.AppendCertsFromPEM(ca) {
			return nil, errors.New("invalid --external-ca bundle")
		}
		raw, err := os.ReadFile(o.ExternalPins)
		console, parseErr := url.Parse(strings.TrimSuffix(p.Callback, builtinProviderCallback))
		if parseErr != nil || console == nil {
			return nil, errTarget
		}
		if problems := validateExternalPins(raw, err, console); len(problems) != 0 {
			return nil, errors.Join(problems...)
		}
		data["external.crt"], data["external.json"] = ca, raw
	}
	return data, nil
}
