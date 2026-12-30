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
	"slices"
	"strings"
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

// ProviderClusterOptions identifies one add, claim, renew or remove request.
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
	owner     func(context.Context, *providerRun) error
}

// RunProviderCluster publishes a verified credential before activating inventory reads.
func RunProviderCluster(ctx context.Context, o ProviderClusterOptions, out io.Writer) error {
	p, err := o.load()
	if err != nil || strings.TrimSpace(o.RemoteContext) == "" || !fleetNamespaceRE.MatchString(o.ClusterID) {
		return errTarget
	}
	switch o.Operation {
	case "add", "claim", "renew":
		if (o.Operation == "renew") != (o.ExpectedGeneration != "") {
			return errTarget
		}
	case "remove": // An omitted generation requests a read-only diagnostic.
	default:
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

func connectClusterOwner(ctx context.Context, run *providerRun) error {
	d := run.fleet
	var err error
	if d.db, err = d.open(ctx, false); err != nil {
		return errProviderDB
	}
	return d.checkRole(d.db, d.owner, true, false, false)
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
	// Enable only the two mutable Secrets. Neither belongs to the receipt.
	run.s.inspect = false
	if out == nil {
		out = io.Discard
	}
	if x.o.Operation == "remove" {
		if x.owner == nil {
			defer run.close()
			x.owner = connectClusterOwner
		}
		return x.remove(ctx, run, out)
	}
	if x.provision == nil {
		defer run.close()
		x.provision = provisionClusterDatabase
	}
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
	if x.remote() != nil {
		return errTarget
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
	_, err = fmt.Fprintf(out, "Cluster %s active generation %s expires %s. The reader will report its first observation asynchronously.\n", b.ID, b.Generation, entry.Expires.UTC().Format(time.RFC3339))
	if q.Operation == "renew" {
		reg.State = "active"
		if x.cleanup(ctx, s, g, b, reg, out) != nil {
			return errors.New("new credential works, old account revocation outstanding, repeat the same request")
		}
	}
	if err != nil {
		return errors.New("could not report cluster activation, repeat the same request")
	}
	return nil
}

func (x *providerClusterRun) remote() error {
	if x.admin == nil {
		scheme := runtime.NewScheme()
		var err error
		x.cfg, err = RestConfig(x.o.RemoteContext)
		if err != nil || dc.AddToScheme(scheme) != nil || v1.AddToScheme(scheme) != nil || rbac.AddToScheme(scheme) != nil {
			return errTarget
		}
		x.cfg.Timeout = providerRequestLimit
		x.admin, err = client.New(x.cfg, client.Options{Scheme: scheme})
		if err != nil {
			return errTarget
		}
	}
	return nil
}

func (x providerClusterRun) remove(ctx context.Context, run *providerRun, out io.Writer) error {
	if x.owner(ctx, run) != nil {
		return errProviderDB
	}
	o := x.o
	_, g := run.operators(nil, "")
	g.BeforeCommit = run.s.install.check
	uid, current, _, err := g.ClusterRegistration(ctx, o.ClusterID)
	if err != nil {
		return provider.ErrRegistration
	}
	if current.State == "" {
		return errors.New("legacy cluster, claim it first with cluster add --claim")
	}
	if o.ExpectedGeneration == "" {
		return fmt.Errorf("cluster %s is %s, repeat with --generation %s to remove it", o.ClusterID, current.State, current.Generation)
	}
	q := provider.RegistrationRequest{Request: o.Request, ClusterID: o.ClusterID, EnrollmentUID: uid,
		Operation: "remove", ExpectedGeneration: o.ExpectedGeneration}
	reg, err := g.RegisterCluster(ctx, q)
	if err != nil || reg.State != "removed" {
		return provider.ErrRegistration
	}
	b := readerBinding{g.Project, q.ClusterID, uid, reg.Generation, reg.Generation}
	if err := x.cleanup(ctx, run.s, g, b, reg, out); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "Cluster %s removed. Kept inventory, adoptions and placement history.\n", b.ID); err != nil {
		return errors.New("could not report removal, repeat the same request")
	}
	return nil
}

// A replayed receipt can predate a later add. Check the live generation
// before touching either cluster, then retire every superseded account.
func (x providerClusterRun) cleanup(ctx context.Context, s providerSecrets, g provider.GrantOperator, b readerBinding, reg provider.Registration, out io.Writer) error {
	uid, live, generations, err := g.ClusterRegistration(ctx, b.ID)
	if err != nil || uid != b.UID || live != reg || !slices.Contains(generations, reg.Generation) {
		return provider.ErrRegistration
	}
	if reg.State == "removed" {
		bundle, err := s.pinClusterSecret(ctx, readerSecret)
		if err != nil {
			return errCustody
		}
		if data, found := bundle.Data[b.ID]; found {
			var old readerEntry
			if json.Unmarshal(data, &old) != nil || !slices.Contains(generations, old.Generation) {
				return errCustody
			}
			b.Intent, b.Generation = old.Generation, old.Generation
			if s.writeReader(ctx, b, "", bundle.UID, bundle.ResourceVersion, nil) != nil {
				return errCustody
			}
		}
	}
	remote, cancel := context.WithTimeout(ctx, readerTokenWait)
	defer cancel()
	unavailable := x.remote() != nil
	var pending []string
	for _, generation := range generations {
		if reg.State == "active" && generation == reg.Generation {
			continue
		}
		b.Intent, b.Generation = generation, generation
		if unavailable || s.beforeWrite(remote) != nil || b.revoke(remote, x.admin) != nil {
			pending = append(pending, b.name())
		}
	}
	if len(pending) == 0 {
		return nil
	}
	if reg.State == "removed" {
		name := x.o.RemoteContext
		if !fleetNamespaceRE.MatchString(name) {
			name = "'" + strings.ReplaceAll(name, "'", "'\"'\"'") + "'"
		}
		fmt.Fprintf(out, "Cluster %s is disconnected here. A read-only token stays valid there until its account is deleted. Check that the context names that cluster, then run:\nkubectl --context %s -n %s delete clusterrolebinding,clusterrole,serviceaccount --ignore-not-found %s\n", b.ID, name, executorNamespace, strings.Join(pending, " "))
	}
	return errors.New("repeat the same request or run the printed command on the enrolled cluster")
}
