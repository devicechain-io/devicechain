// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

// seedControlClaimRows writes n device-scoped claim rows for tenant directly, each lapsing at
// lease. The scheduled pass discovers tenants from the rows alone, so they need no device.
func seedControlClaimRows(t *testing.T, api *Api, tenant string, n int, lease time.Time) {
	t.Helper()
	rows := make([]ControlClaim, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, ControlClaim{
			Token:      fmt.Sprintf("%s-claim-%d", tenant, i),
			HolderKind: ControlHolderPrincipal, HolderRef: control.WriterPrincipalPrefix + "tester",
			Purpose: string(control.PurposeHold), Class: string(control.ClassManual),
			ScopeKind: string(ControlScopeDevice), ScopeRef: fmt.Sprint(1000 + i),
			Points: datatypes.JSON(`[{"kind":"ALL"}]`), Reason: "seeded",
			AcquiredAt: lease.Add(-time.Hour), LeaseUntil: lease, MaxUntil: lease.Add(24 * time.Hour),
			AcquiredGeneration: int64(i + 1), CreatedBy: "tester",
		})
	}
	require.NoError(t, api.RDB.DB(attributeTestTenant(tenant)).CreateInBatches(rows, 200).Error)
}

// unmarkedControlClaims counts a tenant's claims nobody has released or marked.
func unmarkedControlClaims(t *testing.T, api *Api, tenant string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, api.RDB.DB(attributeTestTenant(tenant)).Model(&ControlClaim{}).
		Where("released_at IS NULL").Count(&n).Error)
	return n
}

// seedHeldGroupTenant gives another tenant of the scoping store one device in the published
// group "arid"@1 and a LIVE hold on that group version, and returns the tenant's context.
func seedHeldGroupTenant(t *testing.T, api *Api, tenant string, lease time.Duration) context.Context {
	t.Helper()
	ctx := attributeTestTenant(tenant)
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "sensor"})
	require.NoError(t, err)
	seedDevice(t, api, ctx, "d-arid")
	setSharedClimate(t, api, ctx, "d-arid", "arid")
	publishAridGroup(t, api, ctx, "arid")
	hold := groupHold("arid", 1)
	hold.ExpiresAt = controlNow().Add(lease)
	_, err = api.PlaceControlHold(ctx, hold)
	require.NoError(t, err)
	return ctx
}

// tearDownAsAnOlderPod removes the materialized membership of a held group version the way a pod
// of the previous release does: it counts no hold, so it deregisters the version outright.
func tearDownAsAnOlderPod(t *testing.T, api *Api, ctx context.Context) {
	t.Helper()
	require.NoError(t, api.DeregisterGroupVersionForScoping(ctx, "arid", 1))
	members, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.Zero(t, members)
	require.False(t, enrolled, "the teardown this test depends on did not happen")
}

// principalHoldTenants is what a sweep finds when only live holds by principals are left:
// nothing, or their tenants on a build that enforces.
func principalHoldTenants(enforced ...string) []string {
	if control.Enforced {
		return enforced
	}
	return []string{}
}

// The scheduled pass marks the lapsed claims of every tenant that has one and leaves a live
// claim alone.
func TestSweepAllExpiredControlClaimsMarksEachTenantsLapses(t *testing.T) {
	api, ctx, advance := controlFixture(t)
	lapsing, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	longer := deviceHold("d-humid")
	longer.ExpiresAt = controlNow().Add(3 * time.Hour)
	live, err := api.PlaceControlHold(ctx, longer)
	require.NoError(t, err)
	seedControlClaimRows(t, api, "globex", 2, controlNow().Add(time.Hour))
	seedControlClaimRows(t, api, "quiet", 1, controlNow().Add(3*time.Hour))

	// Nothing has lapsed yet and nothing holds a group version: a pass has nobody to visit.
	// A build that enforces also visits every tenant with a live hold by a principal, to ask
	// whether that principal may still hold it.
	tenants, err := api.controlClaimSweepTenants(context.Background())
	require.NoError(t, err)
	require.Equal(t, principalHoldTenants("acme", "globex", "quiet"), tenants)
	require.NoError(t, api.SweepAllExpiredControlClaims(context.Background()))
	require.Equal(t, int64(2), controlGeneration(t, api, ctx))

	advance(2 * time.Hour)
	require.NoError(t, api.SweepAllExpiredControlClaims(context.Background()))

	swept, err := api.ControlClaimByToken(ctx, lapsing.Token)
	require.NoError(t, err)
	require.Equal(t, ControlReleaseExpired, swept.ReleaseReason.String)
	kept, err := api.ControlClaimByToken(ctx, live.Token)
	require.NoError(t, err)
	require.False(t, kept.ReleasedAt.Valid, "a live claim was marked")
	require.Equal(t, int64(3), controlGeneration(t, api, ctx))
	require.Zero(t, unmarkedControlClaims(t, api, "globex"), "another tenant's lapsed claims were left")
	require.Equal(t, int64(1), unmarkedControlClaims(t, api, "quiet"))

	// A second pass finds nothing and changes nothing.
	tenants, err = api.controlClaimSweepTenants(context.Background())
	require.NoError(t, err)
	require.Equal(t, principalHoldTenants("acme", "quiet"), tenants,
		"a tenant holding only live device holds is not visited, unless the build enforces")
	require.NoError(t, api.SweepAllExpiredControlClaims(context.Background()))
	require.Equal(t, int64(3), controlGeneration(t, api, ctx))
	require.Equal(t, int64(1), controlGeneration(t, api, attributeTestTenant("globex")))
}

// 🔴 THE HEALING RULE. A tenant with a LIVE group-version hold is swept on EVERY pass, although
// nothing of it has lapsed and although the store's sweep returns zero for it: a pod of the
// previous release can tear the held version's membership down at any time, and the pass is
// what puts it back. Two tenants are torn down at once, so a pass that stopped at the first
// zero, or that discovered tenants by lapsed claims only, leaves at least one of them broken.
func TestSweepAllExpiredControlClaimsHealsEveryLiveGroupHoldEachPass(t *testing.T) {
	api, acme, _ := controlFixture(t)
	hold := groupHold("arid", 1)
	hold.ExpiresAt = controlNow().Add(6 * time.Hour)
	claim, err := api.PlaceControlHold(acme, hold)
	require.NoError(t, err)
	globex := seedHeldGroupTenant(t, api, "globex", 6*time.Hour)
	initech := seedHeldGroupTenant(t, api, "initech", 6*time.Hour)
	all := map[string]context.Context{"acme": acme, "globex": globex, "initech": initech}

	// Nothing has lapsed anywhere, and every one of the three is on the pass's list.
	tenants, err := api.controlClaimSweepTenants(context.Background())
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"acme", "globex", "initech"}, tenants,
		"a live group-version hold alone must put its tenant on every pass")

	for pass := 1; pass <= 3; pass++ {
		for _, ctx := range all {
			tearDownAsAnOlderPod(t, api, ctx)
		}
		generation := controlGeneration(t, api, acme)
		require.NoError(t, api.SweepAllExpiredControlClaims(context.Background()))
		for name, ctx := range all {
			members, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
			require.True(t, enrolled, "pass %d left %s's held group version torn down", pass, name)
			require.Equal(t, int64(1), members, "pass %d did not restore %s's members", pass, name)
			require.Equal(t, int64(1), unmarkedControlClaims(t, api, name), "pass %d marked %s's live hold", pass, name)
		}
		require.Equal(t, generation+1, controlGeneration(t, api, acme), "healing restores coverage, so the generation moves once per pass")
	}
	stored, err := api.ControlClaimByToken(acme, claim.Token)
	require.NoError(t, err)
	require.True(t, stored.LiveAt(controlNow()))

	// Once a hold is released its tenant leaves the list, and the pass does not resurrect it.
	_, err = api.ReleaseControlHold(acme, claim.Token)
	require.NoError(t, err)
	tenants, err = api.controlClaimSweepTenants(context.Background())
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"globex", "initech"}, tenants)
	require.NoError(t, api.SweepAllExpiredControlClaims(context.Background()))
	_, enrolled := groupMaterialized(t, api, acme, "arid", 1)
	require.False(t, enrolled, "a released hold's version was re-asserted")
}

// Every tenant with work is visited in ONE pass, however many there are, and the list is rotated
// to start after the last tenant the previous pass reached, so a pass cut short resumes there.
func TestSweepAllExpiredControlClaimsVisitsEveryTenantAndRotates(t *testing.T) {
	api, _, advance := controlFixture(t)
	const tenants = 13
	names := make([]string, 0, tenants)
	for i := 0; i < tenants; i++ {
		names = append(names, fmt.Sprintf("tenant-%02d", i))
		seedControlClaimRows(t, api, names[i], 1, controlNow().Add(time.Hour))
	}
	advance(2 * time.Hour)

	found, err := api.controlClaimSweepTenants(context.Background())
	require.NoError(t, err)
	require.Equal(t, names, found, "every tenant with work, in tenant order")
	api.controlClaimSweepCursor.after = "tenant-04"
	found, err = api.controlClaimSweepTenants(context.Background())
	require.NoError(t, err)
	require.Equal(t, append(append([]string{}, names[5:]...), names[:5]...), found, "the list starts after the cursor and wraps")
	api.controlClaimSweepCursor.after = "tenant-04x" // a tenant that is no longer on the list
	found, err = api.controlClaimSweepTenants(context.Background())
	require.NoError(t, err)
	require.Equal(t, "tenant-05", found[0])
	require.Len(t, found, tenants)

	require.NoError(t, api.SweepAllExpiredControlClaims(context.Background()))
	for _, name := range names {
		require.Zero(t, unmarkedControlClaims(t, api, name), "%s was not reached in one pass", name)
	}
	require.Equal(t, "tenant-04", api.controlClaimSweepCursor.after, "the cursor is the last tenant visited")
}

// A tenant with a long backlog gets a bounded number of batches in one pass and the rest in the
// next; a pass whose context is already cancelled reports it rather than a clean pass.
func TestSweepAllExpiredControlClaimsBoundsOneTenantsBacklog(t *testing.T) {
	api, _, advance := controlFixture(t)
	backlog := controlClaimSweepBatch*controlClaimSweepBatchesPerTenant + 1
	seedControlClaimRows(t, api, "backlog", backlog, controlNow().Add(time.Hour))
	advance(2 * time.Hour)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	require.Error(t, api.SweepAllExpiredControlClaims(cancelled))
	require.Equal(t, int64(backlog), unmarkedControlClaims(t, api, "backlog"))

	require.NoError(t, api.SweepAllExpiredControlClaims(context.Background()))
	require.Equal(t, int64(1), unmarkedControlClaims(t, api, "backlog"))
	require.NoError(t, api.SweepAllExpiredControlClaims(context.Background()))
	require.Zero(t, unmarkedControlClaims(t, api, "backlog"))
}

// Discovery is instance-wide whatever tenant the caller's context names, and names only tenants
// with work: a lapsed claim, or an unreleased group-version claim.
func TestControlClaimSweepTenantsNamesOnlyTenantsWithWork(t *testing.T) {
	api, _, advance := controlFixture(t)
	seedControlClaimRows(t, api, "globex", 1, controlNow().Add(time.Hour))
	seedControlClaimRows(t, api, "initech", 1, controlNow().Add(3*time.Hour))
	seedHeldGroupTenant(t, api, "umbrella", 3*time.Hour)
	advance(2 * time.Hour)
	tenants, err := api.controlClaimSweepTenants(core.WithTenant(context.Background(), "initech"))
	require.NoError(t, err)
	want := []string{"globex", "umbrella"}
	if control.Enforced {
		want = []string{"globex", "initech", "umbrella"} // initech: a live hold by a principal
	}
	require.Equal(t, want, tenants)
}

// 🔴 THE CARRY-OVER THE SCHEDULE EXISTS FOR. A held group version torn down by a pod of the
// previous release comes back with NOBODY calling the sweep: a periodic task on a short interval
// runs the scheduled pass, and the pass restores it, more than once. The test only holds the
// pass off while it tears the membership down (SQLite's shared cache does not take two writers),
// and counts passes so a restoration is proved to come from a pass that ran after the teardown.
// The repairs are counted on the sweep's own series.
func TestScheduledControlClaimSweepRestoresTornDownHeldMembership(t *testing.T) {
	api, acme, _ := controlFixture(t)
	hold := groupHold("arid", 1)
	hold.ExpiresAt = controlNow().Add(6 * time.Hour)
	_, err := api.PlaceControlHold(acme, hold)
	require.NoError(t, err)
	restoredBefore := testutil.ToFloat64(controlClaimsSwept.WithLabelValues(controlClaimSweptRestored))

	var gate sync.Mutex
	var passes int
	ms := &core.Microservice{FunctionalArea: "device-management"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	task := core.NewPeriodicTask(ms.FunctionalArea, "control-claim-sweep", 20*time.Millisecond,
		func(ctx context.Context) error {
			gate.Lock()
			defer gate.Unlock()
			passes++
			return api.SweepAllExpiredControlClaims(ctx)
		}, core.NewNoOpLifecycleCallbacks(), ms.NewPeriodicTaskMetrics("control_claim_sweep"))
	require.NoError(t, task.Initialize(context.Background()))
	gate.Lock()
	require.NoError(t, task.Start(context.Background()))
	t.Cleanup(func() { _ = task.Stop(context.Background()) })

	for round := 1; round <= 2; round++ {
		tearDownAsAnOlderPod(t, api, acme)
		tornAt := passes
		gate.Unlock()
		require.Eventually(t, func() bool {
			gate.Lock()
			defer gate.Unlock()
			if passes <= tornAt {
				return false
			}
			members, enrolled := groupMaterialized(t, api, acme, "arid", 1)
			return enrolled && members == 1
		}, 5*time.Second, 10*time.Millisecond, "round %d: the scheduled sweep never restored the held version", round)
		gate.Lock()
	}
	gate.Unlock()
	require.GreaterOrEqual(t, testutil.ToFloat64(controlClaimsSwept.WithLabelValues(controlClaimSweptRestored))-restoredBefore, 2.0,
		"each restoration is counted as a repair")
}

// Both result series exist before any pass, and marking lapsed claims is counted as expired.
func TestControlClaimsSweptCountsMarkedClaims(t *testing.T) {
	for _, result := range []string{"expired", "membership_restored"} {
		require.NotPanics(t, func() { _ = testutil.ToFloat64(controlClaimsSwept.WithLabelValues(result)) })
	}
	require.Equal(t, 2, testutil.CollectAndCount(controlClaimsSwept), "the result series are pre-registered")
	api, ctx, advance := controlFixture(t)
	_, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	before := testutil.ToFloat64(controlClaimsSwept.WithLabelValues(controlClaimSweptExpired))
	advance(2 * time.Hour)
	require.NoError(t, api.SweepAllExpiredControlClaims(context.Background()))
	require.Equal(t, before+1, testutil.ToFloat64(controlClaimsSwept.WithLabelValues(controlClaimSweptExpired)))
}
