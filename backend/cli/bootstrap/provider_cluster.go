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
	if _, err = s.pinClusterSecret(ctx, readerSecret); err != nil {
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
	// An unfinished removal cannot be repeated once this add owns the generation,
	// so finish it first. What the remote refuses is reported after activation.
	uid, last, generations, err := g.ClusterRegistration(ctx, q.ClusterID)
	if err == nil && last.State == "removed" && uid == q.EnrollmentUID {
		old := readerBinding{g.Project, q.ClusterID, uid, last.Generation, last.Generation}
		if old.unpublish(ctx, s, generations) != nil {
			return errors.New("the entry of the removed registration is still in Secret " + readerSecret + ", nothing was added, repeat the same request")
		}
		_ = x.retire(ctx, s, old, generations, "", io.Discard)
	}
	bundle, err := s.pinClusterSecret(ctx, readerSecret)
	if err != nil {
		return errCustody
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
	_, err = fmt.Fprintf(out, "Cluster %s active generation %s expires %s. Fleet stops using the token then, but the cluster accepts it until its account is deleted. The reader will report its first observation asynchronously.\n", b.ID, b.Generation, entry.Expires.UTC().Format(time.RFC3339))
	uid, live, generations, readErr := g.ClusterRegistration(ctx, b.ID)
	if readErr != nil || uid != b.UID || live != (provider.Registration{Generation: b.Generation, State: "active"}) ||
		x.retire(ctx, s, b, generations, b.Generation, out) != nil {
		return errors.New("new credential works, old account revocation outstanding, repeat the same request")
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
	if o.ExpectedGeneration == "" && current.State == "removed" {
		request, expected, err := g.ClusterRemoval(ctx, o.ClusterID)
		if err != nil {
			return err
		}
		return fmt.Errorf("cluster %s is removed, to finish an open step repeat --request %s --generation %s", o.ClusterID, request, expected)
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
	// A replayed receipt can predate a later add, which then owns the cluster.
	again, live, generations, err := g.ClusterRegistration(ctx, q.ClusterID)
	if err != nil || again != uid || live != reg {
		return provider.ErrRegistration
	}
	b := readerBinding{g.Project, q.ClusterID, uid, reg.Generation, reg.Generation}
	var open []string
	if b.unpublish(ctx, run.s, generations) != nil {
		open = append(open, "its entry in Secret "+readerSecret+" on the management cluster")
	}
	if x.retire(ctx, run.s, b, generations, "", out) != nil {
		open = append(open, "its reader accounts on the remote cluster")
	}
	if len(open) != 0 {
		return fmt.Errorf("cluster %s is removed and its inventory no longer changes, but still open: %s. Repeat the same request: --request %s --generation %s",
			b.ID, strings.Join(open, " and "), o.Request, o.ExpectedGeneration)
	}
	if _, err := fmt.Fprintf(out, "Cluster %s removed. Kept inventory, adoptions and placement history.\n", b.ID); err != nil {
		return errors.New("could not report removal, repeat the same request")
	}
	return nil
}

// unpublish deletes the cluster's entry from the Secret that the reader mounts.
func (b readerBinding) unpublish(ctx context.Context, s providerSecrets, generations []string) error {
	bundle, err := s.pinClusterSecret(ctx, readerSecret)
	if err != nil {
		return errCustody
	}
	data, found := bundle.Data[b.ID]
	if !found {
		return nil
	}
	var old readerEntry
	if json.Unmarshal(data, &old) != nil || !slices.Contains(generations, old.Generation) {
		return errCustody
	}
	b.Intent, b.Generation = old.Generation, old.Generation
	return s.writeReader(ctx, b, "", bundle.UID, bundle.ResourceVersion, nil)
}

// retire revokes the accounts of every generation but keep, and prints what is
// still open. The caller has checked that keep, or nothing, is the live one.
func (x *providerClusterRun) retire(ctx context.Context, s providerSecrets, b readerBinding, generations []string, keep string, out io.Writer) error {
	generations = slices.DeleteFunc(slices.Clone(generations), func(g string) bool { return g == keep })
	if len(generations) == 0 {
		return nil
	}
	remote, cancel := context.WithTimeout(ctx, readerTokenWait)
	defer cancel()
	var left map[string]bool
	err := errReaderOffline
	if x.remote() == nil {
		if err = b.enrollment(remote, x.admin); err == nil {
			left, err = readerObjects(remote, x.admin)
		}
	}
	open := map[error][]string{}
	for _, generation := range generations {
		b.Intent, b.Generation = generation, generation
		each := err
		if each == nil && left[b.name()] {
			if each = s.beforeWrite(remote); each == nil {
				each = b.revoke(remote, x.admin)
			}
		}
		switch each {
		case nil:
		case errReaderOffline, errReaderEnrollment, errReaderOwnership:
			open[each] = append(open[each], b.name())
		default:
			open[errReaderCleanup] = append(open[errReaderCleanup], b.name())
		}
	}
	if len(open) == 0 {
		return nil
	}
	name := x.o.RemoteContext
	if !fleetNamespaceRE.MatchString(name) {
		name = "'" + strings.ReplaceAll(name, "'", "'\"'\"'") + "'"
	}
	fmt.Fprintf(out, "Cluster %s may still have reader accounts. A read-only token stays valid there until its account is deleted.\n", b.ID)
	if names := open[errReaderOffline]; names != nil {
		fmt.Fprintf(out, "The cluster did not answer. Repeat the request when it is back, or check that the context names that cluster, then run:\nkubectl --context %s -n %s delete clusterrolebinding,clusterrole,serviceaccount --ignore-not-found %s\n", name, executorNamespace, strings.Join(names, " "))
	}
	if names := open[errReaderEnrollment]; names != nil {
		fmt.Fprintf(out, "The cluster behind context %s does not confirm enrollment %s. dcctl deleted nothing there. Check --remote-context. Not confirmed: %s\n", name, b.UID, strings.Join(names, " "))
	}
	if names := open[errReaderOwnership]; names != nil {
		fmt.Fprintf(out, "A binding, role or account is not exactly as dcctl created it, or the cluster refused the request. dcctl left it in place. Inspect: %s\n", strings.Join(names, " "))
	}
	if names := open[errReaderCleanup]; names != nil {
		fmt.Fprintf(out, "dcctl could not confirm its own lease or receipt, so it stopped. Not revoked: %s\n", strings.Join(names, " "))
	}
	return errReaderCleanup
}
