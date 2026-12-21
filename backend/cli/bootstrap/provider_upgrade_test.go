// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	apps "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	kt "k8s.io/client-go/testing"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
	r, ctx := f.r, f.t.Context()
	fresh, err := newProviderRollout(r.o, r.p, r.c, target)
	if err != nil {
		return err
	}
	fresh.timeout, fresh.probe, fresh.external, fresh.verify = r.timeout, r.probe, r.external, r.verify
	fresh.fence.claim = r.fence.claim
	*r = *fresh
	f.checked = map[string]bool{}
	f.final, f.https = false, false
	u := providerUpgrade{r: r, request: id, pairs: pairs, database: db}
	if err := u.inspect(ctx); err != nil {
		return err
	}
	if u.completed() {
		return nil
	}
	return u.held(ctx)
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

func TestProviderUpgradeStops(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for _, failure := range []string{"identity", "fleet", "verification", "one", "stale", "mixed", "https", "foreign", "downgrade", "unknown", "skip", "unqualified"} {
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

func TestProviderUpgradeQualifiedForward(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := installedUpgrade(t, h)
	src := f.r.img
	target := src
	target.operator.Tag = "v2.1.0"
	pairs := providerPairs{{"v2.0.0", "v2.1.0"}: {images: src}}
	require.NoError(t, f.upgrade("minor", target, pairs, f.upgradeDB))
	require.True(t, f.https)
	require.Equal(t, target.operator.Tag, f.r.fence.lifecycle.state.Version)
	require.Contains(t, f.r.last.Manifest, src.operator.ref())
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
	require.Nil(t, plain.stamped("user-management", pinned), "a digest outside the stamped manifest")
	source := &providerRollout{qualifiedSource: true, sourceRunning: map[string][]string{"user-management": {child}}}
	allowed := source.stamped("user-management", pinned)
	require.True(t, allowed[pinned])
	require.True(t, allowed[child])
	require.False(t, allowed[other])
	require.Equal(t, map[string]bool{pinned: true}, source.stamped("fleet-provider", pinned))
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
			f.k.PrependReactor("get", "deployments", func(a kt.Action) (bool, runtime.Object, error) {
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
	f.afterProbe = func() {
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
