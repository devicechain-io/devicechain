// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"time"

	"github.com/devicechain-io/dc-fleet/provider"
	dc "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"helm.sh/helm/v3/pkg/release"
	v1 "k8s.io/api/core/v1"
	rbac "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ProviderClusterOptions identifies one add, claim or renew request.
// Renew pins the generation printed by the previous activation.
type ProviderClusterOptions struct {
	ProviderOptions
	RemoteContext, ClusterID, ExpectedGeneration string
}

const observerSecret = "fleet-observer-db"

type providerClusterRun struct {
	o         ProviderClusterOptions
	admin     client.Client
	cfg       *rest.Config
	provision func(context.Context, *providerRun) (string, error)
}

// RunProviderCluster publishes a verified credential before activating inventory reads.
func RunProviderCluster(ctx context.Context, o ProviderClusterOptions, out io.Writer) error {
	p, err := o.load()
	if err != nil || o.RemoteContext == "" || !fleetNamespaceRE.MatchString(o.ClusterID) ||
		(o.Operation != "add" && o.Operation != "claim" && o.Operation != "renew") || (o.Operation == "renew") != (o.ExpectedGeneration != "") {
		return errTarget
	}
	c, err := connectProviderInstall(o.Context)
	img, issues := providerInstallImages(StampedReleaseManifest())
	if err != nil || len(issues) != 0 || !c.ownsObserver(ctx, p.Namespace) {
		return errTarget
	}
	r, err := newProviderRollout(ProviderInstallOptions{ProviderOptions: o.ProviderOptions}, p, c, img)
	if err != nil {
		return errRevision
	}
	f := r.fence
	if f.acquireSettled(ctx, o.Context) != nil {
		return errors.New("could not acquire the management cluster lease")
	}
	held, cancel := context.WithCancel(ctx)
	defer cancel()
	f.claim.cancelWorkOnLoss(cancel)
	x := providerClusterRun{o: o}
	err = x.held(held, r, out)
	if f.claim.ReleaseHeld(context.WithoutCancel(ctx)) != nil {
		return errors.Join(err, errors.New("management lease release unverified, repeat the same request"))
	}
	return err
}

func provisionClusterDatabase(ctx context.Context, run *providerRun) (string, error) {
	if run.fleet.connect(ctx) != nil || run.fleet.preflight(false, false) != nil {
		return "", errProviderDB
	}
	return run.provisionObserver(ctx)
}

// Follow the completed operation without opening a new lifecycle operation.
// A rotation or upgrade may have inherited the original installation stamps.
func (x providerClusterRun) held(ctx context.Context, r *providerRollout, out io.Writer) error {
	f := r.fence
	l := providerLifecycle{f: f, api: r.c.typed.CoreV1().ConfigMaps(r.p.Namespace)}
	if l.load(ctx) != nil || l.current == nil {
		return errReceipt
	}
	op := l.state.Operation
	if op.Phase != completedPhase || (op.Kind != "install" && op.Kind != "upgrade" && op.Kind != "rotate") ||
		f.inspect(ctx, r.p, op.Request, op.Kind, r.img.operator.Tag) != nil || f.lifecycle.current == nil {
		return errReceipt
	}
	state := f.lifecycle.state
	if l.unchanged(ctx) != nil || state.Version != r.img.operator.Tag || state.Operation.Target != r.p.digest() {
		return errReceipt
	}
	r.o.Request, r.refs, r.img.session = state.origin(), state.Generations, state.Session
	if last := state.lastUpgrade(); last != nil {
		r.inheritUpgrade(last)
	}
	if r.render(r.chart) != nil || r.readRevision(ctx) != nil || r.phase != providerPublishPhase ||
		r.last.Version != state.Revision || r.last.Info.Status != release.StatusDeployed {
		return errRevision
	}
	f.observer = r.checkRelease
	live, err := r.ownership(ctx)
	if err != nil || f.lifecycle.compare(live) != nil || f.check(ctx) != nil {
		return errTarget
	}
	run, key, fp, err := r.custody(ctx)
	if err != nil || fp != state.EscrowFingerprint || run.publish(ctx, key) != nil {
		return errCustody
	}
	ca, err := os.ReadFile(os.Getenv("PGSSLROOTCERT"))
	if err != nil || len(ca) == 0 || !bytes.Equal(ca, run.inputs["db-ca.crt"]) {
		return errCustody
	}
	if x.provision == nil {
		defer run.close()
		x.provision = provisionClusterDatabase
	}
	// Enable only the two mutable Secrets. Neither belongs to the receipt.
	run.s.inspect = false
	return x.register(ctx, run, out)
}

func (s providerSecrets) pinClusterSecret(ctx context.Context, name string) (*v1.Secret, error) {
	obj, err := s.api.Get(ctx, name, meta.GetOptions{})
	if apierrors.IsNotFound(err) {
		return &v1.Secret{
			ObjectMeta: meta.ObjectMeta{Name: name, Labels: s.labels(), Annotations: s.annotations()},
			Type:       v1.SecretTypeOpaque,
		}, nil
	}
	if err != nil || obj.UID == "" || obj.ResourceVersion == "" || obj.DeletionTimestamp != nil ||
		len(obj.OwnerReferences) != 0 || obj.Type != v1.SecretTypeOpaque || obj.Immutable != nil && *obj.Immutable ||
		!maps.Equal(obj.Labels, s.labels()) || !maps.Equal(obj.Annotations, s.annotations()) {
		return nil, errCustody
	}
	return obj, nil
}

func (x providerClusterRun) register(ctx context.Context, run *providerRun, out io.Writer) error {
	o, s := x.o, run.s
	db, err := s.pinClusterSecret(ctx, observerSecret)
	if err != nil {
		return errCustody
	}
	bundle, err := s.pinClusterSecret(ctx, readerSecret)
	if err != nil {
		return errCustody
	}
	if x.admin == nil {
		scheme := runtime.NewScheme()
		x.cfg, err = RestConfig(o.RemoteContext)
		if err != nil || dc.AddToScheme(scheme) != nil || v1.AddToScheme(scheme) != nil || rbac.AddToScheme(scheme) != nil {
			return errTarget
		}
		x.admin, err = client.New(x.cfg, client.Options{Scheme: scheme})
		if err != nil {
			return errTarget
		}
	}
	e := &dc.ExecutorEnrollment{}
	if x.admin.Get(ctx, client.ObjectKey{Name: "cluster"}, e) != nil || e.UID == "" || e.DeletionTimestamp != nil {
		return errors.New("remote enrollment unavailable or deleting, run dcctl executor enroll first")
	}
	dsn, err := x.provision(ctx, run)
	if err != nil || dsn == "" {
		return errProviderDB
	}
	_, g := run.operators(nil, "")
	g.BeforeCommit = s.install.check
	q := provider.RegistrationRequest{
		Request: o.Request, ClusterID: o.ClusterID, EnrollmentUID: string(e.UID),
		Operation: o.Operation, ExpectedGeneration: o.ExpectedGeneration,
	}
	reg, err := g.RegisterCluster(ctx, q)
	if err != nil {
		return provider.ErrRegistration
	}
	b := readerBinding{g.Project, q.ClusterID, q.EnrollmentUID, reg.Generation, reg.Generation}
	var entry *readerEntry
	switch reg.State {
	case "preparing":
		if s.beforeWrite(ctx) != nil {
			return errCustody
		}
		entry, err = b.issue(ctx, x.admin, x.cfg)
		if err != nil || s.beforeWrite(ctx) != nil {
			return errCustody
		}
		api := revisionSecrets{SecretInterface: s.api, work: ctx, claim: s.install.claim, expected: db}
		db.Data = map[string][]byte{"dsn": []byte(dsn), "ca.crt": run.inputs["db-ca.crt"]}
		if db.UID == "" {
			_, err = api.Create(ctx, db, meta.CreateOptions{})
		} else {
			_, err = api.Update(ctx, db, meta.UpdateOptions{})
		}
		if err != nil || s.writeReader(ctx, b, q.ExpectedGeneration, bundle.UID, bundle.ResourceVersion, entry) != nil {
			return errCustody
		}
	case "active":
		// A completed registration is historical. Never republish on replay.
		entry = &readerEntry{}
		if json.Unmarshal(bundle.Data[b.ID], entry) != nil || entry.readerBinding != b || entry.Expires.IsZero() {
			return provider.ErrRegistration
		}
	default:
		return provider.ErrRegistration
	}
	if !b.enrolled(ctx, x.admin) {
		return errors.New("enrollment changed, verify dcctl executor enroll before retrying")
	}
	if g.ActivateCluster(ctx, q, reg.Generation) != nil {
		return errors.New("activation unconfirmed, repeat the same request")
	}
	if out == nil {
		out = io.Discard
	}
	_, err = fmt.Fprintf(out, "Cluster %s active generation %s expires %s. The reader will report its first observation asynchronously.\n", b.ID, b.Generation, entry.Expires.UTC().Format(time.RFC3339))
	if q.Operation == "renew" {
		b.Intent, b.Generation = q.ExpectedGeneration, q.ExpectedGeneration
		if s.beforeWrite(ctx) != nil || b.revoke(ctx, x.admin) != nil {
			return errors.New("new credential works, old account revocation outstanding, repeat the same request")
		}
	}
	if err != nil {
		return errors.New("could not report cluster activation, repeat the same request")
	}
	return nil
}
