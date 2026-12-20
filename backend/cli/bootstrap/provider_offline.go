// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"reflect"

	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Standalone bootstrap/resume and restore share the provider namespace
// and write the same databases. Account and grant operations remain usable
// while the installer is paused for enrollment and finalization.
func (r *providerRun) offlineLifecycle(ctx context.Context, c providerInstallCluster, out io.Writer) error {
	p, o := r.p, r.o
	kind := o.Operation
	if kind == "resume" {
		kind = "bootstrap"
	}
	f := &providerInstallFence{k: r.k, uid: p.ClusterUID}
	if err := f.inspect(ctx, p, o.Request, kind, DefaultImageVersion); err != nil {
		return err
	}
	r.s.offline = f
	history := func(ctx context.Context) *storage.Storage {
		return storage.Init(driver.NewSecrets(&revisionSecrets{SecretInterface: r.s.api, work: ctx}))
	}
	last, err := history(ctx).Last(FleetManagerReleaseName)
	if err == nil && f.lifecycle.current == nil && fleetProviderEnabled(last) && !providerStamped(last) {
		return errHelmProvider
	}
	if err != nil || !observerRelease(last, p.Namespace) || last.Namespace != p.Namespace || last.Info == nil || last.Info.Status != release.StatusDeployed || fleetProviderEnabled(last) {
		return errRevision
	}
	var target *providerRollout
	if kind == "restore" {
		img, problems := providerInstallImages(StampedReleaseManifest())
		if len(problems) > 0 {
			return errors.Join(problems...)
		}
		target, err = newProviderRollout(ProviderInstallOptions{ProviderOptions: o}, p, c, img)
		if err != nil {
			return err
		}
		target.fence = f
		if err = target.readRevision(ctx); err != nil || target.phase != providerObserverPhase {
			return errRevision
		}
	}
	f.observer = func(ctx context.Context) error {
		now, e := history(ctx).Last(FleetManagerReleaseName)
		if e != nil || !reflect.DeepEqual(last, now) || !c.ownsObserver(ctx, p.Namespace) {
			return errRevision
		}
		if obj, e := r.s.api.Get(ctx, helmReleaseSecretName(last.Name, last.Version), metav1.GetOptions{}); e != nil || obj.DeletionTimestamp != nil || f.lifecycle.current != nil && obj.UID != f.lifecycle.state.RevisionUID {
			return errRevision
		}
		if target != nil {
			if _, e := target.ownership(ctx); e != nil {
				return e
			}
			claims, e := r.k.CoreV1().PersistentVolumeClaims(p.Namespace).List(ctx, metav1.ListOptions{Limit: 1})
			if e != nil || claims.Continue != "" || len(claims.Items) != 0 || providerGone(ctx, r.k, p.Namespace) != nil {
				return errors.New("restore requires an isolated namespace with fresh broker storage")
			}
		}
		return nil
	}
	before, err := r.offlineInventory(ctx, last.Version)
	if err != nil {
		return err
	}
	if _, err = providerAdoption(r.inputs["adoption-keys.json"], p.Project); err != nil {
		return err
	}
	err = r.connect(ctx)
	if err == nil {
		err = r.checkRestore(ctx, &before)
	}
	r.close()
	if err != nil {
		return err
	}
	if err = f.acquireSettled(ctx, o.Context); err != nil {
		return err
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	f.claim.cancelWorkOnLoss(cancel)
	var buf bytes.Buffer
	err = r.offlineHeld(work, before, &buf)
	if releaseErr := f.claim.ReleaseChecked(ctx); releaseErr != nil || f.claim.Lost() {
		return errors.Join(err, errors.New("provider cluster lease lost or release unverified"))
	}
	if err != nil {
		return err
	}
	_, err = buf.WriteTo(out)
	return err
}

func (r *providerRun) offlineHeld(ctx context.Context, before providerReceipt, out io.Writer) error {
	f := r.s.offline
	user, inputs, err := providerAuthorization(ctx, r.k, r.p, r.o.Operation)
	if err != nil || user != r.operator || !reflect.DeepEqual(inputs, r.inputs) {
		return errTarget
	}
	live, err := r.offlineInventory(ctx, before.Revision)
	if err != nil {
		return err
	}
	if err = r.connect(ctx); err != nil {
		return err
	}
	if err = r.checkRestore(ctx, &live); err != nil {
		return err
	}
	if !reflect.DeepEqual(live, before) {
		return errReceipt
	}
	l := f.lifecycle
	if err = l.start(ctx, live); err != nil {
		return err
	}
	if l.state.Operation.Phase == completedPhase {
		_, err = io.WriteString(out, "Provider offline operation already completed. Check the original receipt before proceeding.\n")
		return err
	}
	if r.o.Operation == "restore" {
		if err = r.restoreIntent(ctx, live.EscrowFingerprint); err != nil {
			return err
		}
	}
	if err = r.run(ctx, out, (*providerRun).seed); err != nil {
		return err
	}
	live, err = r.offlineInventory(ctx, before.Revision)
	if err != nil {
		return err
	}
	return l.complete(ctx, live)
}

func (r *providerRun) offlineInventory(ctx context.Context, revision int) (providerReceipt, error) {
	l := r.s.offline.lifecycle
	s, e := l.inventory(ctx, revision, "preparing", false)
	if e != nil {
		return s, e
	}
	if s.Objects["Secret/"+consoleTrust] != "" {
		return s, providerSecretError(consoleTrust)
	}
	restore := r.o.Operation == "restore"
	if restore && l.current == nil && len(s.Objects) > 0 {
		return s, errCustody
	}
	if !restore && s.Objects["Secret/fleet-provider-intent"] != "" {
		r.o.Operation = "resume"
	}
	o := r.o
	var key, fp string
	if _, e = os.Lstat(o.Escrow); os.IsNotExist(e) && o.Operation == "bootstrap" && len(s.Objects) == 0 {
		_, e = ResolveEscrowPlan("fleet:"+r.p.binding(), EscrowFlags{File: o.Escrow, PassphraseFile: o.PassphraseFile})
	} else {
		key, fp, e = providerEscrow(o.Escrow, o.PassphraseFile, r.p.binding(), false)
	}
	if e != nil {
		return s, errCustody
	}
	if restore {
		s.EscrowFingerprint = fp
		if s.Objects["Secret/fleet-provider-intent"] != "" {
			if e = r.s.authenticate(ctx, fp); e != nil {
				return s, e
			}
		} else if len(s.Objects) > 0 {
			return s, errCustody
		}
	}
	if o.Operation == "resume" {
		ticket, e := r.s.api.Get(ctx, "fleet-provider-intent", metav1.GetOptions{})
		if e != nil {
			return s, errCustody
		}
		if _, e = r.s.check(ticket, map[string][]byte{"fingerprint": []byte(fp), "target": []byte(r.p.digest())}); e != nil {
			return s, errCustody
		}
	}
	r.s.inspect = true
	e = r.publish(ctx, key)
	r.s.inspect = false
	if e != nil {
		return s, e
	}
	if err := l.compare(s); err != nil {
		return s, err
	}
	if !providerWritersOffline(ctx, r.k, r.p.Namespace) {
		return s, errTarget
	}
	return s, l.f.observer(ctx)
}
