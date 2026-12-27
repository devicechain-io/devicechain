// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-k8s/imageindex"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/emailaddr"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	umconfig "github.com/devicechain-io/dc-user-management/config"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/devicechain-io/dc-user-management/providerdb"
	authentication "k8s.io/api/authentication/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// ProviderOptions contains public selectors and paths only.
type ProviderOptions struct {
	Context, Namespace, Operation, Plan, Request, Escrow, PassphraseFile, TemporaryFile, SessionFile string
	Subject, Incarnation, Issuer, Permission                                                         string
}

type managedTrust struct {
	Issuer string
	Kids   []string
}

type providerPlan struct {
	Managed []managedTrust

	ClusterUID, Namespace, Project, First, Issuer, Client, Callback, ExternalIssuer, ExternalClient string
	Identity, Fleet                                                                                 providerDatabase
}

var errTarget = errors.New("provider plan, management cluster or operator authorization refused")

func (p providerPlan) validate(namespace string) error {
	canonical, err := emailaddr.Canonical(p.First)
	issuer, e1 := url.Parse(p.Issuer)
	// The built-in issuer is also the chart's public origin. Check it before
	// binding the realm. External issuers can have a path.
	if e1 != nil || p.Issuer != "https://"+issuer.Host {
		return fmt.Errorf("%w: built-in issuer must be https://host[:port] with no path, query or fragment", errTarget)
	}
	callback, e2 := url.Parse(p.Callback)
	if err != nil || canonical != p.First || e2 != nil || callback.User != nil || issuer.Hostname() == callback.Hostname() || p.Callback != "https://"+callback.Host+"/auth/callback/builtin" ||
		umconfig.ValidateProviderLogin(p.Issuer, p.Client, p.Callback) != nil || p.ClusterUID == "" || p.Namespace != namespace || !fleetNamespaceRE.MatchString(p.Project) || !p.Identity.valid() || !p.Fleet.valid() || p.Identity.Database == p.Fleet.Database {
		return errTarget
	}
	if p.ExternalIssuer != "" || p.ExternalClient != "" {
		if p.ExternalIssuer == p.Issuer || umconfig.ValidateProviderLogin(p.ExternalIssuer, p.ExternalClient, p.Callback) != nil {
			return errTarget
		}
	}
	for _, managed := range p.Managed {
		if managed.Issuer == "" || managed.Issuer == p.Issuer || managed.Issuer == p.ExternalIssuer || len(managed.Kids) == 0 {
			return errTarget
		}
		for _, kid := range managed.Kids {
			if kid == "" {
				return errTarget
			}
		}
	}
	return nil
}

// Database hosts and management cluster change during disaster recovery.
// The application realm, project, client and database names must not.
func (p providerPlan) binding() string {
	p.Managed = nil
	p.ClusterUID, p.Identity.Host, p.Fleet.Host = "", "", ""
	p.Identity.Port, p.Fleet.Port = 0, 0
	return p.digest()
}

// digest pins the actual database destinations before disclosing a password.
func (p providerPlan) digest() string {
	raw, _ := json.Marshal(p)
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func (p providerPlan) connections(inputs map[string][]byte) (*providerConnection, *providerConnection, error) {
	seen := map[string]bool{}
	for _, k := range []string{"identity-owner", "identity-runtime", "fleet-owner", "fleet-runtime"} {
		v := string(inputs[k])
		if len(v) < 16 || seen[v] {
			return nil, nil, errCustody
		}
		seen[v] = true
	}
	makeDB := func(d providerDatabase, area, prefix, marker string) *providerConnection {
		return &providerConnection{providerDatabase: d, area: area, marker: marker, owner: d.Database, runtime: rdb.AreaRoleName(d.Database, area), ownerPass: string(inputs[prefix+"-owner"]), runtimePass: string(inputs[prefix+"-runtime"])}
	}
	return makeDB(p.Identity, providerdb.Area, "identity", providerdb.Marker(p.Issuer)), makeDB(p.Fleet, "fleet", "fleet", "devicechain-provider-fleet:v1:"+p.binding()), nil
}

func (o ProviderOptions) load() (providerPlan, error) {
	if ValidateFleetManagerTarget(o.Context, o.Namespace) != nil || o.Operation != "plan" && !fleetNamespaceRE.MatchString(o.Request) {
		return providerPlan{}, errTarget
	}
	p, err := readProviderPlan(o.Plan)
	if err != nil {
		return p, err
	}
	return p, p.validate(o.Namespace)
}

func readProviderPlan(path string) (providerPlan, error) {
	var p providerPlan
	raw, err := os.ReadFile(path)
	if err != nil {
		return p, errTarget
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF {
		return p, errTarget
	}
	return p, nil
}

const providerFinalizerSecret = "fleet-provider-finalizer"

func providerAuthorization(ctx context.Context, k kubernetes.Interface, p providerPlan, op string) (string, map[string][]byte, error) {
	cluster, err := k.CoreV1().Namespaces().Get(ctx, "kube-system", metav1.GetOptions{})
	if err != nil || string(cluster.UID) != p.ClusterUID {
		return "", nil, errTarget
	}
	review, err := k.AuthenticationV1().SelfSubjectReviews().Create(ctx, &authentication.SelfSubjectReview{}, metav1.CreateOptions{})
	if err != nil || review.Status.UserInfo.Username == "" || review.Status.UserInfo.Username == "system:anonymous" {
		return "", nil, errTarget
	}
	name := "fleet-provider-operator"
	if op == "finalize" {
		name = providerFinalizerSecret
	}
	inputs, err := k.CoreV1().Secrets(p.Namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil || string(inputs.Data["plan"]) != p.digest() {
		return "", nil, errTarget
	}
	if op == "revoke-session" && !providerRevocationReady(ctx, k, p.Namespace) {
		return "", nil, errors.New("session revocation requires a completed provider identity rollout matching this released dcctl, use revoke-all during overlap")
	}
	return review.Status.UserInfo.Username, inputs.Data, nil
}

// Check the actual images of every pod selected by the identity Service.
// A Deployment's desired image or ready count can hide an old, draining pod.
// Only this release's UM index and its verified children understand the receipt.
func providerRevocationReady(ctx context.Context, k kubernetes.Interface, namespace string) bool {
	manifest, err := StampedReleaseManifest()
	if err != nil {
		return false
	}
	artifact := releaseImageArtifacts(manifest)[providerdb.Area]
	children, err := imageindex.ValidateRelease(artifact.Index, artifact.Digest)
	if err != nil {
		return false
	}
	allowed := map[string]bool{artifact.Digest: true}
	for _, child := range children {
		allowed[child.Digest] = true
	}
	pods, err := k.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=devicechain-fleet-identity"})
	if err != nil || len(pods.Items) == 0 || pods.Continue != "" {
		return false
	}
	for i := range pods.Items {
		pod := observeFencePod(&pods.Items[i], providerdb.Area, "", providerdb.Area)
		if !pod.runningReady() || !allowed[pod.ImageDigest] {
			return false
		}
	}
	return true
}

// RunProvider is an offline operator command, separate from observer
// install/upgrade. Never propagate a driver, Kubernetes or crypto diagnostic
// through Cobra: these can include DSNs, Secret objects or response bodies.
func RunProvider(ctx context.Context, o ProviderOptions, out io.Writer) error {
	p, err := o.load()
	if err != nil {
		return err
	}
	if o.Operation == "plan" {
		return p.writeDigests(out)
	}
	dyn, _, k, err := kubeClients(o.Context)
	if err != nil {
		return errTarget
	}
	fm, err := (dynamicFleetCluster{dyn}).fleetManager(ctx)
	if err != nil || !fm.Present || fm.SpecNamespace != o.Namespace || requireOwnFleetManager(fm, o.Namespace) != nil {
		return errTarget
	}
	initial := o.Operation == "bootstrap" || o.Operation == "resume"
	restore := o.Operation == "restore"
	api := k.CoreV1().Secrets(p.Namespace)
	if initial || restore {
		op, err := (dynamicFleetCluster{dyn}).providerOperation(ctx, o.Namespace)
		if err != nil {
			return err
		}
		if op.Phase == "" {
			if err := checkProviderHistory(ctx, api); err != nil {
				return err
			}
		}
	}
	operator, inputs, err := providerAuthorization(ctx, k, p, o.Operation)
	if err != nil {
		return err
	}
	um, fleet, err := p.connections(inputs)
	if err != nil {
		return err
	}
	s := providerSecrets{api: api, cluster: p.ClusterUID, binding: p.binding(), target: p.digest(), request: o.Request}
	if initial || restore {
		if err := p.checkTLS(ctx, s, inputs, nil); err != nil {
			return err
		}
	}
	ca, err := os.ReadFile(os.Getenv("PGSSLROOTCERT"))
	if err != nil || len(ca) == 0 || !bytes.Equal(ca, inputs["db-ca.crt"]) {
		return errCustody
	}
	var temporary, sid string
	switch o.Operation {
	case "bootstrap", "resume", "reset", "recover", "create":
		temporary, err = o.temporaryPassword()
		if err != nil {
			return err
		}
	case "revoke-session":
		raw, err := os.ReadFile(o.SessionFile)
		if err != nil {
			return errCustody
		}
		sid = strings.TrimSpace(string(raw))
	}
	r := providerRun{o: o, p: p, k: k, s: s, um: um, fleet: fleet, operator: operator, inputs: inputs, temporary: temporary, sid: sid}
	defer r.close()
	if initial || restore {
		return r.offlineLifecycle(ctx, providerInstallCluster{typed: k, dyn: dyn}, out)
	}
	if err := r.connect(ctx); err != nil {
		return err
	}
	return r.run(ctx, out, (*providerRun).seed)
}

// Both entry points use the same offline operation with the clients and
// authorized inputs they inspected. Never reopen kubeconfig between steps.
type providerRun struct {
	o                        ProviderOptions
	p                        providerPlan
	k                        kubernetes.Interface
	s                        providerSecrets
	um, fleet                *providerConnection
	operator, temporary, sid string
	inputs                   map[string][]byte
	// databaseCheck replaces the real verification in tests.
	databaseCheck func(context.Context, provider.MarkerStage) provider.DatabaseReport
}

func (r *providerRun) verifyDatabases(ctx context.Context, stage provider.MarkerStage) provider.DatabaseReport {
	if r.databaseCheck != nil {
		return r.databaseCheck(ctx, stage)
	}
	return r.p.installDatabases(r.inputs).VerifyDatabases(ctx, stage)
}

func (r *providerRun) close() {
	r.um.close()
	r.fleet.close()
}

// connect is the only way to the databases, so a bootstrap cannot reach the
// step that consumes a marker without the full verification, whichever command
// started it. Callers connect again under the lease. The verification comes
// first because it refuses any other runtime session, this run's included.
func (r *providerRun) connect(ctx context.Context) error {
	resume := r.o.Operation == "resume"
	if resume || r.o.Operation == "bootstrap" {
		stage := provider.Pending
		if resume {
			stage = provider.Resuming
		}
		if len(r.verifyDatabases(ctx, stage).Problems) != 0 {
			return errProviderDB
		}
	}
	for _, d := range []*providerConnection{r.um, r.fleet} {
		if d.connect(ctx) != nil || d.preflight(r.o.Operation == "bootstrap" || resume, resume) != nil {
			return errProviderDB
		}
	}
	return nil
}

func (r *providerRun) run(ctx context.Context, out io.Writer, seed func(*providerRun, context.Context, string, string, io.Writer) error) error {
	o, s := r.o, &r.s
	if err := s.beforeWrite(ctx); err != nil {
		return err
	}
	key, fp, err := o.openProviderEscrow(ctx, *s)
	if err != nil {
		return err
	}
	if s.install != nil || o.Operation == "restore" && s.offline != nil {
		if err := s.authenticate(ctx, fp); err != nil {
			return err
		}
	}
	if err := s.beforeWrite(ctx); err != nil {
		return err
	}
	return seed(r, ctx, key, fp, out)
}

func (r *providerRun) operators(store secrets.SecretStore, fp string) (identity.ProviderOperator, provider.GrantOperator) {
	p, um, fleet := r.p, r.um, r.fleet
	accounts := identity.ProviderOperator{DB: um.db, Store: store, Issuer: p.Issuer, Callback: p.Callback, Client: p.Client, First: p.First, Operator: r.operator, Fingerprint: fp, Cluster: p.ClusterUID, Binding: p.binding()}
	for _, managed := range p.Managed {
		accounts.ManagedKids = append(accounts.ManagedKids, managed.Kids...)
	}
	grants := provider.GrantOperator{DB: fleet.db, Project: p.Project, Operator: r.operator, Issuer: p.Issuer, ExternalIssuer: p.ExternalIssuer, ExternalClient: p.ExternalClient, Binding: p.binding()}
	switch r.o.Operation {
	case "bootstrap", "resume", "restore":
		accounts.BeforeCommit = r.s.beforeWrite
		grants.BeforeCommit = r.s.beforeWrite
		grants.BeforePrepareCommit = r.s.beforeWrite
	}
	return accounts, grants
}

// Keep the two database operations in the same order as finalization.
// The identity transaction calls back just before rotating authority.
func (r *providerRun) restore(ctx context.Context, adoption []byte,
	identityRestore func(context.Context, string, func() error) error,
	fleetRestore func(context.Context, string, string, []byte) error) error {
	return identityRestore(ctx, r.o.Request, func() error {
		if err := r.s.beforeWrite(ctx); err != nil {
			return err
		}
		if err := fleetRestore(ctx, r.o.Request, r.p.ClusterUID, adoption); err != nil {
			return err
		}
		// Fleet quarantine can take time. Recheck both writers after it commits.
		return r.s.beforeWrite(ctx)
	})
}

func (r *providerRun) seed(ctx context.Context, key, fp string, out io.Writer) error {
	o, p, s := r.o, r.p, r.s
	um, fleet := r.um, r.fleet
	initial := o.Operation == "bootstrap" || o.Operation == "resume"
	restore := o.Operation == "restore"
	resume := o.Operation == "resume"
	if initial {
		if resume {
			var exists bool
			if fleet.db.Raw("SELECT to_regclass('fleet.provider_bootstraps') IS NOT NULL").Row().Scan(&exists) != nil {
				return errProviderDB
			}
			if exists {
				var done bool
				if fleet.db.Raw("SELECT EXISTS (SELECT 1 FROM fleet.provider_bootstraps)").Row().Scan(&done) != nil || done {
					return errors.New("completed provider bootstrap cannot be resumed")
				}
			}
		}
		for _, d := range []*providerConnection{um, fleet} {
			if err := s.beforeWrite(ctx); err != nil {
				return err
			}
			if d.migrate(ctx, p.Issuer, s) != nil {
				return errors.New("provider migration failed; check markers, owner roles and schema prerequisites")
			}
		}
	}
	for _, d := range []*providerConnection{um, fleet} {
		if d.verify(ctx) != nil {
			return errProviderDB
		}
	}
	store, err := secrets.NewFromConfig(ctx, config.SecretsConfiguration{RootKey: key}, um.db)
	if err != nil {
		return errCustody
	}
	accounts, grants := r.operators(store, fp)
	if initial || restore {
		adoption, err := providerAdoption(r.inputs["adoption-keys.json"], p.Project)
		if err != nil {
			return err
		}
		if restore {
			if err = r.restore(ctx, adoption, accounts.Restore, grants.Restore); err != nil {
				return errors.New("provider restore refused, verify both backups, project, adoption key and root key")
			}
		} else {
			if done, err := grants.Completed(ctx); err != nil || done {
				return errors.New("bootstrap receipt conflicts with requested operation")
			}
			if err := s.beforeWrite(ctx); err != nil {
				return err
			}
			if err = accounts.Seed(ctx, o.Request, r.temporary, resume); err != nil {
				if errors.Is(err, identity.ErrProviderEnrollment) {
					return errors.New("provider enrollment unavailable. Use the original temporary file if still valid, otherwise run offline provider resolve and recover with a fresh temporary password before retrying")
				}
				return errors.New("provider seed refused; check existing realm, request and client")
			}
			if err := s.beforeWrite(ctx); err != nil {
				return err
			}
			if err = grants.Prepare(ctx, adoption, resume); err != nil {
				return errors.New("project or adoption verifier conflict")
			}
		}
		if err = r.publish(ctx, key); err != nil {
			return err
		}
		if restore {
			_, err = fmt.Fprintln(out, "Provider restored offline. Review grants and revocations, then run provider install with this request and escrow.")
			return err
		}
		_, err = fmt.Fprintln(out, "Provider Secrets prepared. Apply the verified provider release separately. Enrollment and explicit project grants are required.")
		return err
	}
	return o.commitProviderOperation(ctx, r.k, func() error {
		return o.operate(ctx, accounts, grants, r.temporary, r.sid, out)
	})
}

func (p providerPlan) writeDigests(out io.Writer) error {
	_, err := fmt.Fprintf(out, "Target %s\nRealm %s\n", p.digest(), p.binding())
	return err
}

// Recheck after Account commits. An older replica may have returned since
// authorization and cannot enforce the individual session tombstone.
func (o ProviderOptions) commitProviderOperation(ctx context.Context, k kubernetes.Interface, commit func() error) error {
	if err := commit(); err != nil {
		return errors.New("provider operation refused; check authorization, enrollment, request ID and exact grant tuple")
	}
	if o.Operation == "revoke-session" && !providerRevocationReady(ctx, k, o.Namespace) {
		return errors.New("session revocation committed but rollout is unverified, keep access closed and use revoke-all")
	}
	return nil
}

func (o ProviderOptions) operate(ctx context.Context, a identity.ProviderOperator, g provider.GrantOperator, temp, sid string, out io.Writer) error {
	switch o.Operation {
	case "finalize":
		return a.Resolve(ctx, a.First, true, true, func(inc string) error { return g.Finalize(ctx, a.First, inc) })
	case "resolve":
		return a.Resolve(ctx, o.Subject, false, false, func(inc string) error { _, err := fmt.Fprintln(out, inc); return err })
	case "grant", "regrant", "revoke":
		change := func() error {
			return g.Change(ctx, o.Request, o.Operation, o.Issuer, o.Subject, o.Incarnation, o.Permission)
		}
		if o.Issuer == a.Issuer && o.Operation == "grant" {
			return a.Resolve(ctx, o.Subject, false, true, func(inc string) error {
				if inc != o.Incarnation {
					return errTarget
				}
				return change()
			})
		}
		return change()
	default:
		return a.Account(ctx, o.Request, o.Operation, o.Subject, o.Incarnation, temp, sid)
	}
}

func (o ProviderOptions) openProviderEscrow(ctx context.Context, s providerSecrets) (string, string, error) {
	resume := o.Operation == "resume"
	initial := o.Operation == "bootstrap" || resume
	var reserve func(string) error
	reserved := false
	if s.install != nil && !resume {
		// A second host may have inspected an empty directory and then
		// acquired the lease after the first host bound its escrow.
		if _, err := s.api.Get(ctx, "fleet-provider-intent", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			return "", "", errInstallEscrow
		}
		reserve = func(fp string) error {
			_, err := s.ensure(ctx, "fleet-provider-intent", map[string][]byte{"fingerprint": []byte(fp), "target": []byte(s.target)}, "key-seed")
			if err != nil {
				return err
			}
			reserved = true
			return s.beforeWrite(ctx)
		}
	}
	key, fp, err := providerEscrowChecked(o.Escrow, o.PassphraseFile, s.binding, initial && !resume, func() error { return s.beforeWrite(ctx) }, reserve)
	if err != nil {
		return "", "", err
	}
	if err = s.checkRoot(ctx, key); err != nil {
		return "", "", err
	}
	if initial {
		data := map[string][]byte{"fingerprint": []byte(fp), "target": []byte(s.target)}
		if s.install != nil {
			if !resume && !reserved {
				// The operator supplied an existing artifact.
				err = reserve(fp)
			}
		} else if resume {
			// An established database marker alone is never a resume ticket.
			ticket, getErr := s.api.Get(ctx, "fleet-provider-intent", metav1.GetOptions{})
			if apierrors.IsNotFound(getErr) {
				return "", "", errors.New("missing fleet-provider-intent: retry bootstrap with the original escrow only if both database markers are still pending")
			}
			if getErr != nil {
				return "", "", errCustody
			}
			_, err = s.check(ticket, data)
		} else {
			_, err = s.ensure(ctx, "fleet-provider-intent", data)
		}
		if err != nil {
			return "", "", err
		}
	}
	return key, fp, nil
}

func (p providerPlan) checkTLS(ctx context.Context, s providerSecrets, inputs map[string][]byte, builtin []byte) error {
	issuer, _ := url.Parse(p.Issuer)
	callback, _ := url.Parse(p.Callback)
	for name, host := range map[string]string{"fleet-identity-tls": issuer.Hostname(), "fleet-tls": callback.Hostname(), "fleet-identity-broker-tls": "devicechain-fleet-identity-nats"} {
		var ca []byte
		if name == "fleet-identity-tls" {
			ca = builtin
		}
		if name == "fleet-identity-broker-tls" {
			ca = inputs["broker-ca.crt"]
			if len(ca) == 0 {
				return providerSecretError(name)
			}
		}
		if err := checkProviderTLS(ctx, s.api, name, host, ca); err != nil {
			return providerSecretError(name)
		}
	}

	return nil
}

func (o ProviderOptions) temporaryPassword() (string, error) {
	raw, err := os.ReadFile(o.TemporaryFile)
	temporary := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if err != nil || len(temporary) < 24 || len(temporary) > 72 {
		return "", errCustody
	}
	return temporary, nil
}

func (r *providerRun) publish(ctx context.Context, key string) error {
	if _, err := r.s.ensure(ctx, "fleet-auth", map[string][]byte{"adoption-keys.json": r.inputs["adoption-keys.json"], "public.pem": []byte(provider.PendingIdentityTrust)}); err != nil {
		return err
	}
	return r.s.publish(ctx, key, r.um, r.fleet, r.inputs["db-ca.crt"], r.inputs["broker-ca.crt"])
}
