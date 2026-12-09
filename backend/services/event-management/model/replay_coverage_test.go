// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/readingquota"
	rc "github.com/devicechain-io/dc-microservice/replaycoverage"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var coverageCeiling = ReplayQuotaCeiling{Version: 1, RatePerSecond: 10, Burst: 100}

func newCoverageTestApi(t *testing.T) *Api {
	t.Helper()
	api, _ := newQuotaTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&ReplayQuotaRegistration{}, &ReplayCoverageInventory{},
		&ReplayCoverageOwner{}, &ReplayCoverageReplica{}, &ReplayCoverageReplicaRoute{}, &ReplayCoverageRoute{}, &ReplayCoverageProof{}))
	return api
}

// coverageTenant opens live accounting for the tenant and registers one quota source.
func coverageTenant(t *testing.T, api *Api, tenant string) (context.Context, string) {
	t.Helper()
	ctx := core.WithTenant(context.Background(), tenant)
	require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
		_, err := DebitLiveQuota(ctx, tx, coverageCeiling, 0)
		return err
	}))
	source := readingquota.Source{Tenant: tenant, Holder: "publisher", Scope: "mqtt", Incarnation: tenant + "-incarnation"}
	require.NoError(t, api.RegisterReplayQuotaSource(ctx, source))
	return ctx, source.ReservationHolder()
}

func coverageVerdict(t *testing.T, api *Api, ctx context.Context, required ...rc.Owner) ReplayCoverage {
	t.Helper()
	if len(required) == 0 {
		required = []rc.Owner{rc.OwnerEventSources}
	}
	verdict, err := api.ReplayCoverage(ctx, broker, required)
	require.NoError(t, err)
	require.Equal(t, verdict.Current, len(verdict.Blockers) == 0, "Current must be exactly 'no blockers': %+v", verdict)
	return verdict
}

func attestation(revision int64, holder, key, stream string) ReplayCoverageAttestation {
	return ReplayCoverageAttestation{Owner: rc.OwnerEventSources, RouteKey: key, Revision: revision,
		Stream: stream, StreamGeneration: 7, AccountingGeneration: 1, SourceHolder: holder, FirstSequence: 1}
}

func blockerReasons(v ReplayCoverage) []string {
	out := make([]string, 0, len(v.Blockers))
	for _, b := range v.Blockers {
		out = append(out, fmt.Sprintf("%s/%s:%s", b.Owner, b.RouteKey, b.Reason))
	}
	return out
}

var (
	mqttRoute = rc.Route{Owner: rc.OwnerEventSources, Key: "mqtt", Class: rc.ClassDeviceMQTT}
	replicaA  = rc.Replica{Name: "event-sources-a", Incarnation: 100}
	// broker holds every stream at generation 7, far past any first sequence a test names.
	broker    = newFakeBroker()
	httpRoute = rc.Route{Owner: rc.OwnerEventSources, Key: "http", Class: rc.ClassBoundHTTP}
)

func TestReplayCoverageIdleUnprovenRouteBlocksOnlyItsTenant(t *testing.T) {
	api := newCoverageTestApi(t)
	for _, tenant := range []string{"acme", "beta"} {
		ctx, holder := coverageTenant(t, api, tenant)
		revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute, httpRoute})
		require.NoError(t, err)
		require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")))
		if tenant == "beta" {
			require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "http", "events-1")))
		}
	}
	// acme's HTTP route has carried nothing and has no proof: coverage is never inferred
	// from traffic, so an idle route blocks exactly like a busy one.
	acme := coverageVerdict(t, api, core.WithTenant(context.Background(), "acme"))
	require.False(t, acme.Current)
	require.Equal(t, []string{"event-sources/http:" + ReplayCoverageUnproven}, blockerReasons(acme))
	// The negative control: the tenant with every route proven is current, so the refusal
	// above is about acme's route, not a ledger that refuses everyone.
	beta := coverageVerdict(t, api, core.WithTenant(context.Background(), "beta"))
	require.True(t, beta.Current, "%v", blockerReasons(beta))
	require.EqualValues(t, 1, beta.Revision)
	require.EqualValues(t, 1, beta.AccountingGeneration)
}

func TestReplayCoverageEveryBlockedClassBlocksAndRefusesProof(t *testing.T) {
	require.Len(t, rc.BlockedClasses(), 6)
	for _, class := range rc.BlockedClasses() {
		t.Run(string(class), func(t *testing.T) {
			api := newCoverageTestApi(t)
			ctx, holder := coverageTenant(t, api, "acme")
			blocked := rc.Route{Owner: rc.OwnerEventSources, Key: "blocked", Class: class}
			revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute, blocked})
			require.NoError(t, err)
			require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")))
			require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "blocked", "events-1")), ErrReplayCoverageBlocked)
			verdict := coverageVerdict(t, api, ctx)
			require.Equal(t, []string{"event-sources/blocked:" + ReplayCoverageBlockedClass}, blockerReasons(verdict))

			// A retirement cannot take the route away from a replica that still declares it...
			_, err = api.RetireReplayCoverageRoute(ctx, rc.OwnerEventSources, "blocked")
			require.NoError(t, err)
			require.Equal(t, []string{"event-sources/blocked:" + ReplayCoverageBlockedClass}, blockerReasons(coverageVerdict(t, api, ctx)))
			// ...the replica's own census without it is what makes the tenant current.
			_, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute})
			require.NoError(t, err)
			require.Empty(t, blockerReasons(coverageVerdict(t, api, ctx)))
		})
	}
}

func TestReplayCoverageInvalidationBeforeChangeRefusesAnAttestationPreparedEarlier(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx, holder := coverageTenant(t, api, "acme")
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute, httpRoute})
	require.NoError(t, err)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")))
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "http", "events-1")))
	require.True(t, coverageVerdict(t, api, ctx).Current)

	// The owner is about to rebind the MQTT route's credential: it invalidates first.
	next, err := api.InvalidateReplayCoverageRoute(ctx, mqttRoute)
	require.NoError(t, err)
	require.Equal(t, revision+1, next)
	require.Equal(t, []string{"event-sources/mqtt:" + ReplayCoverageUnproven}, blockerReasons(coverageVerdict(t, api, ctx)))
	// A publisher that prepared its proof against the old inventory cannot land it.
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")), ErrReplayCoverageStale)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(next, holder, "mqtt", "events-1")))
	verdict := coverageVerdict(t, api, ctx)
	require.True(t, verdict.Current)
	require.Equal(t, next, verdict.Revision)

	// A class change through invalidation is recorded too: the route becomes a blocker.
	unbound := mqttRoute
	unbound.Class = rc.ClassUnboundHTTP
	_, err = api.InvalidateReplayCoverageRoute(ctx, unbound)
	require.NoError(t, err)
	require.Equal(t, []string{"event-sources/mqtt:" + ReplayCoverageBlockedClass}, blockerReasons(coverageVerdict(t, api, ctx)))
}

func TestReplayCoverageInvalidatingAStreamDropsOnlyItsProofs(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx, holder := coverageTenant(t, api, "acme")
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute, httpRoute})
	require.NoError(t, err)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")))
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "http", "events-2")))
	require.True(t, coverageVerdict(t, api, ctx).Current)

	// Invalidating one stream before it is recreated drops only the proofs on it.
	next, err := api.InvalidateReplayCoverageStream(ctx, rc.OwnerEventSources, "events-1")
	require.NoError(t, err)
	require.Equal(t, []string{"event-sources/mqtt:" + ReplayCoverageUnproven}, blockerReasons(coverageVerdict(t, api, ctx)))
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(next, holder, "mqtt", "events-1")))
	require.True(t, coverageVerdict(t, api, ctx).Current)
}

func TestReplayCoverageFollowsTheAccountingGeneration(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx, holder := coverageTenant(t, api, "acme")
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute})
	require.NoError(t, err)
	wrong := attestation(revision, holder, "mqtt", "events-1")
	wrong.AccountingGeneration = 2
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, wrong), ErrReplayCoverageAccountingStale)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")))
	require.True(t, coverageVerdict(t, api, ctx).Current)

	// A lower ceiling opens a new accounting generation inside the ledger itself; no owner
	// has to report it for the old proof to stop counting.
	require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
		_, err := DebitLiveQuota(ctx, tx, ReplayQuotaCeiling{Version: 2, RatePerSecond: 5, Burst: 50}, 0)
		return err
	}))
	verdict := coverageVerdict(t, api, ctx)
	require.EqualValues(t, 2, verdict.AccountingGeneration)
	require.Equal(t, []string{"event-sources/mqtt:" + ReplayCoverageAccountingStale}, blockerReasons(verdict))
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")), ErrReplayCoverageAccountingStale)
	renewed := attestation(revision, holder, "mqtt", "events-1")
	renewed.AccountingGeneration = 2
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, renewed))
	require.True(t, coverageVerdict(t, api, ctx).Current)
}

func TestReplayCoverageRequiresLiveAccounting(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	source := readingquota.Source{Tenant: "acme", Holder: "publisher", Scope: "mqtt", Incarnation: "i"}
	require.NoError(t, api.RegisterReplayQuotaSource(ctx, source))
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute})
	require.NoError(t, err)
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, source.ReservationHolder(), "mqtt", "events-1")),
		ErrReplayCoverageNoAccounting)
	verdict := coverageVerdict(t, api, ctx)
	require.Contains(t, blockerReasons(verdict), "/:"+ReplayCoverageNoAccounting)

	// An epoch change the account has not applied yet is not current accounting either.
	ctx, holder := coverageTenant(t, api, "beta")
	revision, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute})
	require.NoError(t, err)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")))
	epoch := fakeQuotaEpoch(t)
	*epoch = replayQuotaInitialTimeline + "promoted"
	require.Contains(t, blockerReasons(coverageVerdict(t, api, ctx)), "/:"+ReplayCoverageNoAccounting)
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")), ErrReplayCoverageNoAccounting)
	*epoch = replayQuotaTestEpoch

	// An account whose ceiling was discarded (an epoch change resets it until the tier
	// authority answers again) is not current accounting either.
	ctx, holder = coverageTenant(t, api, "gamma")
	revision, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute})
	require.NoError(t, err)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")))
	require.True(t, coverageVerdict(t, api, ctx).Current)
	require.NoError(t, api.RDB.DB(ctx).Model(&ReplayQuotaAccount{}).Where("tenant_id = ?", "gamma").
		Update("ceiling_version", 0).Error)
	require.Contains(t, blockerReasons(coverageVerdict(t, api, ctx)), "/:"+ReplayCoverageNoAccounting)
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")), ErrReplayCoverageNoAccounting)
}

func TestReplayCoverageProofExpiresAfterItsLifetime(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx, holder := coverageTenant(t, api, "acme")
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	previous := replayQuotaClock
	replayQuotaClock = func(*gorm.DB) (time.Time, error) { return now, nil }
	t.Cleanup(func() { replayQuotaClock = previous })

	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute})
	require.NoError(t, err)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")))
	// The replica renews its lease as an owner does; a renewal leaves the revision alone.
	attested := now
	for now.Add(rc.RenewEvery).Before(attested.Add(ReplayCoverageProofLifetime)) {
		now = now.Add(rc.RenewEvery)
		renewed, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute})
		require.NoError(t, err)
		require.Equal(t, revision, renewed)
	}
	now = attested.Add(ReplayCoverageProofLifetime - time.Nanosecond)
	require.True(t, coverageVerdict(t, api, ctx).Current)
	now = now.Add(time.Nanosecond)
	require.Equal(t, []string{"event-sources/mqtt:" + ReplayCoverageExpired}, blockerReasons(coverageVerdict(t, api, ctx)))
	// Re-attesting heals a missed invalidation's window without any owner noticing it.
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")))
	require.True(t, coverageVerdict(t, api, ctx).Current)
}

func TestReplayCoverageCensusReplacesTheOwnersRoutes(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx, holder := coverageTenant(t, api, "acme")
	mounted := rc.Route{Owner: rc.OwnerEventSources, Key: "capture", Class: rc.ClassAssertedCapture, Bypassable: true}
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute, httpRoute, mounted})
	require.NoError(t, err)
	for _, key := range []string{"mqtt", "http", "capture"} {
		require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, key, "events-1")))
	}
	require.True(t, coverageVerdict(t, api, ctx).Current)

	// The owner's only replica restarts (a rollout may have replaced its mounted configuration)
	// and takes a census in which the HTTP route is gone and the MQTT route is unchanged.
	restarted := replicaA
	restarted.Incarnation++
	revision, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, restarted, []rc.Route{mqttRoute, mounted})
	require.NoError(t, err)
	verdict := coverageVerdict(t, api, ctx)
	// The bypassable route must be proven again after every census; the unchanged
	// non-bypassable route keeps its proof; the dropped route is gone, proof and all.
	require.Equal(t, []string{"event-sources/capture:" + ReplayCoverageUnproven}, blockerReasons(verdict))
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "http", "events-1")), ErrReplayCoverageUnknownRoute)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "capture", "events-1")))
	require.True(t, coverageVerdict(t, api, ctx).Current)

	// A census that changes a route's class drops its proof.
	changed := mqttRoute
	changed.Class = rc.ClassBoundHTTP
	restarted.Incarnation++
	_, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, restarted, []rc.Route{changed, mounted})
	require.NoError(t, err)
	require.Equal(t, []string{"event-sources/capture:" + ReplayCoverageUnproven, "event-sources/mqtt:" + ReplayCoverageUnproven},
		blockerReasons(coverageVerdict(t, api, ctx)))
	// So does a census that makes a route bypassable, whatever it was before.
	revision, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, restarted, []rc.Route{changed, mounted})
	require.NoError(t, err)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")))
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "capture", "events-1")))
	require.True(t, coverageVerdict(t, api, ctx).Current)
	changed.Bypassable = true
	restarted.Incarnation++
	_, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, restarted, []rc.Route{changed, mounted})
	require.NoError(t, err)
	require.Equal(t, []string{"event-sources/capture:" + ReplayCoverageUnproven, "event-sources/mqtt:" + ReplayCoverageUnproven},
		blockerReasons(coverageVerdict(t, api, ctx)))
}

func TestReplayCoverageBypassableRouteNeedsItsOwnersCensus(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx, holder := coverageTenant(t, api, "acme")
	mounted := rc.Route{Owner: rc.OwnerEventSources, Key: "capture", Class: rc.ClassAssertedCapture, Bypassable: true}
	revision, err := api.InvalidateReplayCoverageRoute(ctx, mounted)
	require.NoError(t, err)
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "capture", "events-1")), ErrReplayCoverageNoCensus)
	revision, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mounted})
	require.NoError(t, err)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "capture", "events-1")))
	require.True(t, coverageVerdict(t, api, ctx).Current)
}

func TestReplayCoverageRequiresEveryNamedOwnersCensus(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx, holder := coverageTenant(t, api, "acme")
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute})
	require.NoError(t, err)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")))
	verdict := coverageVerdict(t, api, ctx, rc.OwnerEventSources, rc.OwnerDeviceManagement)
	require.Equal(t, []string{"device-management/:" + ReplayCoverageNoCensus}, blockerReasons(verdict))
	// An owner whose census lists no route is a statement, not a gap.
	_, err = api.CensusReplayCoverage(ctx, rc.OwnerDeviceManagement, replicaA, nil)
	require.NoError(t, err)
	require.True(t, coverageVerdict(t, api, ctx, rc.OwnerEventSources, rc.OwnerDeviceManagement).Current)

	// A route declared by an owner the caller did not name still counts.
	dmRoute := rc.Route{Owner: rc.OwnerDeviceManagement, Key: "binding", Class: rc.ClassDeviceAuth}
	_, err = api.InvalidateReplayCoverageRoute(ctx, dmRoute)
	require.NoError(t, err)
	require.Equal(t, []string{"device-management/binding:" + ReplayCoverageUnproven}, blockerReasons(coverageVerdict(t, api, ctx)))

	_, err = api.ReplayCoverage(ctx, broker, nil)
	require.ErrorIs(t, err, ErrReplayCoverageInvalid)
	_, err = api.ReplayCoverage(ctx, broker, []rc.Owner{"nobody"})
	require.ErrorIs(t, err, ErrReplayCoverageInvalid)
	_, err = api.ReplayCoverage(ctx, broker, []rc.Owner{rc.OwnerEventSources, rc.OwnerEventSources})
	require.ErrorIs(t, err, ErrReplayCoverageInvalid)
}

func TestReplayCoverageWithNoInventoryIsNotCurrent(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx, _ := coverageTenant(t, api, "acme")
	verdict := coverageVerdict(t, api, ctx)
	require.False(t, verdict.Current)
	require.Contains(t, blockerReasons(verdict), "/:"+ReplayCoverageNoInventory)
}

func TestReplayCoverageSourceBinding(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx, holder := coverageTenant(t, api, "acme")
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute})
	require.NoError(t, err)
	// Another tenant's registered holder is not a source for this one.
	_, otherHolder := coverageTenant(t, api, "beta")
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, otherHolder, "mqtt", "events-1")), ErrReplayCoverageSource)
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, "unregistered", "mqtt", "events-1")), ErrReplayCoverageSource)
	require.NoError(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")))
	require.True(t, coverageVerdict(t, api, ctx).Current)

	// Fencing the holder (its publisher incarnation is gone) voids its proofs.
	require.NoError(t, api.FenceReplayQuotaHolder(ctx, holder))
	require.Equal(t, []string{"event-sources/mqtt:" + ReplayCoverageSourceFenced}, blockerReasons(coverageVerdict(t, api, ctx)))
	require.ErrorIs(t, api.AttestReplayCoverage(ctx, broker, attestation(revision, holder, "mqtt", "events-1")), ErrReplayCoverageSource)
}

func TestReplayCoverageRefusesMalformedInput(t *testing.T) {
	api := newCoverageTestApi(t)
	ctx, holder := coverageTenant(t, api, "acme")
	revision, err := api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute})
	require.NoError(t, err)

	foreign := rc.Route{Owner: rc.OwnerDeviceManagement, Key: "mqtt", Class: rc.ClassDeviceMQTT}
	_, err = api.InvalidateReplayCoverageRoute(ctx, foreign)
	require.ErrorIs(t, err, rc.ErrInvalidRoute)
	_, err = api.CensusReplayCoverage(ctx, rc.OwnerEventSources, replicaA, []rc.Route{mqttRoute, mqttRoute})
	require.ErrorIs(t, err, ErrReplayCoverageInvalid)
	_, err = api.CensusReplayCoverage(ctx, rc.OwnerSparkplug, replicaA, []rc.Route{mqttRoute})
	require.ErrorIs(t, err, ErrReplayCoverageInvalid)
	_, err = api.InvalidateReplayCoverageStream(ctx, rc.OwnerEventSources, "")
	require.ErrorIs(t, err, rc.ErrInvalidRoute)
	_, err = api.RetireReplayCoverageRoute(ctx, "nobody", "mqtt")
	require.ErrorIs(t, err, rc.ErrInvalidRoute)

	for name, mutate := range map[string]func(*ReplayCoverageAttestation){
		"owner":                 func(a *ReplayCoverageAttestation) { a.Owner = "nobody" },
		"stream":                func(a *ReplayCoverageAttestation) { a.Stream = "" },
		"stream generation":     func(a *ReplayCoverageAttestation) { a.StreamGeneration = 0 },
		"accounting generation": func(a *ReplayCoverageAttestation) { a.AccountingGeneration = 0 },
		"holder":                func(a *ReplayCoverageAttestation) { a.SourceHolder = "" },
		"first sequence":        func(a *ReplayCoverageAttestation) { a.FirstSequence = 0 },
		"sequence overflow":     func(a *ReplayCoverageAttestation) { a.FirstSequence = 1 << 63 },
		"revision":              func(a *ReplayCoverageAttestation) { a.Revision = 0 },
	} {
		a := attestation(revision, holder, "mqtt", "events-1")
		mutate(&a)
		require.Error(t, api.AttestReplayCoverage(ctx, broker, a), name)
	}
	// Nothing malformed reached the inventory.
	verdict := coverageVerdict(t, api, ctx)
	require.Equal(t, revision, verdict.Revision)
	require.Equal(t, []string{"event-sources/mqtt:" + ReplayCoverageUnproven}, blockerReasons(verdict))

	_, err = api.ReplayCoverage(context.Background(), broker, []rc.Owner{rc.OwnerEventSources})
	require.ErrorIs(t, err, core.ErrNoTenant)
}
