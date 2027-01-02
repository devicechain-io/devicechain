// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kt "k8s.io/client-go/testing"
)

func installedUpgrade(t *testing.T, h *installHarness) *rolloutFixture {
	f := newRolloutFixture(t, h)
	f.judge("")
	f.writes = nil
	return f
}

// Reconstruct from the API on each attempt. The fixture supplies the
// lease and simulates controllers, owner sessions and HTTPS probes.
func (f *rolloutFixture) upgrade(id string, target providerImages, pairs providerPairs, db func(context.Context, int, bool) error) error {
	u, err := f.prepare(id, target, pairs, db)
	if err != nil {
		return err
	}
	ctx := f.t.Context()
	if err := u.inspect(ctx); err != nil {
		return err
	}
	if u.completed() {
		return nil
	}
	return u.held(ctx)
}

// prepare rebuilds the rollout the way a new dcctl process would, before
// the upgrade inspects anything.
func (f *rolloutFixture) prepare(id string, target providerImages, pairs providerPairs, db func(context.Context, int, bool) error) (*providerUpgrade, error) {
	r := f.r
	fresh, err := newProviderRollout(r.o, r.p, r.c, target)
	if err != nil {
		return nil, err
	}
	fresh.timeout, fresh.probe, fresh.external, fresh.verify = r.timeout, r.probe, r.external, r.verify
	fresh.fence.claim = r.fence.claim
	*r = *fresh
	f.checked = map[string]bool{}
	f.final, f.https = false, false
	return &providerUpgrade{r: r, request: id, pairs: pairs, database: db}, nil
}

func (f *rolloutFixture) upgradeDB(ctx context.Context, index int, migrate bool) error {
	require.NoError(f.t, f.r.exposure(ctx, 0), "migration or verification with live routes")
	stage := "verify"
	if migrate {
		stage = "migrate"
	}
	f.writes = append(f.writes, fmt.Sprintf("%s %d", stage, index))
	return nil
}

func TestProviderUpgradeRecovery(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := installedUpgrade(t, h)
	img := f.r.img
	run := func() error { return f.upgrade("next", img, nil, f.upgradeDB) }
	require.NoError(t, run())
	require.True(t, f.https)
	require.Len(t, f.checked, 4)
	steps := slices.Clone(f.writes)
	require.Equal(t, []string{"update " + lifecycleName, "delete " + consoleRoute, "delete " + issuerRoute, "migrate 0", "update " + lifecycleName, "migrate 1", "update " + lifecycleName, "verify 0", "verify 1"}, steps[:9])
	require.NoError(t, run())
	require.Equal(t, steps, f.writes, "completed request mutated the release")
	require.NoError(t, f.upgrade("another", img, nil, f.upgradeDB))
	require.ErrorContains(t, run(), "already bound")
	// A lost route POST has no acknowledged UID. The existing withdrawal
	// protocol must report ambiguity instead of deleting by name.
	for i, step := range steps {
		t.Run(fmt.Sprintf("%02d_%s", i, step), func(t *testing.T) {
			f := installedUpgrade(t, h)
			f.cut = i + 1
			// A database commit can precede its receipt. Simulate the
			// owner observing the already-applied target on reconnect.
			var committed [2]bool
			db := func(ctx context.Context, index int, migrate bool) error {
				if migrate && committed[index] {
					return nil
				}
				require.NoError(t, f.upgradeDB(ctx, index, migrate))
				if migrate {
					committed[index] = true
				}
				if f.cut == len(f.writes) {
					panic("interrupted after write")
				}
				return nil
			}
			run := func() error { return f.upgrade("next", img, nil, db) }
			require.PanicsWithValue(t, "interrupted after write", func() { _ = run() })
			f.cut = 0
			if step == "migrate 0" {
				f.refuseUpgradeTakeover()
			}
			if step == "create "+issuerRoute || step == "create "+consoleRoute {
				before := len(f.writes)
				require.ErrorContains(t, run(), "unacknowledged")
				require.Len(t, f.writes, before)
				return
			}
			require.NoError(t, run())
			require.NoError(t, f.r.exposure(t.Context(), 2))
			require.Equal(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)
			for _, migration := range []string{"migrate 0", "migrate 1"} {
				require.Equal(t, 1, strings.Count(strings.Join(f.writes, "\n"), migration))
			}
		})
	}
}

func (f *rolloutFixture) refuseUpgradeTakeover() {
	f.t.Helper()
	before := len(f.writes)
	for _, kind := range []string{"uninstall", "install"} {
		for _, request := range []string{"takeover", f.r.fence.lifecycle.state.Operation.Request} {
			fence := providerInstallFence{k: f.k}
			err := fence.inspect(f.t.Context(), f.r.p, request, kind, f.r.img.operator.Tag)
			require.ErrorContains(f.t, err, "open provider upgrade")
		}
	}
	require.Len(f.t, f.writes, before)
}

// A migration recorded in the receipt is not run again on a retry. One
// interrupted before its receipt was saved is, and the database's own
// idempotence absorbs it.
func TestProviderUpgradeRetrySkipsRecordedMigrations(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for _, c := range []struct {
		name  string
		after []string
		calls [2]int
	}{
		{"before receipt", []string{"update " + lifecycleName, "delete " + consoleRoute, "delete " + issuerRoute, "migrate 0"}, [2]int{2, 1}},
		{"after receipt", []string{"update " + lifecycleName, "delete " + consoleRoute, "delete " + issuerRoute, "migrate 0", "update " + lifecycleName}, [2]int{1, 1}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := installedUpgrade(t, h)
			img := f.r.img
			f.cut = len(c.after)
			var calls [2]int
			db := func(ctx context.Context, index int, migrate bool) error {
				if migrate {
					calls[index]++
				}
				require.NoError(t, f.upgradeDB(ctx, index, migrate))
				if f.cut == len(f.writes) {
					panic("interrupted after write")
				}
				return nil
			}
			run := func() error { return f.upgrade("next", img, nil, db) }
			require.PanicsWithValue(t, "interrupted after write", func() { _ = run() })
			require.Equal(t, c.after, f.writes)
			f.cut = 0
			require.NoError(t, run())
			require.Equal(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)
			require.Equal(t, c.calls, calls)
		})
	}
}

func TestProviderUpgradeStops(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for _, failure := range []string{"identity", "fleet", "verification", "one", "stale", "mixed", "notes", "https", "foreign", "downgrade", "unknown", "skip", "unqualified"} {
		t.Run(failure, func(t *testing.T) {
			f := installedUpgrade(t, h)
			ctx, r := t.Context(), f.r
			target := r.img
			db := func(ctx context.Context, i int, migrate bool) error {
				if migrate && (failure == "identity" && i == 0 || failure == "fleet" && i == 1) || !migrate && failure == "verification" {
					return errProviderDB
				}
				return f.upgradeDB(ctx, i, migrate)
			}
			switch failure {
			case "one", "https":
				f.bad = failure
			case "stale":
				api := f.k.DiscoveryV1().EndpointSlices("fleet")
				endpoints, e := api.Get(ctx, providerService+"-slice", metav1.GetOptions{})
				require.NoError(t, e)
				endpoints.Endpoints[1].TargetRef.UID = "old-pod"
				_, e = api.Update(ctx, endpoints, metav1.UpdateOptions{})
				require.NoError(t, e)
			case "mixed":
				pods := f.k.CoreV1().Pods("fleet")
				p, e := pods.Get(ctx, "user-management-1", metav1.GetOptions{})
				require.NoError(t, e)
				p.Status.ContainerStatuses[0].ImageID = "sha256:" + strings.Repeat("a", 64)
				_, e = pods.Update(ctx, p, metav1.UpdateOptions{})
				require.NoError(t, e)
			case "notes":
				f.changePublishedDigest()
			case "foreign":
				other := *r.last
				other.Version++
				other.Info = &release.Info{Status: release.StatusPendingUpgrade, Description: "foreign"}
				require.NoError(t, r.history(ctx, nil).Create(&other))
				f.writes = nil
			case "downgrade":
				target.operator.Tag = "v1.18.0"
			case "unknown":
				target.operator.Tag = "v2.0.0-dev"
			case "skip":
				target.operator.Tag = "v2.2.0"
			case "unqualified":
				target.operator.Tag = "v2.0.1"
			}
			err := f.upgrade("next", target, nil, db)
			require.Error(t, err)
			require.NotContains(t, err.Error(), providerDryRunCanary)
			switch failure {
			case "foreign", "downgrade", "skip", "unknown", "unqualified":
				require.Empty(t, f.writes)
				if failure == "foreign" {
					require.ErrorIs(t, err, errRevision)
				} else {
					require.ErrorIs(t, err, errUpgradePair)
				}
				return
			case "one":
				require.ErrorContains(t, err, "provider-1")
			case "stale":
				require.ErrorContains(t, err, "EndpointSlice")
				// A stale source endpoint is refused before the first write.
				require.Empty(t, f.writes)
				require.NoError(t, r.exposure(ctx, 2))
				return
			case "notes":
				require.ErrorContains(t, err, "published provider workload changed")
				// Refused before the first write, with the console still published.
				require.Empty(t, f.writes)
				require.NoError(t, r.exposure(ctx, 2))
				return
			case "mixed":
				require.ErrorContains(t, err, "user-management-1")
				// A mixed source rollout is refused before the first write.
				require.Empty(t, f.writes)
				require.NoError(t, r.exposure(ctx, 2))
				return
			case "identity":
				require.NotContains(t, f.writes, "migrate 1")
			}
			require.NoError(t, r.exposure(ctx, 0))
			if failure != "https" {
				require.NotContains(t, f.writes, "create "+issuerRoute)
			}
			if failure != "mixed" && failure != "stale" {
				f.bad = ""
				require.NoError(t, f.upgrade("next", target, nil, f.upgradeDB))
				require.True(t, f.https)
			}
		})
	}
}

func (f *rolloutFixture) changePublishedDigest() {
	t := f.t
	last, err := f.r.history(t.Context(), nil).Last(FleetManagerReleaseName)
	require.NoError(t, err)
	var record publicationRecord
	require.NoError(t, json.Unmarshal([]byte(last.Info.Notes), &record))
	record.Workload = providerPinVersion + providerHash("another workload")
	last.Info.Notes = record.notes()
	// Another writer: a plain Helm driver, not dcctl's guarded one.
	require.NoError(t, storage.Init(driver.NewSecrets(f.k.CoreV1().Secrets("fleet"))).Update(last))
	f.writes = nil
}

func TestProviderUpgradeQualifiedForward(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for _, to := range []string{"v2.1.0", "v3.0.0"} {
		t.Run(to, func(t *testing.T) { testQualifiedForward(t, h, to) })
	}
}

func testQualifiedForward(t *testing.T, h *installHarness, to string) {
	f := newRolloutFixture(t, h)
	target := f.r.img
	f.r.img.reader = false
	require.NoError(t, f.r.render(f.r.chart))
	f.judge("")
	f.writes = nil
	src := f.r.img
	require.NotContains(t, f.r.last.Manifest, "fleet-readers")
	target.operator.Tag = to
	pairs := providerPairs{{"v2.0.0", to}: {images: src}}
	require.NoError(t, f.upgrade("minor", target, pairs, f.upgradeDB))
	require.True(t, f.https)
	require.Equal(t, target.operator.Tag, f.r.fence.lifecycle.state.Version)
	require.Contains(t, f.r.last.Manifest, src.operator.ref())
	require.Contains(t, f.r.last.Manifest, "fleet-readers")
	require.NotContains(t, f.writes, "update devicechain-fleet-manager")
	var updates []string
	for _, s := range f.writes {
		if strings.HasPrefix(s, "update devicechain-") {
			updates = append(updates, s)
		}
	}
	require.Equal(t, []string{"update " + brokerService, "update " + identityService, "update " + providerService}, updates)
	f.writes = nil
	require.ErrorIs(t, f.upgrade("back", src, pairs, f.upgradeDB), errUpgradePair)
	require.Empty(t, f.writes)
	require.NoError(t, f.upgrade("again", target, nil, f.upgradeDB))
}

// A qualified source is an earlier release, absent from this binary's stamped
// manifest. Its live pods are judged against the pair's own pins.
func TestProviderUpgradeSourceDigestsComeFromThePair(t *testing.T) {
	pinned := "sha256:" + strings.Repeat("b", 64)
	child := "sha256:" + strings.Repeat("c", 64)
	other := "sha256:" + strings.Repeat("d", 64)
	plain := &providerRollout{}
	source := &providerRollout{qualifiedSource: true, sourceRunning: map[string][]string{"user-management": {child}}}
	for _, tc := range []struct {
		images            providerRunningImages
		digest            string
		verified, foreign bool
	}{
		{plain.stamped("user-management", pinned), pinned, false, false},
		{source.stamped("user-management", pinned), pinned, true, false},
		{source.stamped("user-management", pinned), child, true, false},
		{source.stamped("user-management", pinned), other, false, true},
		{source.stamped("fleet-provider", pinned), pinned, true, false},
		{source.stamped("fleet-provider", pinned), child, false, true},
	} {
		verified, foreign, err := tc.images.verify([]v1.ContainerStatus{{ImageID: tc.digest}}, func() (string, error) {
			t.Fatal("historical or unstamped image evidence must not need a node read")
			return "", nil
		})
		require.NoError(t, err)
		require.Equal(t, tc.verified, verified)
		require.Equal(t, tc.foreign, foreign)
	}
}

// A completed receipt can only start a new upgrade from the published
// release. Anything else is refused before preflight, never left to reach
// migration without an upgrade record.
func TestProviderUpgradeCompletedReceiptNeedsPublishedRelease(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := installedUpgrade(t, h)
	r, ctx := f.r, t.Context()
	u := providerUpgrade{r: r, request: "next", database: f.upgradeDB}
	require.NoError(t, u.inspect(ctx))
	require.Equal(t, completedPhase, r.fence.lifecycle.state.Operation.Phase)
	r.phase = providerPrivatePhase
	before := len(f.writes)
	require.ErrorIs(t, u.held(ctx), errReceipt)
	require.Len(t, f.writes, before)
}

// A rolled Deployment is not ready the moment its update is committed. The
// upgrade waits for identity to be ready before it rolls the console, both
// after its own update and on a retry that finds the update already there.
func TestProviderUpgradeWaitsForEachRoll(t *testing.T) {
	for _, retry := range []bool{false, true} {
		t.Run(fmt.Sprintf("retry=%v", retry), func(t *testing.T) {
			h := newInstallHarness(t)
			require.NoError(t, h.run(t))
			f := installedUpgrade(t, h)
			src := f.r.img
			target := src
			target.operator.Tag = "v2.1.0"
			pairs := providerPairs{{"v2.0.0", "v2.1.0"}: {images: src}}
			// Hold identity's readiness for this many reads after its update.
			// The fixture's own controller reads the Deployment once inside the
			// update itself. Let that read through.
			held, skip := 0, 0
			hold := 1
			if retry {
				hold = 1000
			}
			f.d.PrependReactor("update", "deployments", func(a kt.Action) (bool, runtime.Object, error) {
				if a.(kt.UpdateAction).GetObject().(*unstructured.Unstructured).GetName() == identityService {
					held, skip = hold, 1
				}
				return false, nil, nil
			})
			prependFakeReactor(&f.k.Fake, "get", "deployments", func(a kt.Action) (bool, runtime.Object, error) {
				name := a.(kt.GetAction).GetName()
				if name != identityService || held == 0 {
					return false, nil, nil
				}
				if skip > 0 {
					skip--
					return false, nil, nil
				}
				obj, err := f.k.Tracker().Get(apps.SchemeGroupVersion.WithResource("deployments"), "fleet", name)
				if err != nil {
					return false, nil, nil
				}
				held--
				if held == 0 {
					f.writes = append(f.writes, "ready "+name)
				}
				dep := obj.(*apps.Deployment).DeepCopy()
				dep.Status.UpdatedReplicas, dep.Status.ReadyReplicas, dep.Status.AvailableReplicas = 0, 0, 0
				return true, dep, nil
			})
			f.r.timeout = 3 * time.Second
			if retry {
				// The first run commits identity's update, then times out waiting.
				require.Error(t, f.upgrade("minor", target, pairs, f.upgradeDB))
				require.Contains(t, f.writes, "update "+identityService)
				require.NotContains(t, f.writes, "update "+providerService)
				f.refuseUpgradeTakeover()
				f.writes = nil
				held = 0
				// Hold again once reconcile reaches identity, which it finds
				// already updated. Reconcile follows the database checks.
				armed := false
				f.d.PrependReactor("get", "deployments", func(a kt.Action) (bool, runtime.Object, error) {
					if a.(kt.GetAction).GetName() == identityService && !armed && slices.Contains(f.writes, "verify 1") {
						armed = true
						held, skip = 1, 0
					}
					return false, nil, nil
				})
			}
			require.NoError(t, f.upgrade("minor", target, pairs, f.upgradeDB))
			ready := slices.Index(f.writes, "ready "+identityService)
			console := slices.Index(f.writes, "update "+providerService)
			require.GreaterOrEqual(t, ready, 0)
			require.Greater(t, console, ready, "console rolled before identity was ready: %v", f.writes)
		})
	}
}

// The workload digest leaves endpoints out, so a pod restarted from the same
// template after the private probe keeps it. An upgrade refuses to publish an
// endpoint it did not probe, and a retry probes the replacement.
func TestProviderUpgradeRefusesAnUnprobedEndpoint(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := installedUpgrade(t, h)
	ctx := t.Context()
	f.afterProbe = f.replaceIdentityEndpoint
	img := f.r.img
	err := f.upgrade("next", img, nil, f.upgradeDB)
	require.ErrorContains(t, err, "provider endpoint replaced after private verification")
	for _, w := range f.writes {
		require.NotEqual(t, "create "+issuerRoute, w)
		require.NotEqual(t, "create "+consoleRoute, w)
	}
	require.NoError(t, f.r.exposure(ctx, 0))
	require.NoError(t, f.upgrade("next", img, nil, f.upgradeDB))
	require.Len(t, f.checked, 4, "retry did not probe every endpoint again")
	require.NoError(t, f.r.exposure(ctx, 2))
}

func (f *rolloutFixture) replaceIdentityEndpoint() {
	t, ctx := f.t, f.t.Context()
	pods := f.k.CoreV1().Pods("fleet")
	pod, e := pods.Get(ctx, "user-management-1", metav1.GetOptions{})
	require.NoError(t, e)
	pod.UID = "replacement"
	pod.Status.ContainerStatuses[0].ContainerID = "new"
	_, e = pods.Update(ctx, pod, metav1.UpdateOptions{})
	require.NoError(t, e)
	slices := f.k.DiscoveryV1().EndpointSlices("fleet")
	s, e := slices.Get(ctx, identityService+"-slice", metav1.GetOptions{})
	require.NoError(t, e)
	s.Endpoints[1].TargetRef.UID = pod.UID
	s.ResourceVersion = "2"
	_, e = slices.Update(ctx, s, metav1.UpdateOptions{})
	require.NoError(t, e)
}

// An upgrade interrupted after recording its withdrawal resumes only over
// the routes and operation it recorded. Drift in either is refused while
// inspecting, before the resumed withdrawal writes anything.
func TestProviderUpgradeRefusesDriftedWithdrawal(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for _, drift := range []string{"operation", "route"} {
		t.Run(drift, func(t *testing.T) {
			f := installedUpgrade(t, h)
			img := f.r.img
			run := func() error { return f.upgrade("next", img, nil, f.upgradeDB) }
			f.cut = 1
			require.PanicsWithValue(t, "interrupted after write", func() { _ = run() })
			f.cut = 0
			require.Equal(t, []string{"update " + lifecycleName}, f.writes)
			ctx := t.Context()
			switch drift {
			case "operation":
				gvr := v1.SchemeGroupVersion.WithResource("configmaps")
				obj, err := f.k.Tracker().Get(gvr, "fleet", lifecycleName)
				require.NoError(t, err)
				cm := obj.(*v1.ConfigMap).DeepCopy()
				var s providerReceipt
				require.NoError(t, json.Unmarshal([]byte(cm.Data[lifecycleKey]), &s))
				require.NotNil(t, s.Operation.Withdrawal)
				s.Operation.Withdrawal.Operation = "another-operation"
				raw, err := json.Marshal(s)
				require.NoError(t, err)
				cm.Data[lifecycleKey] = string(raw)
				require.NoError(t, f.k.Tracker().Update(gvr, cm, "fleet"))
			case "route":
				obj, err := f.d.Tracker().Get(httpRouteGVR, "fleet", issuerRoute)
				require.NoError(t, err)
				u := obj.(*unstructured.Unstructured).DeepCopy()
				require.NoError(t, f.d.Tracker().Delete(httpRouteGVR, "fleet", issuerRoute))
				u.SetUID("replacement")
				require.NoError(t, f.d.Tracker().Create(httpRouteGVR, u, "fleet"))
			}
			f.writes = nil
			err := run()
			if drift == "operation" {
				require.ErrorContains(t, err, "ConfigMap/"+lifecycleName+" missing, changed or invalid")
			} else {
				require.ErrorContains(t, err, "foreign or unacknowledged HTTPRoute/"+issuerRoute)
			}
			require.Empty(t, f.writes)
			// Nothing was withdrawn: both routes are still there.
			_, err = f.d.Tracker().Get(httpRouteGVR, "fleet", issuerRoute)
			require.NoError(t, err)
			_, err = f.d.Tracker().Get(tlsRouteGVR, "fleet", consoleRoute)
			require.NoError(t, err)
			if drift == "operation" {
				require.NoError(t, f.r.exposure(ctx, 2))
			}
		})
	}
}

// Both drifts above are refused before the upgrade reaches its own route
// check: the receipt by the withdrawal recovery, the route by ownership. The
// upgrade's route check is the last line behind them, so it is judged
// directly on a retry that inspected cleanly.
func TestProviderUpgradeRouteCheckTrustsOnlyTheRecordedWithdrawal(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := installedUpgrade(t, h)
	img := f.r.img
	f.cut = 1
	require.PanicsWithValue(t, "interrupted after write", func() { _ = f.upgrade("next", img, nil, f.upgradeDB) })
	f.cut = 0
	ctx := t.Context()
	u, err := f.prepare("next", img, nil, f.upgradeDB)
	require.NoError(t, err)
	require.NoError(t, u.inspect(ctx))
	before := len(f.writes)
	w := u.r.fence.lifecycle.state.Operation.Withdrawal
	require.NotNil(t, w)
	require.NoError(t, u.routes(ctx), "the recorded withdrawal matches the live routes")

	op := w.Operation
	w.Operation = "another-operation"
	require.ErrorIs(t, u.routes(ctx), errReceipt)
	w.Operation = op

	for i := range u.r.routes {
		uid := w.UID[i]
		for _, drifted := range []string{"", "replacement"} {
			w.UID[i] = types.UID(drifted)
			require.ErrorContains(t, u.routes(ctx), "foreign or unacknowledged "+u.r.routes[i].kind+"/"+u.r.routes[i].name)
		}
		w.UID[i] = uid
	}
	require.NoError(t, u.routes(ctx))
	require.Len(t, f.writes, before, "the route check wrote")
}

// The receipt is read strictly, a completed upgrade carries no withdrawal,
// and an open request is never taken over by another one.
func TestProviderUpgradeReceiptShape(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := installedUpgrade(t, h)
	require.NoError(t, f.upgrade("next", f.r.img, nil, f.upgradeDB))
	gvr := v1.SchemeGroupVersion.WithResource("configmaps")
	obj, err := f.k.Tracker().Get(gvr, "fleet", lifecycleName)
	require.NoError(t, err)
	cm := obj.(*v1.ConfigMap)
	var raw map[string]any
	require.NoError(t, json.Unmarshal([]byte(cm.Data[lifecycleKey]), &raw))
	l := providerLifecycle{}
	require.NoError(t, l.decode(cm.DeepCopy()), "the completed receipt")
	s := l.state
	require.Equal(t, completedPhase, s.Operation.Phase)
	require.Equal(t, "upgrade", s.Operation.Kind)

	t.Run("strict", func(t *testing.T) {
		extra := maps.Clone(raw)
		extra["Unrecorded"] = true
		b, err := json.Marshal(extra)
		require.NoError(t, err)
		bad := cm.DeepCopy()
		bad.Data[lifecycleKey] = string(b)
		require.ErrorIs(t, (&providerLifecycle{}).decode(bad), errReceipt)
	})
	t.Run("withdrawal residue", func(t *testing.T) {
		require.True(t, s.validUpgrade())
		residue := s
		residue.Operation.Withdrawal = &providerWithdrawal{Operation: "x", Issuer: "i", Console: "c"}
		require.False(t, residue.validUpgrade())
	})
	t.Run("open request", func(t *testing.T) {
		open := s
		open.Operation.Phase = "withdrawing"
		want := providerOperation{Kind: "upgrade", Request: "another", Target: s.Operation.Target}
		require.EqualError(t, open.acceptUpgrade(want, s.Version), open.conflict().Error())
		// The same request is the one that may finish it.
		want.Request = open.Operation.Request
		require.NoError(t, open.acceptUpgrade(want, open.Operation.Upgrade.To))
	})
}

// Each forward-pair rule holds even when the pair table names the pair: a
// downgrade, a skipped minor, and an entry whose source image is another
// release are all refused.
func TestProviderUpgradePairRules(t *testing.T) {
	pair := func(from string) providerPair {
		return providerPair{images: providerImages{operator: fleetImage{Tag: from}}}
	}
	target := func(to string) providerImages { return providerImages{operator: fleetImage{Tag: to}} }
	pairs := providerPairs{
		{"v2.1.0", "v2.0.0"}:      pair("v2.1.0"),
		{"v2.0.0", "v2.2.0"}:      pair("v2.0.0"),
		{"v2.0.0", "v2.0.1"}:      pair("v2.0.2"),
		{"v2.0.0", "v2.1.0"}:      pair("v2.0.0"),
		{"v2.1.0", "v2.1.1"}:      pair("v2.1.0"),
		{"v2.3.1", "v3.0.0"}:      pair("v2.3.1"),
		{"v2.3.1", "v3.1.0"}:      pair("v2.3.1"),
		{"v3.0.0", "v2.3.1"}:      pair("v3.0.0"),
		{"v1.19.0", "v2.0.0"}:     pair("v1.19.0"),
		{"v3.0.0", "v4.0.0"}:      pair("v3.0.0"),
		{"v2.3.1", "v3.0.0-rc.1"}: pair("v2.3.1"),
	}
	for _, c := range []struct{ from, to string }{{"v2.1.0", "v2.0.0"}, {"v2.0.0", "v2.2.0"}, {"v2.0.0", "v2.0.1"},
		// The table opens a major step for its own source alone.
		{"v2.2.0", "v3.0.0"}, {"v2.3.1", "v3.0.1"},
		{"v2.3.1", "v3.1.0"}, {"v3.0.0", "v2.3.1"}, {"v1.19.0", "v2.0.0"}, {"v3.0.0", "v4.0.0"}, {"v2.3.1", "v3.0.0-rc.1"}} {
		_, err := pairs.source(c.from, target(c.to))
		require.ErrorIs(t, err, errUpgradePair, "%s to %s", c.from, c.to)
	}
	for _, c := range []struct{ from, to string }{{"v2.0.0", "v2.1.0"}, {"v2.1.0", "v2.1.1"}, {"v2.3.1", "v3.0.0"}, {"v3.0.0", "v3.0.0"}} {
		got, err := pairs.source(c.from, target(c.to))
		require.NoError(t, err, "%s to %s", c.from, c.to)
		require.Equal(t, c.from, got.images.operator.Tag)
	}
}

// A target must qualify its own exact pair, even for a patch.
func TestQualifiedProviderPairs(t *testing.T) {
	target := func(tag string) providerImages { return providerImages{operator: fleetImage{Tag: tag}} }
	for _, c := range []struct{ from, to string }{{"v2.1.0", "v2.2.0"}, {"v2.2.0", "v2.3.1"}, {"v2.1.0", "v2.3.0"}} {
		_, err := qualifiedProviderPairs.source(c.from, target(c.to))
		require.ErrorIs(t, err, errUpgradePair, "%s to %s", c.from, c.to)
	}
	require.Len(t, qualifiedProviderPairs, 1)
	// The step into v3.0 stays closed until its source is released and pinned.
	for key := range qualifiedProviderPairs {
		require.NotContains(t, key[1], "v3.")
	}
	pair, err := qualifiedProviderPairs.source("v2.2.0", target("v2.3.0"))
	require.NoError(t, err)
	require.Equal(t, providerSchemasFromV22, pair.schemas)
	// Published v2.2.0 indexes and the linux/amd64 and linux/arm64 images
	// a node may report. Another repository's digest also looks valid.
	img := pair.images
	files, err := renderProviderInstallPhase(testFleetChart(t, img.operator.Tag), providerInstallTestPlan(), img, providerPublishPhase)
	require.NoError(t, err)
	for _, manifest := range files {
		require.NotContains(t, manifest, "name: reader")
		require.NotContains(t, manifest, "fleet-readers")
	}
	require.Equal(t, "ghcr.io/devicechain-io", img.operator.Registry)
	require.Equal(t, "sha256:2c97fa0b323ad8797e20efaa7ca8920226f9f966218a1cb3014a8ee5398f46e9", img.operator.Digest)
	require.Len(t, pair.running, 4)
	for _, c := range []struct {
		repo, pin, index, amd64, arm64 string
	}{
		{"fleet-provider", img.provider,
			"sha256:b7a40a927a866a09a84e5e9c34abbb748c1bd88069a821d0155703d36f8f0edc",
			"sha256:19fcccd0fcd92ee64eb0f27c3369f2053b743b2e6c12bb1cb2478ede7a91227f",
			"sha256:31a403ceb08545a16d9c2dda255a4c3a3ceb39464b3838cb87448a3459a4b697",
		},
		{"user-management", img.identity,
			"sha256:6bee345ccd7933101500578f649f093b732b02f68c472ce521cf731b4ee41cae",
			"sha256:a788f30afe9b8e3440705a54ec5ab0835ce46b84797badb2291b9e561ca76380",
			"sha256:ab3f86fbfc55a8092d7485a022ed68ffdb794f57885ee9a18d08e66eec3baafa",
		},
		{"dc-nats-server", img.broker,
			"sha256:132a7e4c98185c9d35d3f6209294a98657354cf51ac9b7582fa803c6f25c03fe",
			"sha256:35e7d07b84ec4da03d1f4091dd41005b660cf5de55ae109dd66a877a17774b79",
			"sha256:3d3b762ab4d20d3e1f3cf3149c676a484e376e66066e23e929383c0bccfd08a6",
		},
		{"frontend", img.ui,
			"sha256:50e5a8553cd44a3b7c97f10975428ea640322952c5f35076e9dab47771817759",
			"sha256:000820d8387928b5c22fa9417ded13b982d0b7e5f08eec1cdb27787fe6c990e7",
			"sha256:43295f985a54c2d4351b3fb1ab461d26bacf59d539d36981d01ddccbbb50343a",
		},
	} {
		require.Equal(t, c.index, c.pin, c.repo)
		require.Equal(t, []string{c.amd64, c.arm64}, pair.running[c.repo], c.repo)
	}
}

// Helm's driver rebuilds the release Secret without server metadata. The
// update must carry the expected UID and resourceVersion as preconditions,
// or a replaced or concurrently updated revision would be overwritten.
func TestProviderRevisionUpdatePreservesPreconditions(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := installedUpgrade(t, h)
	ctx, r := t.Context(), f.r
	api := f.k.CoreV1().Secrets("fleet")
	name := helmReleaseSecretName(FleetManagerReleaseName, r.last.Version)
	expected, err := api.Get(ctx, name, metav1.GetOptions{})
	require.NoError(t, err)
	require.NotEmpty(t, expected.UID)
	require.NotEmpty(t, expected.ResourceVersion)
	var sent *v1.Secret
	prependFakeReactor(&f.k.Fake, "update", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		sent = a.(kt.UpdateAction).GetObject().(*v1.Secret).DeepCopy()
		return true, sent, nil
	})
	fresh := expected.DeepCopy()
	fresh.UID, fresh.ResourceVersion = "", ""
	s := &revisionSecrets{SecretInterface: api, work: ctx, claim: r.fence.claim, expected: expected}
	_, err = s.Update(ctx, fresh, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.NotNil(t, sent)
	require.Equal(t, expected.UID, sent.UID)
	require.Equal(t, expected.ResourceVersion, sent.ResourceVersion)

	// Without an expected revision there is nothing to update.
	sent = nil
	s.expected = nil
	_, err = s.Update(ctx, fresh, metav1.UpdateOptions{})
	require.ErrorIs(t, err, errRevision)
	require.Nil(t, sent)
}
