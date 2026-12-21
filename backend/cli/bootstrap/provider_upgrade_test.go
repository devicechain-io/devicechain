// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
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
				// The published record names another valid workload digest.
				last, e := r.history(ctx, nil).Last(FleetManagerReleaseName)
				require.NoError(t, e)
				var record publicationRecord
				require.NoError(t, json.Unmarshal([]byte(last.Info.Notes), &record))
				record.Workload = providerHash("another workload")
				last.Info.Notes = record.notes()
				// Another writer: a plain Helm driver, not dcctl's guarded one.
				require.NoError(t, storage.Init(driver.NewSecrets(f.k.CoreV1().Secrets("fleet"))).Update(last))
				f.writes = nil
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
	f.k.PrependReactor("update", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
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
