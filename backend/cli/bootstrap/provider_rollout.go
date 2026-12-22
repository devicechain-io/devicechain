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
	"net/url"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/secrets"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
)

// ErrAwaitingEnrollment is the planned stop of an installation: the private workloads are verified
// and the first operator has to enrol. A caller must compare it with ==. errors.Is also finds it
// beside a second failure, such as a lost lease, and that run did not stop as planned.
var ErrAwaitingEnrollment = errors.New("private rollout ready. Complete provider enroll and separately authorized provider finalize, then repeat install without --temporary-file. For uncertain enrollment, compare provider resolve with the original incarnation and use provider recover if needed")

type providerRollout struct {
	brokerVersion                string
	policyHistory, brokerHistory string

	refs                 providerGenerations
	previous             *providerRollout
	firstRevision        int
	signer               string
	retiredPods          map[types.UID]bool
	source               *providerRollout // qualified pre-upgrade chart, never supplied by Helm
	sourceRevisionNumber int
	upgradeSchemas       [2]providerUpgradeSchema
	upgradeRequest       string
	// A qualified upgrade source verifies its live pods against the pair's
	// pinned digests, not this binary's stamped manifest.
	qualifiedSource bool
	sourceRunning   map[string][]string

	o        ProviderInstallOptions
	p        providerPlan
	c        providerInstallCluster
	img      providerImages
	chart    *chart.Chart
	phases   [4]phaseRender
	last     *release.Release
	view     *releaseView // see releaseView
	phase    providerInstallPhase
	before   providerReceipt
	started  bool
	fence    *providerInstallFence
	trust    map[string][]byte
	routes   [2]routeTarget
	record   publicationRecord
	workload string
	versions map[string]string
	policyCA string
	certs    [2]servingCertificate
	proof    gatewayProof
	timeout  time.Duration
	probe    func(context.Context, providerEndpoint) error
	external func(context.Context, gatewayProof, int) error
	verify   func(context.Context, bool) error
	adoption func(ctx context.Context, inputs map[string][]byte, key string) provider.DatabaseReport
}

func providerRoutes(issuer, console *url.URL) [2]routeTarget {
	return [2]routeTarget{{issuerRoute, "fleet-issuer", "HTTPRoute", identityService, httpRouteGVR, issuer}, {consoleRoute, "fleet-console", "TLSRoute", providerService, tlsRouteGVR, console}}
}

func newProviderRollout(o ProviderInstallOptions, p providerPlan, c providerInstallCluster, img providerImages) (*providerRollout, error) {
	ch, err := fleetChart(img.operator.Tag)
	if err != nil {
		return nil, errRevision
	}
	issuer, _ := url.Parse(p.Issuer)
	console, _ := url.Parse(strings.TrimSuffix(p.Callback, builtinProviderCallback))
	r := &providerRollout{o: o, p: p, c: c, img: img, chart: ch, timeout: helmTimeout, view: &releaseView{},
		fence:  &providerInstallFence{k: c.typed, uid: p.ClusterUID},
		routes: providerRoutes(issuer, console)}
	r.probe, r.external, r.verify = r.probeEndpoint, r.outside, r.prepared
	r.adoption = func(ctx context.Context, inputs map[string][]byte, key string) provider.DatabaseReport {
		return p.installDatabases(inputs).VerifyAdoption(ctx, p.Project, key)
	}
	if err := r.render(ch); err != nil {
		return nil, err
	}
	return r, nil
}

func deployProvider(ctx context.Context, o ProviderInstallOptions, p providerPlan, c providerInstallCluster, img providerImages, out io.Writer, steps providerInstallSteps) error {
	r, err := newProviderRollout(o, p, c, img)
	if err != nil {
		return err
	}
	return r.deploy(ctx, out, steps)
}

// Replacement pods can land on any node, even if the current pods report
// only index digests. Check the caller before taking the lease, and again
// under the lease in rotation and upgrade preflight.
func (c providerInstallCluster) requireNodeAccess(ctx context.Context) error {
	review := executorResourceReview("get", "", "nodes", "", "")
	review.Resource.Version = "v1"
	check := executorAccessRequirement{Description: "provider image verification", Alternatives: [][]executorReview{{review}}}
	if err := reviewAccessRequirements(ctx, c.typed, []executorAccessRequirement{check}); err != nil {
		return errors.New("provider image verification requires cluster-wide permission to get nodes. Check the dcctl identity and its SelfSubjectAccessReview access")
	}
	return nil
}

func (r *providerRollout) deploy(ctx context.Context, out io.Writer, steps providerInstallSteps) error {
	o, p, c := r.o, r.p, r.c
	if err := r.inspect(ctx); err != nil {
		return err
	}
	if r.phase != providerObserverPhase && o.ReplacePendingTrust {
		return errors.New("cannot replace trust after provider rollout")
	}
	var err error
	if r.trust, err = o.consoleTrust(p); err != nil {
		return err
	}
	if r.uninstalling() {
		if err = r.checkUninstall(ctx); err != nil {
			return err
		}
	} else if r.phase == providerObserverPhase {
		if err = r.certificates(ctx); err != nil {
			return err
		}
		if _, err = r.gateway(ctx); err != nil {
			return err
		}
		if err = r.exposure(ctx, 0); err != nil {
			return err
		}
		// An earlier offline install may have completed without making
		// the first Helm write. Do not require its consumed temporary
		// password or replay migrations. Repeat the exclusive proof below.
		if r.retained() {
			if err = r.checkRetained(ctx); err != nil {
				return err
			}
		} else if o.ReplacePendingTrust || r.verify(ctx, false) != nil {
			steps.rollout = r
			err = o.prepareProvider(ctx, p, c, io.Discard, steps)
		}
	} else if err = r.verify(ctx, false); err != nil {
		return err
	}
	if err == nil && r.fence.claim == nil {
		err = r.fence.acquireSettled(ctx, o.Context)
	}
	if r.fence.claim == nil {
		if err == nil {
			return errors.New("provider installation requires the dcctl cluster lease")
		}
		return err
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	r.fence.claim.cancelWorkOnLoss(cancel)
	if err == nil && r.uninstalling() {
		err = r.uninstall(work)
	} else if err == nil {
		err = r.run(work)
	}
	if releaseErr := r.fence.claim.ReleaseHeld(context.WithoutCancel(ctx)); releaseErr != nil {
		return errors.Join(err, errors.New("provider cluster lease lost or release unverified"))
	}
	return r.report(out, err)
}

func (r *providerRollout) report(out io.Writer, err error) error {
	if err != nil {
		return err
	}
	if r.uninstalling() {
		return r.reportRetained(out)
	}
	if r.phase != providerPublishPhase || r.last == nil || r.last.Info.Status != release.StatusDeployed {
		return errRevision
	}
	if _, err = fmt.Fprintln(out, "Provider sign-in:", r.routes[1].origin.String()); err != nil {
		return errors.New("could not write verified provider address")
	}
	return nil
}

func (r *providerRollout) custody(ctx context.Context) (*providerRun, string, string, error) {
	p, o := r.p, r.o
	user, inputs, err := providerAuthorization(ctx, r.c.typed, p, "bootstrap")
	if err != nil {
		return nil, "", "", errTarget
	}
	um, fleet, err := p.connections(inputs)
	if err != nil {
		return nil, "", "", err
	}
	s := providerSecrets{refs: r.refs, api: r.c.typed.CoreV1().Secrets(p.Namespace), binding: p.binding(), target: p.digest(), cluster: p.ClusterUID, request: r.origin(), install: r.fence, inspect: true, requireAll: true}
	key, fp, err := providerEscrow(o.Escrow, o.PassphraseFile, s.binding, false)
	if err != nil || s.authenticate(ctx, fp) != nil || len(s.seed) == 0 {
		return nil, "", "", errInstallEscrow
	}
	return &providerRun{p: p, o: o.ProviderOptions, k: r.c.typed, s: s, operator: user, inputs: inputs, um: um, fleet: fleet}, key, fp, nil
}

// Prepared accepts no pending database markers. VerifyAdoption is read-only
// and works alongside serving writers, unlike the offline activation proof.
func (r *providerRollout) prepared(ctx context.Context, final bool) error {
	run, key, fp, err := r.custody(ctx)
	if err != nil {
		return err
	}
	if err = run.publish(ctx, key); err != nil {
		return err
	}
	if err = r.checkSessionKey(ctx, run.s); err != nil {
		return err
	}
	trustSecrets := run.s
	if r.phase == providerObserverPhase && r.retained() && r.img.session == 0 && !r.uninstalling() {
		trustSecrets.requireAll = false
	}
	if _, err = trustSecrets.ensure(ctx, consoleTrust, r.trust); err != nil {
		return err
	}
	if err = r.p.checkTLS(ctx, run.s, run.inputs, r.trust["builtin.crt"]); err != nil {
		return err
	}
	ca, err := os.ReadFile(os.Getenv("PGSSLROOTCERT"))
	if err != nil || len(ca) == 0 || !bytes.Equal(ca, run.inputs["db-ca.crt"]) {
		return errProviderDB
	}
	var keys map[string]string
	if json.Unmarshal(run.inputs["adoption-keys.json"], &keys) != nil || len(keys) != 1 {
		return errCustody
	}
	var report provider.DatabaseReport
	if r.phase == providerObserverPhase && r.fence.claim != nil {
		report = r.p.checkProviderAdoption(ctx, r.c.typed, run.inputs, true, r.fence)
	} else if r.source != nil {
		defer run.close()
		if run.connect(ctx) != nil {
			return errProviderDB
		}
		report, err = r.upgradePreflightDB(ctx, run, keys[r.p.Project])
		if err != nil {
			return err
		}
	} else if r.phase == providerObserverPhase && r.retained() {
		report = r.p.installDatabases(run.inputs).VerifyAdoptionOffline(ctx, r.p.Project, keys[r.p.Project], func(ctx context.Context) bool {
			return providerGone(ctx, r.c.typed, r.p.Namespace) == nil && r.checkRelease(ctx) == nil
		})
	} else {
		report = r.adoption(ctx, run.inputs, keys[r.p.Project])
	}
	if report.State != "adoption verified" || len(report.Problems) != 0 {
		err := adoptionRefusal(report, errors.New("prepared markers and provider adoption isolation not verified"))
		if report.IsolationBroken {
			return contradicts(err)
		}
		return err
	}
	// Run after the offline proof, which refuses even our own runtime
	// sessions. Recheck on resume and before publication, never bootstrap.
	if r.afterUpgrade() {
		return r.verifyUpgradedDatabases(ctx, run, key, fp)
	}
	// An install in a restored lineage rechecks its databases on every pass, resume included.
	if !final && !r.uninstalling() && !(r.phase == providerObserverPhase && r.retained()) && !r.fence.lifecycle.state.restoredInstall() {
		return nil
	}
	if r.source == nil {
		defer run.close()
		if run.connect(ctx) != nil {
			return errProviderDB
		}
	}
	if err = r.checkRestored(ctx, run.um, run.fleet); err != nil {
		return err
	}
	p := r.p
	grants := provider.GrantOperator{DB: run.fleet.db, Project: p.Project, Binding: p.binding()}
	done, err := grants.Completed(ctx)
	if err != nil {
		return errors.New("provider finalization receipt conflicts with this realm")
	}
	if !done && final {
		return ErrAwaitingEnrollment
	}
	store, err := secrets.NewFromConfig(ctx, config.SecretsConfiguration{RootKey: key}, run.um.db)
	if err != nil {
		return errCustody
	}
	account, _ := run.operators(store, fp)
	if r.source != nil {
		if account.VerifyUpgrade(ctx) != nil {
			return errCustody
		}
		return nil
	}
	// Authenticate the retained realm and its cluster before dispatch.
	// An unfinished restore may still need private enrollment.
	if account.VerifyAccount(ctx, final) != nil {
		return errors.New("first provider enrollment not verified")
	}
	return nil
}

func (r *providerRollout) until(ctx context.Context, check func(context.Context) error) error {
	var last error
	err := wait.PollUntilContextTimeout(ctx, time.Second, r.timeout, true, func(ctx context.Context) (bool, error) {
		if err := r.guard(ctx); err != nil {
			return false, err
		}
		e := check(ctx)
		if nodeReadFailed(e) {
			if contradicted(last) {
				return false, errors.Join(last, e)
			}
			return false, e
		}
		// Keep the first contradiction. A later poll that did not get as
		// far does not take it back. Only a complete check does.
		if !contradicted(last) {
			last = e
		}
		return e == nil, nil
	})
	if err != nil && last != nil && !nodeReadFailed(err) {
		return last
	}
	return err
}

func (f *providerInstallFence) settle(ctx context.Context) error {
	if err := f.check(ctx); err != nil {
		return err
	}
	timer := time.NewTimer(providerRequestLimit)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return f.check(ctx)
	}
}

func (r *providerRollout) run(ctx context.Context) (err error) {
	if err := r.readRevision(ctx); err != nil {
		return err
	}
	if err := r.guard(ctx); err != nil {
		return err
	}
	// published: both routes are already in place. verified: an earlier run also
	// completed the receipt, so this run published nothing it could take back.
	published, verified := false, false
	if r.phase == providerPublishPhase {
		if _, _, _, err = r.custody(ctx); err != nil {
			return err
		}
		// This synchronous installer owns the pending write under the cluster
		// lease. A new holder can continue only the same request and chart.
		if err = r.start(ctx); err != nil {
			return err
		}
		phase := r.fence.lifecycle.state.Operation.Phase
		verified = phase == completedPhase
		complete := r.last.Info.Status == release.StatusDeployed && phase != "withdrawing" ||
			phase == completedPhase && r.handingOff() && r.record.Handoff == r.o.Request
		for i, t := range r.routes {
			obj, e := r.c.dyn.Resource(t.gvr).Namespace(r.p.Namespace).Get(ctx, t.name, metav1.GetOptions{})
			if verified && e != nil && !apierrors.IsNotFound(e) {
				// Only a confirmed absence makes a completed publication incomplete.
				return fmt.Errorf("%s could not be read. dcctl changed neither route. Repeat install", t.name)
			}
			if e != nil || r.record.UID[i] == "" || !r.routeOwner(obj, i) {
				complete = false
			}
		}
		if !complete {
			if err = r.withdraw(ctx); err != nil {
				return err
			}
		}
		published = complete
	}
	r.trust, err = r.o.consoleTrust(r.p)
	if err != nil {
		return err
	}
	if err = r.certificates(ctx); err != nil {
		return err
	}
	if published {
		// Close what an unfinished publication opened. A console that an earlier run
		// completed closes only when this run read something that contradicts the
		// publication. An absent finalization receipt does. A check that could not
		// finish, such as a lost database connection from the operator host, must not
		// sign its users out, so report it instead. Both returns wrap the error, so it
		// can never pass for the planned enrollment stop.
		defer func() {
			if err == nil {
				return
			}
			if verified && !contradicted(err) && !errors.Is(err, ErrAwaitingEnrollment) {
				err = fmt.Errorf("published console recheck did not finish. Nothing it read contradicts the publication, so dcctl left both routes in place. Fix the cause and repeat install, or close them with provider uninstall: %w", err)
				return
			}
			open := r.withdraw(ctx)
			if verified && open == nil {
				err = fmt.Errorf("published console no longer matches its publication, so dcctl closed both routes: %w", err)
			}
			err = errors.Join(err, open)
		}()
	}
	if r.proof, err = r.gateway(ctx); err != nil {
		return err
	}
	if r.phase == providerObserverPhase && r.retained() {
		if err = r.attach(ctx); err != nil {
			return err
		}
	}
	if r.versions, err = r.secretVersions(ctx); err != nil {
		return err
	}
	if err = r.verify(ctx, false); err != nil {
		return err
	}
	if r.phase != providerPublishPhase {
		if !r.started {
			if err = r.start(ctx); err != nil {
				return err
			}
		}
		if err = r.stage(ctx); err != nil {
			return err
		}
	}
	if err = r.verify(ctx, true); err != nil {
		return err
	}
	if err = r.backendTLS(ctx, r.proof); err != nil {
		return err
	}
	if published {
		// A pod being replaced from the same template is not drift. Let it finish.
		settle, cancel := context.WithTimeout(ctx, providerRecheckWait)
		err = r.until(settle, func(ctx context.Context) error { return r.ready(ctx, true) })
		cancel()
		if err != nil {
			return err
		}
	}
	return r.proveAndPublish(ctx, nil)
}

func (r *providerRollout) proveAndPublish(ctx context.Context, retire func(context.Context) error) (err error) {
	if r.afterUpgrade() && r.signer == "" {
		return errCustody
	}
	inventory, err := r.snapshot(ctx)
	if err != nil {
		return err
	}
	r.workload = inventory.publishedDigest()
	if r.phase == providerPublishPhase {
		if err := inventory.matchesPublication(r.record.Workload); err != nil {
			return contradicts(err)
		}
	}
	for _, service := range []providerInventory{inventory.identity, inventory.console} {
		for _, ep := range service.endpoints {
			if err = r.probe(ctx, ep); err != nil {
				return err
			}
		}
	}
	if r.phase == providerPublishPhase {
		// Recheck a prior successful publication in place.
		if err = r.unchanged(ctx, inventory, 2); err != nil {
			return err
		}
	} else {
		if err = r.unchanged(ctx, inventory, 0); err != nil {
			return err
		}
		if retire != nil {
			if err = retire(ctx); err != nil {
				return err
			}
			if err = r.unchanged(ctx, inventory, 0); err != nil {
				return err
			}
		}
		if err = r.publish(ctx, inventory); err != nil {
			return err
		}
		// A route can disappear between the publication proof and
		// collecting the final inventory. Close its peer on failure.
		defer func() {
			if err != nil && r.fence.lifecycle.state.Operation.Phase != completedPhase {
				err = errors.Join(err, r.withdraw(ctx))
			}
		}()
	}
	live, err := r.ownership(ctx)
	if err != nil {
		return err
	}
	if err = r.fence.lifecycle.complete(ctx, live); err != nil {
		return err
	}
	if live.Operation.Kind == "rotate" || r.handingOff() && r.last.Info.Status == release.StatusPendingUpgrade {
		return r.markDeployed(ctx)
	}
	return nil
}

func (r *providerRollout) stage(ctx context.Context) error {
	var err error
	if err = r.boundary(ctx, 0); err != nil {
		return err
	}
	for i, t := range r.routes {
		obj := r.route(i)
		r.stamp(obj, r.last.Version+1)
		if err = r.guard(ctx); err != nil {
			return err
		}
		dry, e := r.createRoute(ctx, i, obj, metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
		if e != nil || !r.matchesRoute(dry, i) {
			return fmt.Errorf("%s server dry-run refused or mutated", t.name)
		}
	}
	for _, phase := range []providerInstallPhase{providerIdentityPhase, providerPrivatePhase} {
		if r.phase > phase {
			continue
		}
		if r.phase < phase {
			if err = r.begin(ctx, phase); err != nil {
				return err
			}
		}
		if err = r.reconcile(ctx); err != nil {
			return err
		}
		if err = r.until(ctx, func(ctx context.Context) error { return r.ready(ctx, phase == providerPrivatePhase) }); err != nil {
			return err
		}
		if phase == providerIdentityPhase {
			// The broker controller has now provisioned its claim.
			live, e := r.ownership(ctx)
			if e != nil {
				return e
			}
			if live.Objects["PersistentVolumeClaim/"+brokerClaim] == "" {
				return ownershipError("PersistentVolumeClaim/" + brokerClaim)
			}
			if e = r.fence.lifecycle.start(ctx, live); e != nil {
				return e
			}
		}
		if err = r.finish(ctx); err != nil {
			return err
		}
		if err = r.boundary(ctx, 0); err != nil {
			return err
		}
	}
	return nil
}

func (r *providerRollout) boundary(ctx context.Context, open int) error {
	if err := r.guard(ctx); err != nil {
		return err
	}
	if err := r.certificates(ctx); err != nil {
		return err
	}
	g, err := r.gateway(ctx)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(g, r.proof) {
		return errors.New("fleet-login-gateway changed during verification")
	}
	if err = r.exposure(ctx, open); err != nil {
		return err
	}
	if open > 0 {
		if err = r.backendTLS(ctx, g); err != nil {
			return err
		}
		for i := 0; i < open; i++ {
			t := r.routes[i]
			obj, e := r.c.dyn.Resource(t.gvr).Namespace(r.p.Namespace).Get(ctx, t.name, metav1.GetOptions{})
			if e != nil || !r.routeOwner(obj, i) {
				return refuse(e, fmt.Errorf("%s route ownership or configuration changed", t.name))
			}
			if err = r.accepted(obj, i, g); err != nil {
				return err
			}
		}
	}
	return r.external(ctx, g, open)
}

type privateInventory struct {
	console, identity providerInventory
	inputs            map[string]string
	historical        map[string]string
}

func (r *providerRollout) snapshot(ctx context.Context) (privateInventory, error) {
	var s privateInventory
	var err error
	if s.identity, err = r.rollout(ctx, identityService); err != nil {
		return s, err
	}
	s.console, err = r.rollout(ctx, providerService)
	if err == nil {
		s.inputs, err = r.inputVersions(ctx)
		s.historical = map[string]string{"issuer-ca": r.policyHistory, "broker-config": r.brokerHistory}
	}
	return s, err
}

func (r *providerRollout) unchanged(ctx context.Context, inventory privateInventory, open int) error {
	if err := r.boundary(ctx, open); err != nil {
		return err
	}
	if err := r.ready(ctx, true); err != nil {
		return err
	}
	now, err := r.snapshot(ctx)
	if err != nil {
		return err
	}
	if r.retiredPods != nil {
		if !reflect.DeepEqual(inventory, now) {
			return errors.New("provider endpoints changed after rotation proof")
		}
		if err = r.rotationConsumers(ctx, &now); err != nil {
			return err
		}
	}
	if r.afterUpgrade() {
		if err := providerReplicas(ctx, r.c.typed, r.p.Namespace, r.fence.lifecycle.state.Objects); err != nil {
			return err
		}
	}
	if (r.source != nil || r.afterUpgrade()) && (!maps.Equal(inventory.identity.endpoints, now.identity.endpoints) || !maps.Equal(inventory.console.endpoints, now.console.endpoints)) {
		return errors.New("provider endpoint replaced after private verification")
	}
	if inventory.digest() != now.digest() {
		return contradicts(errors.New("provider workload or immutable inputs changed after private verification"))
	}
	if open == 0 {
		if err := r.backendTLS(ctx, r.proof); err != nil {
			return err
		}
	}
	return r.guard(ctx)
}

func (r *providerRollout) createRoute(ctx context.Context, i int, obj *unstructured.Unstructured, opts metav1.CreateOptions) (live *unstructured.Unstructured, err error) {
	t := r.routes[i]
	err = providerWrite(ctx, r.fence.claim, t.name, func(ctx context.Context) error {
		live, err = r.c.dyn.Resource(t.gvr).Namespace(r.p.Namespace).Create(ctx, obj, opts)
		return err
	})
	return
}

func (r *providerRollout) publish(ctx context.Context, inventory privateInventory) (err error) {
	if err = r.begin(ctx, providerPublishPhase); err != nil {
		return err
	}
	uncertain := false
	defer func() {
		if err != nil {
			if uncertain {
				if e := r.fence.settle(ctx); e != nil {
					err = errors.Join(err, e)
					return
				}
			}
			err = errors.Join(err, r.withdraw(ctx))
		}
	}()
	for i, t := range r.routes {
		if err = r.unchanged(ctx, inventory, i); err != nil {
			return err
		}
		obj := r.route(i)
		if i == 1 {
			obj = r.phases[providerPublishPhase].objects["TLSRoute/"+consoleRoute].DeepCopy()
		}
		r.stamp(obj, r.last.Version)
		live, e := r.createRoute(ctx, i, obj, metav1.CreateOptions{})
		if e != nil || live == nil || live.GetUID() == "" {
			uncertain = true
			// Never retire the pending record on a first NotFound while
			// the unanswered POST might still commit.
			return fmt.Errorf("%s publication failed or acknowledgement lost", t.name)
		}
		if !r.routeOwner(live, i) {
			return ambiguousRoute(t.kind + "/" + t.name)
		}
		r.record.UID[i] = live.GetUID()
		// The receipt is the first durable acknowledgement. A successor
		// can close traffic even if the following Helm update never ran.
		l := r.fence.lifecycle
		next := l.state
		next.Operation.Withdrawal = r.withdrawal()
		if err = l.save(ctx, next); err != nil {
			return err
		}
		if err = r.status(ctx, r.last.Version, release.StatusPendingUpgrade); err != nil {
			return err
		}
		r.last.Info.Notes = r.record.notes()
		if err = r.until(ctx, func(ctx context.Context) error { return r.boundary(ctx, i+1) }); err != nil {
			return err
		}
	}
	// Close the predecessor before the final proof so no other storage
	// transition sits between that proof and marking publication deployed.
	if err = r.status(ctx, r.last.Version-1, release.StatusSuperseded); err != nil {
		return err
	}
	if err = r.unchanged(ctx, inventory, 2); err != nil {
		return err
	}
	if r.fence.lifecycle.state.Operation.Kind == "rotate" || r.handingOff() {
		return nil // keep v1.18 fenced until the completion CAS
	}
	return r.markDeployed(ctx)
}

func (r *providerRollout) withdrawal() *providerWithdrawal {
	return &providerWithdrawal{Operation: r.record.Operation, UID: r.record.UID,
		Issuer: r.routes[0].origin.Hostname(), Console: r.routes[1].origin.Hostname()}
}

func (r *providerRollout) withdraw(ctx context.Context) error {
	l := r.fence.lifecycle
	w := r.withdrawal()
	if err := l.closePublication(ctx, r.c.dyn, w); err != nil {
		return err
	}
	return r.returnPrivate(ctx, w)
}

func (r *providerRollout) returnPrivate(ctx context.Context, w *providerWithdrawal) error {
	l := r.fence.lifecycle
	// Helm may have committed an update despite a lost reply. Read it
	// again only after closing traffic, before returning to private values.
	if err := r.readRevision(ctx); err != nil || r.phase != providerPublishPhase || r.record.Operation != w.Operation || r.last.Version != l.state.Revision {
		return errRevision
	}
	if r.last.Info.Status == release.StatusDeployed {
		if err := r.status(ctx, r.last.Version, release.StatusPendingUpgrade); err != nil {
			return err
		}
		r.last.Info.Status = release.StatusPendingUpgrade
	}
	// The interrupted revision may still have a deployed predecessor.
	// Close that record as well, or Helm would see two deployed releases.
	if r.last.Info.Status == release.StatusPendingUpgrade {
		if err := r.status(ctx, r.last.Version-1, release.StatusSuperseded); err != nil {
			return err
		}
	}
	if err := r.begin(ctx, providerPrivatePhase); err != nil {
		return err
	}
	// During upgrade the new private revision is still rolling. Only
	// stage can mark it deployed after every workload has converged.
	if r.source != nil {
		return nil
	}
	if err := r.finish(ctx); err != nil {
		return err
	}
	if r.proof.uid != "" {
		if err := r.until(ctx, func(ctx context.Context) error { return r.boundary(ctx, 0) }); err != nil {
			return errors.Join(errors.New("Gateway closure unconfirmed"), err)
		}
	}
	return nil
}

func ambiguousRoute(key string) error {
	return fmt.Errorf("foreign or unacknowledged %s: close traffic externally, verify the creation UID in API audit logs and resolve the conflicting route before retrying the original request", key)
}
