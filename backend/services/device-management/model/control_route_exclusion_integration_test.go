// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-microservice/test/writeradmission"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type routeTestPublisher struct {
	sent   chan string
	inside chan struct{}
	pause  chan struct{}
}

func (p *routeTestPublisher) PublishDesiredConfiguration(_ context.Context, token string, _ *DeviceConfigurationRevision) DesiredPublishOutcome {
	if p.pause != nil {
		close(p.inside)
		<-p.pause
	}
	p.sent <- token
	return DesiredSentAndFlushed
}

// closeJournalAtCleanup stops a journal with its test. An open one prunes its table every minute, on
// a connection of its own, for the rest of the binary: enough to refuse a later writer floor raise.
func closeJournalAtCleanup(t *testing.T, j *controljournal.Journal) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = j.Close(ctx)
	})
}

func routeExclusionPG(t *testing.T) (*Api, context.Context, string, *gorm.DB, *routeTestPublisher) {
	t.Helper()
	api, ctx, tenant := controlPG(t)
	enableRouteExclusion(t, true)
	api.EnrollmentKeys = testEnrollmentKeys
	api.DeviceSecretKey = testSecretKey
	publisher := &routeTestPublisher{sent: make(chan string, 16)}
	api.DeviceDesiredPublisher = publisher
	return api, ctx, tenant, api.RDB.DB(core.WithSystemContext(ctx)), publisher
}

func enableRouteExclusion(t *testing.T, on bool) {
	t.Helper()
	old := routeExclusionEnabled
	routeExclusionEnabled = on
	t.Cleanup(func() { routeExclusionEnabled = old })
}

func enableAttributeClaims(t *testing.T, on bool) {
	t.Helper()
	old := attributeClaimsEnabled
	attributeClaimsEnabled = on
	t.Cleanup(func() { attributeClaimsEnabled = old })
}

// The fence's bound applies to the wait for the record too, and the transaction gets its
// own setting back whether or not the tenant has a record.
func TestClaimsV20DMRouteFenceBoundPostgres(t *testing.T) {
	api, ctx, tenant, sys, _ := routeExclusionPG(t)
	fence := func() (after string, err error) {
		// Waiting under the caller's bound would end at this deadline, not as a busy route.
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		tx := api.RDB.DB(ctx).Begin()
		defer tx.Rollback()
		require.NoError(t, tx.Exec("SET LOCAL lock_timeout = '1min'").Error)
		if err = fenceDeviceRoute(tx, RouteMQTT5); err == nil {
			require.NoError(t, tx.Raw("SELECT current_setting('lock_timeout')").Row().Scan(&after))
		}
		return after, err
	}
	after, err := fence()
	require.NoError(t, err)
	require.Equal(t, "1min", after, "no record")
	_, err = api.CloseDeviceRoute(ctx, RouteMQTT5, "ops", "retire MQTT 5 downlinks")
	require.NoError(t, err)
	_, err = api.ReopenDeviceRoute(ctx, RouteMQTT5, "ops", "restore")
	require.NoError(t, err)
	after, err = fence()
	require.NoError(t, err)
	require.Equal(t, "1min", after, "an open record")
	row := sys.Begin()
	defer row.Rollback()
	require.NoError(t, deviceRouteForLock(row, tenant, RouteMQTT5, "UPDATE").Take(&DeviceRouteExclusion{}).Error)
	_, err = fence()
	require.ErrorIs(t, err, ErrDeviceRouteBusy, "waited under the caller's bound, not the fence's")
}

// A hold written behind the owner fence stops a SHADOW tenant's MQTT 5 session: while the
// fence is held the check defers, and after the commit it reads the hold.
func TestClaimsV20DMShadowHoldBehindTheFencePostgres(t *testing.T) {
	api, ctx, tenant, sys, _ := routeExclusionPG(t)
	enableAttributeClaims(t, true)
	require.NoError(t, sys.Create(&controljournal.Policy{TenantId: tenant, Requested: control.ModeInherit,
		Effective: control.ModeShadow, SyncedAt: time.Now()}).Error)
	require.NoError(t, api.CheckMQTT5Session(ctx))
	owner := sys.Begin()
	defer owner.Rollback()
	require.NoError(t, owner.Exec("SELECT pg_advisory_xact_lock(hashtextextended('dm:control:' || ?, 0))", tenant).Error)
	require.NoError(t, owner.Exec(`INSERT INTO control_delivery_holds VALUES (?, 1, 1, sha256('b'), NULL)`, tenant).Error)
	require.ErrorIs(t, api.CheckMQTT5Session(ctx), errControlDeferred, "the fence is held")
	require.NoError(t, owner.Commit().Error)
	require.ErrorIs(t, api.CheckMQTT5Session(ctx), errControlDeferred, "the hold is committed")
	require.NoError(t, sys.Exec("UPDATE control_delivery_holds SET returned_epoch = 2 WHERE tenant_id = ?", tenant).Error)
	require.NoError(t, api.CheckMQTT5Session(ctx))
}

// deviceRoutes reads the routes as the readiness snapshot does.
func deviceRoutes(t *testing.T, api *Api, ctx context.Context) map[string]controljournal.RouteEvidence {
	t.Helper()
	tenant, _ := core.TenantFromContext(ctx)
	out := controljournal.ReadinessEvidence{Tenant: tenant}
	require.NoError(t, api.RDB.DB(controlFactContext(ctx)).Transaction(func(tx *gorm.DB) error {
		inc, err := controljournal.EvidenceIncarnation(tx, tenant, time.Now())
		if err != nil {
			return err
		}
		return deviceRouteEvidence(tx, &out, bindingOf(tenant, api.RDB.EvidencePlacementOf(ctx), inc))
	}))
	got := map[string]controljournal.RouteEvidence{}
	for _, r := range out.Routes {
		_, dup := got[r.Route]
		require.False(t, dup, "one entry per route: %s", r.Route)
		got[r.Route] = r
	}
	return got
}

func pullType(api *Api, ctx context.Context, token string) error {
	channel := CommandChannelHTTPPull
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: token, CommandChannel: &channel})
	return err
}

func excludedOnly(route string) controljournal.RouteEvidence {
	return controljournal.RouteEvidence{Route: route, Excluded: true}
}

// A closed route refuses every write that would open it for that tenant only, and readiness
// counts it excluded only once it is CLOSED with a matching digest under the tenant's current
// binding, and nothing in the same read opens it.
func TestClaimsV20DMRouteExclusionPostgres(t *testing.T) {
	api, ctx, tenant, sys, publisher := routeExclusionPG(t)
	for range 2 {
		require.NoError(t, schema.NewControlRouteExclusionSchema().Migrate(sys))
	}
	tx := sys.Begin()
	require.NoError(t, tx.Exec(`ALTER TABLE "device-management".control_route_exclusions DROP CONSTRAINT control_route_exclusion_closed`).Error)
	require.Error(t, schema.CheckControlRouteExclusions(tx), "a changed catalog is not this migration's table")
	require.NoError(t, tx.Rollback().Error)
	// A row missing what its state attests is refused by the table, not only by readiness.
	bad := tenant + "-bad"
	for _, malformed := range []string{
		`INSERT INTO "device-management".control_route_exclusions (tenant_id, route, state, generation, placement_group, placement_epoch, erasure_epoch, closing_at, evidence_digest, actor, reason)
 VALUES (?, 'HTTP_PULL', 'CLOSED', 1, 0, 0, 0, now(), sha256('x'), 'ops', 'bad')`,
		`INSERT INTO "device-management".control_route_exclusions (tenant_id, route, state, generation, placement_group, placement_epoch, erasure_epoch, closing_at, closed_at, actor, reason)
 VALUES (?, 'HTTP_PULL', 'CLOSED', 1, 0, 0, 0, now(), now(), 'ops', 'bad')`,
		`INSERT INTO "device-management".control_route_exclusions (tenant_id, route, state, generation, placement_group, placement_epoch, erasure_epoch, closing_at, actor, reason)
 VALUES (?, 'HTTP_PULL', 'OPEN', 1, 0, 0, 0, now(), 'ops', 'bad')`,
	} {
		require.Error(t, sys.Exec(malformed, bad).Error, malformed)
	}
	require.NoError(t, sys.Exec(`INSERT INTO "device-management".control_route_exclusions (tenant_id, route, state, generation, placement_group, placement_epoch, erasure_epoch, closing_at, closed_at, evidence_digest, actor, reason)
 VALUES (?, 'HTTP_PULL', 'CLOSED', 1, 0, 0, 0, now(), now(), sha256('x'), 'ops', 'well formed')`, bad).Error, "the control: a complete row is accepted")
	require.NoError(t, sys.Exec(`DELETE FROM "device-management".control_route_exclusions WHERE tenant_id = ?`, bad).Error)

	for _, route := range []string{RouteOTA, RouteLwM2M, RouteSparkplug, RouteLoRaWAN, "MARK_COMMAND_SENT"} {
		_, err := api.CloseDeviceRoute(ctx, route, "ops", "retire")
		require.ErrorIs(t, err, ErrDeviceRouteNotClosable, route)
	}
	for _, bad := range []struct{ actor, reason string }{{" ", "retire"}, {"ops", ""}} {
		_, err := api.CloseDeviceRoute(ctx, RouteHTTPPull, bad.actor, bad.reason)
		require.ErrorIs(t, err, errControlDeferred, "%+v", bad)
	}
	_, err := api.CloseDeviceRoute(core.WithSystemContext(ctx), RouteHTTPPull, "ops", "retire")
	require.ErrorIs(t, err, errControlDeferred, "a closure names its tenant")

	// HTTP_PULL: a type already on the channel keeps the closure from settling.
	peer := attributeTestTenant(tenant + "-peer")
	require.NoError(t, pullType(api, ctx, "pull-1"))
	closing, err := api.CloseDeviceRoute(ctx, RouteHTTPPull, "ops", "retire the pull channel")
	require.NoError(t, err)
	require.Equal(t, RouteClosing, closing.State)
	require.EqualValues(t, 1, closing.Generation)
	again, err := api.CloseDeviceRoute(ctx, RouteHTTPPull, "someone", "else")
	require.NoError(t, err)
	require.True(t, closing.ClosingAt.Equal(again.ClosingAt), "a repeated close keeps the first record")
	require.ErrorIs(t, pullType(api, ctx, "pull-2"), ErrDeviceRouteExcluded)
	pull := CommandChannelHTTPPull
	_, err = api.UpdateDeviceType(ctx, "sensor", &DeviceTypeUpdateRequest{CommandChannel: dcgraphql.OptionalString{Set: true, Value: &pull}})
	require.ErrorIs(t, err, ErrDeviceRouteExcluded)
	_, err = api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "plain"})
	require.NoError(t, err, "a type on the default channel does not open the route")
	require.NoError(t, pullType(api, peer, "pull-peer"), "another tenant's route stays open")
	var pulls int64
	require.NoError(t, sys.Model(&DeviceType{}).Where("tenant_id = ? AND command_channel = ?", tenant, pull).Count(&pulls).Error)
	require.EqualValues(t, 1, pulls, "refused writes wrote nothing")

	// CLOSING is no evidence, and a type on the channel keeps the closure open.
	require.False(t, deviceRoutes(t, api, ctx)[RouteHTTPPull].Excluded)
	_, err = api.SettleDeviceRoute(ctx, RouteHTTPPull)
	var draining *RouteDrainingError
	require.ErrorAs(t, err, &draining)
	require.EqualValues(t, 1, draining.Open)
	_, err = api.UpdateDeviceType(ctx, "pull-1", &DeviceTypeUpdateRequest{CommandChannel: dcgraphql.OptionalString{Set: true}})
	require.NoError(t, err, "leaving the channel is not fenced")
	closed, err := api.SettleDeviceRoute(ctx, RouteHTTPPull)
	require.NoError(t, err)
	require.Equal(t, RouteClosed, closed.State)
	require.Len(t, closed.EvidenceDigest, 32)
	require.Equal(t, excludedOnly(RouteHTTPPull), deviceRoutes(t, api, ctx)[RouteHTTPPull])

	// A write that ignored the record (a pod of the previous release) shows in the same read.
	require.NoError(t, sys.Model(&DeviceType{}).Where("tenant_id = ? AND token = ?", tenant, "pull-1").Update("command_channel", pull).Error)
	require.False(t, deviceRoutes(t, api, ctx)[RouteHTTPPull].Excluded, "an opener present is no exclusion")
	require.NoError(t, sys.Model(&DeviceType{}).Where("tenant_id = ? AND token = ?", tenant, "pull-1").Update("command_channel", nil).Error)

	// A record whose digest does not match what it says is not evidence.
	require.NoError(t, sys.Model(&DeviceRouteExclusion{}).Where("tenant_id = ? AND route = ?", tenant, RouteHTTPPull).Update("generation", 7).Error)
	require.False(t, deviceRoutes(t, api, ctx)[RouteHTTPPull].Excluded)
	require.NoError(t, sys.Model(&DeviceRouteExclusion{}).Where("tenant_id = ? AND route = ?", tenant, RouteHTTPPull).Update("generation", 1).Error)
	require.True(t, deviceRoutes(t, api, ctx)[RouteHTTPPull].Excluded)
	// Settle does not report such a record as settled; close restarts it, CLOSING, at a new
	// generation, and it settles again.
	require.NoError(t, sys.Exec(`UPDATE "device-management".control_route_exclusions SET closing_at = closing_at - interval '1 second' WHERE tenant_id = ? AND route = ?`, tenant, RouteHTTPPull).Error)
	_, err = api.SettleDeviceRoute(ctx, RouteHTTPPull)
	require.ErrorIs(t, err, ErrDeviceRouteEvidenceInvalid)
	recovered, err := api.CloseDeviceRoute(ctx, RouteHTTPPull, "ops", "repair")
	require.NoError(t, err)
	require.Equal(t, RouteClosing, recovered.State)
	require.EqualValues(t, 2, recovered.Generation)
	require.ErrorIs(t, pullType(api, ctx, "pull-repair"), ErrDeviceRouteExcluded, "the refusal holds through the repair")
	recovered, err = api.SettleDeviceRoute(ctx, RouteHTTPPull)
	require.NoError(t, err)
	require.Equal(t, RouteClosed, recovered.State)
	require.True(t, deviceRoutes(t, api, ctx)[RouteHTTPPull].Excluded)

	// LWM2M, SPARKPLUG and LORAWAN cannot be closed here, and a record for one is no evidence,
	// however well formed. A device whose published vocabulary is empty takes an lwm2m. command
	// with no definition anywhere, so a count of definitions could never show the route shut.
	verdict, err := api.ValidateCommandEnqueue(ctx, "d-arid", "lwm2m.read", []byte(`{"path":"/3/0/0"}`))
	require.NoError(t, err)
	require.True(t, verdict.Allowed, "the free-form path admits a namespaced command")
	var definitions int64
	require.NoError(t, sys.Model(&CommandDefinition{}).Where("tenant_id = ?", tenant).Count(&definitions).Error)
	require.Zero(t, definitions)
	var pullRecord DeviceRouteExclusion
	require.NoError(t, sys.Where("tenant_id = ? AND route = ?", tenant, RouteHTTPPull).Take(&pullRecord).Error)
	for _, route := range []string{RouteLwM2M, RouteSparkplug, RouteLoRaWAN} {
		planted := pullRecord
		planted.Route = route
		planted.EvidenceDigest, err = planted.closureDigest()
		require.NoError(t, err)
		require.NoError(t, sys.Create(&planted).Error, route)
	}
	got := deviceRoutes(t, api, ctx)
	require.Equal(t, excludedOnly(RouteHTTPPull), got[RouteHTTPPull], "the control: the same record on a closable route is evidence")
	for _, route := range []string{RouteLwM2M, RouteSparkplug, RouteLoRaWAN} {
		require.False(t, got[route].Excluded, route)
	}
	require.NoError(t, sys.Exec(`DELETE FROM "device-management".control_route_exclusions WHERE tenant_id = ? AND route IN ?`,
		tenant, []string{RouteLwM2M, RouteSparkplug, RouteLoRaWAN}).Error)

	// DESIRED_CONFIGURATION: a closed route publishes nothing, and has nothing to count.
	require.NoError(t, api.sendDesiredConfiguration(ctx, "d-arid", desiredRouteRevision(t, api, ctx, "d-arid")))
	require.Equal(t, "d-arid", <-publisher.sent)
	_, err = api.CloseDeviceRoute(ctx, RouteDesiredConfiguration, "ops", "retire desired delivery")
	require.NoError(t, err)
	require.ErrorIs(t, api.sendDesiredConfiguration(ctx, "d-arid", &DeviceConfigurationRevision{Revision: 1}), ErrDeviceRouteExcluded)
	_, err = api.CreateDevice(peer, &DeviceCreateRequest{Token: "d-peer", DeviceTypeToken: "pull-peer"})
	require.NoError(t, err)
	require.NoError(t, api.sendDesiredConfiguration(peer, "d-peer", desiredRouteRevision(t, api, peer, "d-peer")))
	require.Equal(t, "d-peer", <-publisher.sent, "another tenant's delivery is not fenced")
	require.False(t, deviceRoutes(t, api, ctx)[RouteDesiredConfiguration].Excluded)
	_, err = api.SettleDeviceRoute(ctx, RouteDesiredConfiguration)
	require.NoError(t, err)
	got = deviceRoutes(t, api, ctx)
	for _, route := range []string{RouteHTTPPull, RouteDesiredConfiguration} {
		require.Equal(t, excludedOnly(route), got[route], route)
	}
	for _, route := range []string{RouteLwM2M, RouteSparkplug, RouteLoRaWAN, RouteOTA, RouteMQTT5} {
		require.False(t, got[route].Excluded, route)
	}
	require.Empty(t, publisher.sent, "a refused delivery sent nothing")

	// The served readiness passes the same binding.
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageAttributeObservation, nil)
	closeJournalAtCleanup(t, api.ControlJournal)
	served, err := api.ControlReadiness(ctx, tenant)
	require.NoError(t, err)
	excluded := map[string]bool{}
	for _, r := range served.Routes {
		excluded[r.Route] = r.Excluded
	}
	require.True(t, excluded[RouteHTTPPull] && excluded[RouteDesiredConfiguration] && !excluded[RouteLoRaWAN], "%+v", served.Routes)

	// Nothing reopens the route while an activation could rely on it.
	for _, fence := range []string{
		`INSERT INTO "device-management".control_activation_stages (tenant_id, prepared_epoch, prepared_revision) VALUES (@t, 2, 2)`,
		`INSERT INTO "device-management".control_delivery_holds VALUES (@t, 1, 1, sha256('binding'), NULL)`,
		`INSERT INTO "device-management".control_admission_policies (tenant_id, requested, effective, revision, activation_epoch) VALUES (@t, 'ENFORCE', 'ENFORCE', 2, 2)`,
		`INSERT INTO "device-management".control_activation_identities (tenant_id, incarnation, placement_group, placement_epoch, erasure_epoch,
 epoch, revision, request_id, target, binding_hash, state, prepared_at) VALUES (@t, 1, 0, 0, 0, 2, 2, 'open', 'SHADOW', sha256('b'), 'PREPARED', now())`,
	} {
		require.NoError(t, sys.Exec(fence, map[string]any{"t": tenant}).Error)
		_, err := api.ReopenDeviceRoute(ctx, RouteHTTPPull, "ops", "restore")
		require.ErrorIs(t, err, ErrDeviceRouteFenced, fence)
		for _, table := range []string{"control_activation_stages", "control_delivery_holds", "control_admission_policies", "control_activation_identities"} {
			require.NoError(t, sys.Exec(fmt.Sprintf(`DELETE FROM "device-management".%s WHERE tenant_id = ?`, table), tenant).Error)
		}
	}
	// A hold already returned is kept as history and fences nothing, as at the delivery gate.
	require.NoError(t, sys.Exec(`INSERT INTO "device-management".control_delivery_holds VALUES (?, 1, 1, sha256('binding'), 2)`, tenant).Error)
	reopened, err := api.ReopenDeviceRoute(ctx, RouteHTTPPull, "ops", "restore")
	require.NoError(t, err)
	require.Equal(t, RouteOpen, reopened.State)
	require.False(t, deviceRoutes(t, api, ctx)[RouteHTTPPull].Excluded)
	require.NoError(t, pullType(api, ctx, "pull-3"), "a reopened route opens again")
	closing, err = api.CloseDeviceRoute(ctx, RouteHTTPPull, "ops", "retire again")
	require.NoError(t, err)
	require.EqualValues(t, 3, closing.Generation, "a new closure is a new generation")

	// A purge erases the record with the tenant. A record surviving from before the purge
	// would no longer match the binding, and would not count. (A tenant of its own: this one
	// holds attributes, whose sweep needs the service's purge hook.)
	tenant = tenant + "-purged"
	ctx = attributeTestTenant(tenant)
	_, err = api.CloseDeviceRoute(ctx, RouteDesiredConfiguration, "ops", "retire desired delivery")
	require.NoError(t, err)
	_, err = api.SettleDeviceRoute(ctx, RouteDesiredConfiguration)
	require.NoError(t, err)
	require.True(t, deviceRoutes(t, api, ctx)[RouteDesiredConfiguration].Excluded)
	var survivor DeviceRouteExclusion
	require.NoError(t, sys.Where("tenant_id = ? AND route = ?", tenant, RouteDesiredConfiguration).Take(&survivor).Error)
	plan, err := tenantpurge.Classify(core.WithSystemContext(ctx), sys)
	require.NoError(t, err)
	now := time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(core.WithSystemContext(ctx), sys, plan, tenant, now, now, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(core.WithSystemContext(ctx), sys, plan, tenant, now, nil)
	require.NoError(t, err)
	require.NoError(t, tenantpurge.LiftFence(core.WithSystemContext(ctx), sys, plan, tenant, now, nil))
	var left int64
	require.NoError(t, sys.Model(&DeviceRouteExclusion{}).Where("tenant_id = ?", tenant).Count(&left).Error)
	require.Zero(t, left, "the purge sweeps the record")
	require.NoError(t, sys.Create(&survivor).Error)
	require.False(t, deviceRoutes(t, api, ctx)[RouteDesiredConfiguration].Excluded, "a record from an earlier incarnation is no evidence")
	require.ErrorIs(t, api.sendDesiredConfiguration(ctx, "d-arid", &DeviceConfigurationRevision{Revision: 1}), ErrDeviceRouteExcluded,
		"a stale record still refuses")
	_, err = api.SettleDeviceRoute(ctx, RouteDesiredConfiguration)
	require.ErrorIs(t, err, errControlDeferred)
	restarted, err := api.CloseDeviceRoute(ctx, RouteDesiredConfiguration, "ops", "new incarnation")
	require.NoError(t, err)
	require.Equal(t, RouteClosing, restarted.State, "the refusal restarts, it does not lapse")
	require.EqualValues(t, survivor.Generation+1, restarted.Generation)
	require.Equal(t, now.UnixMicro(), restarted.ErasureEpoch)
}

// waitForWaiterUnlessReturned waits until a session waits on an advisory lock, and fails at
// once if the operation that should be waiting has returned instead.
func waitForWaiterUnlessReturned(t *testing.T, db *gorm.DB, returned <-chan error, what string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		select {
		case err := <-returned:
			t.Fatalf("%s returned early instead of waiting: %v", what, err)
		default:
		}
		var waiting int64
		require.NoError(t, db.Raw(`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
 AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&waiting).Error)
		if waiting >= 1 {
			return
		}
		require.True(t, time.Now().Before(deadline), "%s never waited", what)
		time.Sleep(10 * time.Millisecond)
	}
}

// waitForRouteWaiters waits until n sessions wait for an advisory lock.
func waitForRouteWaiters(t *testing.T, db *gorm.DB, n int64) {
	t.Helper()
	require.Eventually(t, func() bool {
		var waiting int64
		return db.Raw(`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
 AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&waiting).Error == nil && waiting >= n
	}, 20*time.Second, 10*time.Millisecond)
}

// A write that took the route's lock before the closure committed finishes first, and the
// closure counts it. Without the exclusive lock the closure would return while a type was
// about to land on the channel.
func TestClaimsV20DMRouteClosureWaitsForWriterPostgres(t *testing.T) {
	api, ctx, _, sys, _ := routeExclusionPG(t)
	type pauseKey struct{}
	entered, release := make(chan struct{}), make(chan struct{})
	require.NoError(t, api.RDB.Database.Callback().Create().Before("gorm:create").Register("test:dm_route_writer_pause", func(tx *gorm.DB) {
		if tx.Statement.Context.Value(pauseKey{}) != nil && tx.Statement.Table == "device_types" {
			close(entered)
			<-release
		}
	}))
	created := make(chan error, 1)
	go func() { created <- pullType(api, context.WithValue(ctx, pauseKey{}, true), "racing") }()
	<-entered
	closed := make(chan error, 1)
	go func() {
		_, err := api.CloseDeviceRoute(ctx, RouteHTTPPull, "ops", "retire")
		closed <- err
	}()
	waitForWaiterUnlessReturned(t, sys, closed, "the closure, while a write held the route,")
	close(release)
	require.NoError(t, <-created)
	require.NoError(t, <-closed)
	_, err := api.SettleDeviceRoute(ctx, RouteHTTPPull)
	var draining *RouteDrainingError
	require.ErrorAs(t, err, &draining, "the write that finished first must be counted")
	require.ErrorIs(t, pullType(api, ctx, "late"), ErrDeviceRouteExcluded)
}

// A delivery holds the route through publication: the closure returns only after the
// document in flight has been handed over.
func TestClaimsV20DMRouteClosureWaitsForDeliveryPostgres(t *testing.T) {
	api, ctx, _, sys, publisher := routeExclusionPG(t)
	publisher.inside, publisher.pause = make(chan struct{}), make(chan struct{})
	sent := make(chan error, 1)
	rev := desiredRouteRevision(t, api, ctx, "d-arid")
	go func() { sent <- api.sendDesiredConfiguration(ctx, "d-arid", rev) }()
	<-publisher.inside
	closed := make(chan error, 1)
	go func() {
		_, err := api.CloseDeviceRoute(ctx, RouteDesiredConfiguration, "ops", "retire")
		closed <- err
	}()
	waitForWaiterUnlessReturned(t, sys, closed, "the closure, while a delivery was in flight,")
	close(publisher.pause)
	require.NoError(t, <-sent)
	require.Equal(t, "d-arid", <-publisher.sent)
	require.NoError(t, <-closed)
	publisher.pause = nil
	require.ErrorIs(t, api.sendDesiredConfiguration(ctx, "d-arid", &DeviceConfigurationRevision{Revision: 1}), ErrDeviceRouteExcluded)
}

// A write that starts while a closure holds the route's lock must read the record only after
// it gets the lock. Read before the lock (or in the same statement, whose snapshot predates
// the wait), it sees the route open and commits after the closure returned.
func TestClaimsV20DMRouteWriterReadsAfterTheLockPostgres(t *testing.T) {
	api, ctx, _, sys, publisher := routeExclusionPG(t)
	type pauseKey struct{}
	entered, release := make(chan struct{}), make(chan struct{})
	require.NoError(t, api.RDB.Database.Callback().Create().Before("gorm:create").Register("test:dm_route_close_pause", func(tx *gorm.DB) {
		if tx.Statement.Context.Value(pauseKey{}) != nil && tx.Statement.Table == "control_route_exclusions" {
			close(entered)
			<-release
		}
	}))
	for _, route := range []string{RouteHTTPPull, RouteDesiredConfiguration} {
		entered, release = make(chan struct{}), make(chan struct{})
		closed := make(chan error, 1)
		go func() {
			_, err := api.CloseDeviceRoute(context.WithValue(ctx, pauseKey{}, true), route, "ops", "retire")
			closed <- err
		}()
		<-entered
		wrote := make(chan error, 1)
		go func() {
			if route == RouteHTTPPull {
				wrote <- pullType(api, ctx, "after")
				return
			}
			wrote <- api.sendDesiredConfiguration(ctx, "d-arid", &DeviceConfigurationRevision{Revision: 1})
		}()
		waitForRouteWaiters(t, sys, 1)
		close(release)
		require.NoError(t, <-closed, route)
		err := <-wrote
		if err == nil {
			err = errors.New("the write landed after the closure")
		}
		require.ErrorIs(t, err, ErrDeviceRouteExcluded, route)
		_, err = api.SettleDeviceRoute(ctx, route)
		require.NoError(t, err, "nothing was opened, so the closure settles at once: %s", route)
	}
	require.Empty(t, publisher.sent)
}

// With enforcement off, no write that could open a route touches the route's table: each
// succeeds while maintenance holds ACCESS EXCLUSIVE on it, and no closure can be written. The
// same lock with the fence engaged refuses the write within its bound, with a clear error.
func TestClaimsV20DMRouteFenceDormantPostgres(t *testing.T) {
	api, ctx, tenant, sys, publisher := routeExclusionPG(t)
	maintenance := sys.Begin()
	defer maintenance.Rollback()
	require.NoError(t, maintenance.Exec(`LOCK TABLE "device-management".control_route_exclusions IN ACCESS EXCLUSIVE MODE`).Error)
	// The MQTT5 route's own key too: a dormant answer must not wait on it either.
	require.NoError(t, lockRoute(maintenance, tenant, RouteMQTT5, true))
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	enableRouteExclusion(t, false)
	_, err := api.CloseDeviceRoute(ctx, RouteHTTPPull, "ops", "retire")
	require.ErrorIs(t, err, ErrDeviceRouteClosureUnavailable, "a closure never exists without its fence")
	// Settle and reopen are refused before they look at the table, as close is: an off build
	// must not finish or lift a closure its writers do not honour.
	_, err = api.SettleDeviceRoute(bounded, RouteHTTPPull)
	require.ErrorIs(t, err, ErrDeviceRouteClosureUnavailable)
	_, err = api.ReopenDeviceRoute(bounded, RouteHTTPPull, "ops", "back")
	require.ErrorIs(t, err, ErrDeviceRouteClosureUnavailable)
	require.NoError(t, pullType(api, bounded, "dormant-pull"), "a dormant write does not wait on the route's table")
	pull := CommandChannelHTTPPull
	_, err = api.UpdateDeviceType(bounded, "sensor", &DeviceTypeUpdateRequest{CommandChannel: dcgraphql.OptionalString{Set: true, Value: &pull}})
	require.NoError(t, err, "nor does a type moved onto the channel")
	require.NoError(t, api.sendDesiredConfiguration(bounded, "d-arid", &DeviceConfigurationRevision{Revision: 1}))
	require.Equal(t, "d-arid", <-publisher.sent)
	_, err = api.CreateIntegration(bounded, &IntegrationCreateRequest{Token: "dormant", Type: string(IntegrationChirpStackV4), Enabled: true, DeviceTypeTokens: []string{"sensor"}})
	require.NoError(t, err)
	mode, err := api.DownlinkMode(bounded)
	require.NoError(t, err, "a dormant MQTT 5 answer does not wait on the route's table or lock")
	require.Equal(t, control.ModeShadow, mode)

	enableRouteExclusion(t, true)
	_, err = api.DownlinkMode(bounded)
	require.ErrorIs(t, err, ErrDeviceRouteBusy, "the control: the engaged answer takes the fence")
	require.ErrorIs(t, pullType(api, bounded, "engaged-pull"), ErrDeviceRouteBusy, "the control: the engaged fence reads the table, and its own bound ends the wait before the context does")
	require.ErrorIs(t, api.sendDesiredConfiguration(bounded, "d-arid", &DeviceConfigurationRevision{Revision: 1}), ErrDeviceRouteBusy)
	_, err = api.UpdateDeviceType(bounded, "dormant-pull", &DeviceTypeUpdateRequest{CommandChannel: dcgraphql.OptionalString{Set: true}})
	require.NoError(t, err, "leaving the channel is never fenced")
	_, err = api.UpdateDeviceType(bounded, "dormant-pull", &DeviceTypeUpdateRequest{CommandChannel: dcgraphql.OptionalString{Set: true, Value: &pull}})
	require.ErrorIs(t, err, ErrDeviceRouteBusy, "a type moved onto the channel is")
	require.Empty(t, publisher.sent)
}

// A delivery whose caller is cancelled while the publish is under way still holds the route
// until the publish returns: the broker writer ignores the cancellation, so the fence must too.
// Released at the cancellation, the closure would return, and settle, before the document was
// handed over.
func TestClaimsV20DMRouteCancelledDeliveryHoldsTheRoutePostgres(t *testing.T) {
	api, ctx, _, sys, publisher := routeExclusionPG(t)
	publisher.inside, publisher.pause = make(chan struct{}), make(chan struct{})
	rev := desiredRouteRevision(t, api, ctx, "d-arid")
	caller, cancelCaller := context.WithTimeout(ctx, time.Minute)
	defer cancelCaller()
	sent := make(chan error, 1)
	go func() {
		sent <- api.sendDesiredConfiguration(caller, "d-arid", rev)
	}()
	<-publisher.inside
	cancelCaller()
	closed := make(chan error, 1)
	go func() {
		_, err := api.CloseDeviceRoute(ctx, RouteDesiredConfiguration, "ops", "retire")
		closed <- err
	}()
	waitForWaiterUnlessReturned(t, sys, closed, "the closure, while a cancelled caller's delivery was in flight,")
	close(publisher.pause)
	require.Equal(t, "d-arid", <-publisher.sent)
	require.NoError(t, <-sent, "the delivery commits although its caller went away")
	require.NoError(t, <-closed)
	settled, err := api.SettleDeviceRoute(ctx, RouteDesiredConfiguration)
	require.NoError(t, err, "the detached handoff got its own acknowledgement")
	require.Equal(t, RouteClosed, settled.State)
}

func desiredRouteRevision(t testing.TB, api *Api, ctx context.Context, token string) *DeviceConfigurationRevision {
	t.Helper()
	id, err := api.deviceIdByToken(ctx, token)
	require.NoError(t, err)
	rev := &DeviceConfigurationRevision{DeviceId: id, Revision: 1, Document: "{}", Digest: ConfigurationDigest([]byte("{}"))}
	require.NoError(t, api.RDB.DB(ctx).Create(rev).Error)
	return rev
}

func TestDesiredPublishObligationSurvivesSenderPostgres(t *testing.T) {
	for _, point := range []string{"before-broker", "lost-puback"} {
		t.Run(point, func(t *testing.T) {
			if tenant := os.Getenv("DC_DESIRED_TEST_TENANT"); tenant != "" {
				enableRouteExclusion(t, true)
				api, ctx := NewApi(newPostgresRdbManager(t)), attributeTestTenant(tenant)
				if os.Getenv("DC_DESIRED_TEST_SETTLE") != "" {
					requireDesiredClosing(t, api, ctx)
					return
				}
				var rev DeviceConfigurationRevision
				require.NoError(t, api.RDB.DB(ctx).Take(&rev).Error)
				api.DeviceDesiredPublisher = desiredPublishFunc(func(publish context.Context) DesiredPublishOutcome {
					if point == "before-broker" {
						os.Exit(42)
					}
					_, writer, proxy := desiredBroker(t)
					loseDesiredPubAck(t, publish, tenant, &rev, writer, proxy)
					return DesiredPublishUnknown
				})
				require.NoError(t, api.sendDesiredConfiguration(ctx, "d-arid", &rev))
				os.Exit(42)
			}
			api, ctx, tenant, sys, _ := routeExclusionPG(t)
			rev := desiredRouteRevision(t, api, ctx, "d-arid")
			child := dctest.Subprocess(ctx, t)
			child.Env = append(child.Environ(), "DC_DESIRED_TEST_TENANT="+tenant)
			out, err := child.CombinedOutput()
			var stopped interface{ ExitCode() int }
			require.ErrorAs(t, err, &stopped, "%s", out)
			require.Equal(t, 42, stopped.ExitCode(), "%s", out)
			require.NoError(t, api.sendDesiredConfiguration(ctx, "d-arid", rev), "a later attempt gets its own PubAck")
			pending, err := listPendingDesiredPublishObligations(sys, tenant, "", 2)
			require.NoError(t, err)
			require.Len(t, pending, 1, "the attempt was committed before the broker call")
			peer := NewApi(api.RDB)
			_, err = peer.CloseDeviceRoute(ctx, RouteDesiredConfiguration, "ops", "retire")
			require.NoError(t, err)
			requireDesiredClosing(t, peer, ctx)
			child = dctest.Subprocess(ctx, t)
			child.Env = append(child.Environ(), "DC_DESIRED_TEST_TENANT="+tenant, "DC_DESIRED_TEST_SETTLE=1")
			out, err = child.CombinedOutput()
			require.NoError(t, err, "%s", out)
		})
	}
}

func requireDesiredClosing(t *testing.T, api *Api, ctx context.Context) {
	t.Helper()
	got, err := api.SettleDeviceRoute(ctx, RouteDesiredConfiguration)
	require.ErrorIs(t, err, errControlDeferred)
	require.Equal(t, RouteClosing, got.State)
}

// A device written with a type read before its transaction must not write that type back: a
// type deleted meanwhile would be inserted again, past the route's fence, after HTTP_PULL was
// closed and settled with no type on the channel. (A provisioning profile cannot reach this:
// TestClaimsV20DMProfileNeverOutlivesItsTypePostgres. The rows that hang off a device:
// TestClaimsV20DMDeletedParentStaysDeletedPostgres.)
func TestClaimsV20DMRouteDeletedTypeStaysDeletedPostgres(t *testing.T) {
	api, ctx, tenant, sys, _ := routeExclusionPG(t)
	type pauseKey struct{}
	const gone = "gone-device-type"
	var fired bool
	var hookErr error
	creates := api.RDB.Database.Callback().Create()
	require.NoError(t, creates.Before("gorm:save_before_associations").Register("test:dm_route_type_delete", func(tx *gorm.DB) {
		if tx.Statement.Context.Value(pauseKey{}) == nil || fired || tx.Statement.Table != "devices" {
			return
		}
		fired = true
		_, closeErr := api.CloseDeviceRoute(ctx, RouteHTTPPull, "ops", "retire")
		_, settleErr := func() (DeviceRouteExclusion, error) {
			if err := sys.Exec(`DELETE FROM "device-management".device_types WHERE tenant_id = ? AND token = ?`, tenant, gone).Error; err != nil {
				return DeviceRouteExclusion{}, err
			}
			return api.SettleDeviceRoute(ctx, RouteHTTPPull)
		}()
		hookErr = errors.Join(closeErr, settleErr)
	}))
	t.Cleanup(func() { _ = creates.Remove("test:dm_route_type_delete") })
	channel := CommandChannelHTTPPull
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: gone, CommandChannel: &channel})
	require.NoError(t, err)
	_, err = api.CreateDevice(context.WithValue(ctx, pauseKey{}, true), &DeviceCreateRequest{Token: "on-" + gone, DeviceTypeToken: gone})
	require.True(t, fired, "the create reached the hook")
	require.NoError(t, hookErr, "the type was deleted and the route closed and settled meanwhile")
	require.Error(t, err, "a device of a deleted type is refused by its foreign key")
	var types int64
	require.NoError(t, sys.Model(&DeviceType{}).Where("tenant_id = ? AND token = ?", tenant, gone).Count(&types).Error)
	require.Zero(t, types, "the deleted type was not written back")
	require.True(t, deviceRoutes(t, api, ctx)[RouteHTTPPull].Excluded)
}

// backendPID is the PostgreSQL backend serving tx's transaction.
func backendPID(t *testing.T, tx *gorm.DB) int64 {
	t.Helper()
	var pid int64
	require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
	return pid
}

// waitForRowWaiter waits until a session whose current statement matches like is blocked by
// the backend blocker, unless the call it is waiting for returns first. Naming both the
// blocker and the statement keeps unrelated contention on the database from passing for it.
func waitForRowWaiter(t *testing.T, db *gorm.DB, returned <-chan error, what string, blocker int64, like string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		select {
		case err := <-returned:
			t.Fatalf("%s returned early instead of waiting: %v", what, err)
		default:
		}
		var waiting int64
		require.NoError(t, db.Raw(`SELECT count(*) FROM pg_stat_activity a
 WHERE a.datname = current_database() AND ?::int = ANY(pg_blocking_pids(a.pid)) AND a.query LIKE ?`, blocker, like).Scan(&waiting).Error)
		if waiting >= 1 {
			return
		}
		require.True(t, time.Now().Before(deadline), "%s never waited", what)
		time.Sleep(10 * time.Millisecond)
	}
}

// A provisioning profile names its type in a column with no foreign key, so a profile write and
// a type delete are ordered by the type's row lock. A delete that wins after the profile write
// read the type leaves it nothing to write; a profile write that wins makes the delete refuse.
// Either way no profile is left naming a type that is gone, which registration would answer
// with PROVISIONING_MISCONFIGURED.
func TestClaimsV20DMProfileNeverOutlivesItsTypePostgres(t *testing.T) {
	api, ctx, tenant, sys := func() (*Api, context.Context, string, *gorm.DB) {
		api, ctx, tenant, sys, _ := routeExclusionPG(t)
		return api, ctx, tenant, sys
	}()
	_, err := api.CreateProvisioningProfile(ctx, &ProvisioningProfileCreateRequest{Token: "pp-held", ProvisionKey: "pp-held-key",
		Strategy: string(ProvisionAllowNew), DeviceTypeToken: "sensor", Enabled: true})
	require.NoError(t, err)
	anchorToken := "race-anchor"
	_, err = api.CreateDeviceTrustAnchor(ctx, &DeviceTrustAnchorCreateRequest{Token: anchorToken, CertificatePem: newRootCA(t, "Race Root").pem()})
	require.NoError(t, err)
	writers := []struct {
		name  string
		write func(ctx context.Context, typeToken string) error
	}{
		{"create", func(ctx context.Context, typeToken string) error {
			_, err := api.CreateProvisioningProfile(ctx, &ProvisioningProfileCreateRequest{Token: "pp-" + typeToken, ProvisionKey: "key-" + typeToken,
				Strategy: string(ProvisionAllowNew), DeviceTypeToken: typeToken, Enabled: true})
			return err
		}},
		{"retype", func(ctx context.Context, typeToken string) error {
			_, err := api.UpdateProvisioningProfile(ctx, "pp-held", &ProvisioningProfileUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf(typeToken)})
			return err
		}},
		// The certificate variant takes the anchor and the tenant's create lock first.
		{"x509-create", func(ctx context.Context, typeToken string) error {
			_, err := api.CreateProvisioningProfile(ctx, &ProvisioningProfileCreateRequest{Token: "ppx-" + typeToken, ProvisionKey: "keyx-" + typeToken,
				Strategy: string(ProvisionAllowNew), DeviceTypeToken: typeToken, Enabled: true, TrustAnchorToken: &anchorToken})
			return err
		}},
	}
	type pauseKey struct{}
	newType := func(token string) uint {
		dt, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: token})
		require.NoError(t, err)
		return dt.ID
	}
	naming := func(id uint) int64 {
		var n int64
		require.NoError(t, sys.Model(&ProvisioningProfile{}).Where("tenant_id = ? AND device_type_id = ?", tenant, id).Count(&n).Error)
		return n
	}

	// A create writes its row before it takes the type, so a delete can also win in between. The
	// uncommitted row is invisible to it, and the create must then roll back.
	t.Run("the delete wins after the insert", func(t *testing.T) {
		var gone string
		var fired bool
		var hookErr error
		creates := api.RDB.Database.Callback().Create()
		require.NoError(t, creates.After("gorm:create").Register("test:dm_profile_type_gap", func(tx *gorm.DB) {
			if tx.Statement.Context.Value(pauseKey{}) == nil || fired || tx.Statement.Table != "provisioning_profiles" {
				return
			}
			fired = true
			_, hookErr = api.DeleteDeviceType(ctx, gone)
		}))
		t.Cleanup(func() { _ = creates.Remove("test:dm_profile_type_gap") })
		for _, writer := range writers {
			if writer.name == "retype" {
				continue
			}
			gone, fired, hookErr = "gone-gap-"+writer.name, false, nil
			id := newType(gone)
			err := writer.write(context.WithValue(ctx, pauseKey{}, true), gone)
			require.True(t, fired, writer.name)
			require.NoError(t, hookErr, "%s: the type was deleted between the insert and the type's lock", writer.name)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound, writer.name)
			require.Zero(t, naming(id), "%s: the create rolled back", writer.name)
		}
	})

	t.Run("the delete wins after the read", func(t *testing.T) {
		var gone string
		var fired bool
		var hookErr error
		queries := api.RDB.Database.Callback().Query()
		require.NoError(t, queries.After("gorm:query").Register("test:dm_profile_type_delete", func(tx *gorm.DB) {
			if tx.Statement.Context.Value(pauseKey{}) == nil || fired || tx.Statement.Table != "device_types" ||
				!strings.Contains(fmt.Sprint(tx.Statement.Vars), gone) {
				return
			}
			fired = true
			_, hookErr = api.DeleteDeviceType(ctx, gone)
		}))
		t.Cleanup(func() { _ = queries.Remove("test:dm_profile_type_delete") })
		for _, writer := range writers {
			gone, fired, hookErr = "gone-read-"+writer.name, false, nil
			id := newType(gone)
			err := writer.write(context.WithValue(ctx, pauseKey{}, true), gone)
			require.True(t, fired, writer.name)
			require.NoError(t, hookErr, "%s: the type was deleted after the profile write read it", writer.name)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound, "%s: the type is gone by the time the profile is written", writer.name)
			require.Zero(t, naming(id), "%s: no profile names the deleted type", writer.name)
		}
	})

	t.Run("the profile write wins", func(t *testing.T) {
		var gone string
		var fired bool
		var deleted chan error
		hook := func(tx *gorm.DB) {
			if tx.Statement.Context.Value(pauseKey{}) == nil || fired || !takesParentShare(tx, "device_types") {
				return
			}
			fired = true
			writer := backendPID(t, tx)
			deleted = make(chan error, 1)
			returned := make(chan error, 1)
			go func() {
				_, err := api.DeleteDeviceType(ctx, gone)
				returned <- err
				deleted <- err
			}()
			// The delete must wait for this write to end, at its row lock, not count around it.
			waitForRowWaiter(t, sys, returned, "the type delete, while a profile naming the type was being written,",
				writer, `%"device_types"%FOR NO KEY UPDATE%`)
		}
		queries := api.RDB.Database.Callback().Query()
		require.NoError(t, queries.After("gorm:query").Register("test:dm_profile_type_race", hook))
		t.Cleanup(func() { _ = queries.Remove("test:dm_profile_type_race") })
		for _, writer := range writers {
			gone, fired = "gone-race-"+writer.name, false
			id := newType(gone)
			require.NoError(t, writer.write(context.WithValue(ctx, pauseKey{}, true), gone), writer.name)
			require.True(t, fired, writer.name)
			require.ErrorIs(t, <-deleted, ErrEntityInUse, "%s: the delete counted the profile after waiting for it", writer.name)
			require.Equal(t, int64(1), naming(id), writer.name)
			var types int64
			require.NoError(t, sys.Model(&DeviceType{}).Where("tenant_id = ? AND id = ?", tenant, id).Count(&types).Error)
			require.Equal(t, int64(1), types, "%s: the type a profile names stays", writer.name)
		}
	})
}

// A device type names its adopted profile in a column with no foreign key, so a type create or
// re-point and a profile delete are ordered by the profile's row lock, as definitions are. A
// delete that wins after the type write read the profile leaves it nothing to name; a type write
// that wins makes the delete refuse.
func TestClaimsV20DMTypeNeverOutlivesItsProfilePostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "type-held"})
	require.NoError(t, err)
	writers := []struct {
		name  string
		write func(ctx context.Context, profile string) error
	}{
		{"type create", func(ctx context.Context, profile string) error {
			_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "dt-" + profile, ProfileToken: &profile})
			return err
		}},
		{"type re-point", func(ctx context.Context, profile string) error {
			_, err := api.UpdateDeviceType(ctx, "type-held", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf(profile)})
			return err
		}},
	}
	type pauseKey struct{}
	newProfile := func(token string) uint {
		p, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: token})
		require.NoError(t, err)
		return p.ID
	}
	naming := func(id uint) int64 {
		var n int64
		require.NoError(t, sys.Model(&DeviceType{}).Where("tenant_id = ? AND profile_id = ?", tenant, id).Count(&n).Error)
		return n
	}
	profiles := func(id uint) int64 {
		var n int64
		require.NoError(t, sys.Model(&DeviceProfile{}).Unscoped().Where("tenant_id = ? AND id = ?", tenant, id).Count(&n).Error)
		return n
	}

	t.Run("the delete wins after the read", func(t *testing.T) {
		var gone string
		var fired bool
		var hookErr error
		queries := api.RDB.Database.Callback().Query()
		require.NoError(t, queries.After("gorm:query").Register("test:dm_type_profile_delete", func(tx *gorm.DB) {
			if tx.Statement.Context.Value(pauseKey{}) == nil || fired || tx.Statement.Table != "device_profiles" ||
				!strings.Contains(fmt.Sprint(tx.Statement.Vars), gone) {
				return
			}
			fired = true
			var deleted bool
			if deleted, hookErr = api.DeleteDeviceProfile(ctx, gone); hookErr == nil && !deleted {
				hookErr = errors.New("the profile was not deleted")
			}
		}))
		t.Cleanup(func() { _ = queries.Remove("test:dm_type_profile_delete") })
		for i, w := range writers {
			gone, fired, hookErr = fmt.Sprintf("type-gone-read-%d", i), false, nil
			id := newProfile(gone)
			err := w.write(context.WithValue(ctx, pauseKey{}, true), gone)
			require.True(t, fired, w.name)
			require.NoError(t, hookErr, "%s: the profile was deleted after the type write read it", w.name)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound, "%s: the profile is gone by the time the type is written", w.name)
			require.Zero(t, naming(id), "%s: no type names the deleted profile", w.name)
		}
	})

	t.Run("the type write wins", func(t *testing.T) {
		var gone string
		var fired bool
		var deleted chan error
		hook := func(tx *gorm.DB) {
			if tx.Statement.Context.Value(pauseKey{}) == nil || fired || tx.Statement.Table != "device_types" {
				return
			}
			fired = true
			writer := backendPID(t, tx)
			deleted = make(chan error, 1)
			returned := make(chan error, 1)
			go func() {
				_, err := api.DeleteDeviceProfile(ctx, gone)
				returned <- err
				deleted <- err
			}()
			waitForRowWaiter(t, sys, returned, "the profile delete, while a type naming the profile was being written,",
				writer, `%"device_profiles"%FOR NO KEY UPDATE%`)
		}
		creates, updates := api.RDB.Database.Callback().Create(), api.RDB.Database.Callback().Update()
		require.NoError(t, creates.Before("gorm:create").Register("test:dm_type_profile_race", hook))
		require.NoError(t, updates.Before("gorm:update").Register("test:dm_type_profile_race", hook))
		t.Cleanup(func() {
			_ = creates.Remove("test:dm_type_profile_race")
			_ = updates.Remove("test:dm_type_profile_race")
		})
		for i, w := range writers {
			gone, fired = fmt.Sprintf("type-gone-race-%d", i), false
			id := newProfile(gone)
			require.NoError(t, w.write(context.WithValue(ctx, pauseKey{}, true), gone), w.name)
			require.True(t, fired, w.name)
			require.ErrorIs(t, <-deleted, ErrEntityInUse, "%s: the delete counted the type after waiting for it", w.name)
			require.Equal(t, int64(1), naming(id), w.name)
			require.Equal(t, int64(1), profiles(id), "%s: the profile a type names stays", w.name)
		}
	})

	// A type update that restates the profile the type already has writes nothing to the column.
	// Forced schedule: the update resolves P; another update re-points the type to Q and commits;
	// P is deleted; then the first update writes.
	t.Run("a restated profile is not written back", func(t *testing.T) {
		from, to := "type-restate-from", "type-restate-to"
		fromID, toID := newProfile(from), newProfile(to)
		_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "type-restated", ProfileToken: &from})
		require.NoError(t, err)
		var fired bool
		var hookErr error
		queries := api.RDB.Database.Callback().Query()
		require.NoError(t, queries.After("gorm:after_query").Register("test:dm_type_restated", func(tx *gorm.DB) {
			if tx.Statement.Context.Value(pauseKey{}) == nil || fired || tx.Statement.Table != "device_profiles" ||
				!strings.Contains(fmt.Sprint(tx.Statement.Vars), from) {
				return
			}
			fired = true
			if _, hookErr = api.UpdateDeviceType(ctx, "type-restated", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf(to)}); hookErr != nil {
				return
			}
			var deleted bool
			if deleted, hookErr = api.DeleteDeviceProfile(ctx, from); hookErr == nil && !deleted {
				hookErr = errors.New("the profile was not deleted")
			}
		}))
		t.Cleanup(func() { _ = queries.Remove("test:dm_type_restated") })
		_, err = api.UpdateDeviceType(context.WithValue(ctx, pauseKey{}, true), "type-restated",
			&DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf(from), Name: dcgraphql.OptionalStringOf("renamed")})
		require.True(t, fired)
		require.NoError(t, hookErr, "the type was re-pointed and the profile it had deleted after the update resolved it")
		require.NoError(t, err, "the restating update applies its other fields")
		require.Zero(t, profiles(fromID))
		require.Zero(t, naming(fromID), "the restating update did not write the deleted profile back")
		var row struct {
			ProfileId *uint
			Name      sql.NullString
		}
		require.NoError(t, sys.Model(&DeviceType{}).Select("profile_id", "name").Where("tenant_id = ? AND token = ?", tenant, "type-restated").Take(&row).Error)
		require.NotNil(t, row.ProfileId)
		require.Equal(t, toID, *row.ProfileId, "the type stays where the re-point put it")
		require.Equal(t, "renamed", row.Name.String)
	})
}

// A re-point locks the type's old and new profile before it updates the type, and the review
// trigger then locks the type's actual old profile once it holds the type row. A re-point whose
// read is stale must not reach that trigger: the actual old profile is one it never ordered, and a
// concurrent re-point can hold it while waiting for the type. Forced schedule: A reads T on P;
// B moves T to Q and commits; C locks Q and S and pauses before updating T; A then re-points T
// to R. A must be refused as stale without waiting, and C must then complete.
func TestClaimsV20DMTypeRepointsDoNotDeadlockPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	for _, p := range []string{"rp-p", "rp-q", "rp-r", "rp-s"} {
		_, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: p})
		require.NoError(t, err)
	}
	from := "rp-p"
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "rp-type", ProfileToken: &from})
	require.NoError(t, err)
	type stepA struct{}
	type stepC struct{}
	cHolding, releaseC := make(chan struct{}), make(chan struct{})
	cDone := make(chan error, 1)
	var fired, cFired bool
	var hookErr error
	queries, updates := api.RDB.Database.Callback().Query(), api.RDB.Database.Callback().Update()
	require.NoError(t, updates.Before("gorm:update").Register("test:dm_repoint_hold_c", func(tx *gorm.DB) {
		if tx.Statement.Context.Value(stepC{}) == nil || cFired || tx.Statement.Table != "device_types" {
			return
		}
		cFired = true
		close(cHolding)
		<-releaseC
	}))
	require.NoError(t, queries.After("gorm:after_query").Register("test:dm_repoint_stale_a", func(tx *gorm.DB) {
		if tx.Statement.Context.Value(stepA{}) == nil || fired || tx.Statement.Table != "device_types" {
			return
		}
		fired = true
		if _, hookErr = api.UpdateDeviceType(ctx, "rp-type", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("rp-q")}); hookErr != nil {
			return
		}
		go func() {
			_, err := api.UpdateDeviceType(context.WithValue(ctx, stepC{}, true), "rp-type", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("rp-s")})
			cDone <- err
		}()
		select {
		case <-cHolding:
		case err := <-cDone:
			hookErr = fmt.Errorf("C finished before it paused: %v", err)
		case <-time.After(20 * time.Second):
			hookErr = errors.New("C never reached its update")
		}
	}))
	t.Cleanup(func() {
		_ = queries.Remove("test:dm_repoint_stale_a")
		_ = updates.Remove("test:dm_repoint_hold_c")
	})
	aDone := make(chan error, 1)
	go func() {
		_, err := api.UpdateDeviceType(context.WithValue(ctx, stepA{}, true), "rp-type", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("rp-r")})
		aDone <- err
	}()
	var aErr error
	waitedOnC := false
	select {
	case aErr = <-aDone:
	case <-time.After(10 * time.Second):
		waitedOnC = true
	}
	close(releaseC)
	if waitedOnC {
		aErr = receiveWithin(t, aDone, "A")
	}
	require.NoError(t, hookErr, "the schedule was set up (A: %v)", aErr)
	require.True(t, fired, "A never reached its read (A: %v)", aErr)
	cErr := receiveWithin(t, cDone, "C")
	require.False(t, waitedOnC, "the stale re-point waited on a profile the concurrent re-point held (A: %v, C: %v)", aErr, cErr)
	require.ErrorIs(t, aErr, ErrDeviceTypeProfileMoved, "the stale re-point is refused, writing nothing")
	require.NoError(t, cErr, "the current re-point completes")
	var current DeviceType
	require.NoError(t, sys.Where("tenant_id = ? AND token = ?", tenant, "rp-type").Take(&current).Error)
	var s DeviceProfile
	require.NoError(t, sys.Where("tenant_id = ? AND token = ?", tenant, "rp-s").Take(&s).Error)
	require.NotNil(t, current.ProfileId)
	require.Equal(t, s.ID, *current.ProfileId)
}

// A device re-type locks its old type's profile in the review guard, and the device trigger
// then looks that profile up again from the type. Were the type re-pointed in between, the
// trigger would ask, while holding the device, for a profile a concurrent re-point holds while
// it waits for that device (it stamps every device of the type). The re-type holds the type
// after the profile, as a re-point takes them, so it waits for that re-point instead and is
// refused as stale once the type has moved on, writing nothing.
func TestClaimsV20DMStaleRetypeDoesNotDeadlockPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	for _, p := range []string{"rt-p", "rt-q", "rt-s"} {
		_, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: p})
		require.NoError(t, err)
	}
	from := "rt-p"
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "rt-from", ProfileToken: &from})
	require.NoError(t, err)
	_, err = api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "rt-to"})
	require.NoError(t, err)
	_, err = api.CreateDevice(ctx, &DeviceCreateRequest{Token: "rt-dev", DeviceTypeToken: "rt-from"})
	require.NoError(t, err)
	type stepX struct{}
	type stepY struct{}
	yHolding, releaseY := make(chan struct{}), make(chan struct{})
	yDone := make(chan error, 1)
	var fired, yFired bool
	var yPID int64
	var hookErr error
	queries, updates := api.RDB.Database.Callback().Query(), api.RDB.Database.Callback().Update()
	// Y, the current re-point, pauses holding both its profiles and the type, before it stamps
	// the type's devices.
	require.NoError(t, updates.Before("gorm:update").Register("test:dm_retype_hold_y", func(tx *gorm.DB) {
		if tx.Statement.Context.Value(stepY{}) == nil || yFired || tx.Statement.Table != "devices" {
			return
		}
		yFired = true
		yPID = backendPID(t, tx)
		close(yHolding)
		<-releaseY
	}))
	// X, the re-type, has read the old type (on rt-p) when the type is re-pointed to rt-q and Y
	// starts re-pointing it on to rt-s.
	require.NoError(t, queries.After("gorm:after_query").Register("test:dm_retype_stale_x", func(tx *gorm.DB) {
		if _, single := tx.Statement.Dest.(*DeviceType); !single || tx.Statement.Context.Value(stepX{}) == nil || fired {
			return
		}
		fired = true
		if _, hookErr = api.UpdateDeviceType(ctx, "rt-from", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("rt-q")}); hookErr != nil {
			return
		}
		go func() {
			_, err := api.UpdateDeviceType(context.WithValue(ctx, stepY{}, true), "rt-from", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("rt-s")})
			yDone <- err
		}()
		select {
		case <-yHolding:
		case err := <-yDone:
			hookErr = fmt.Errorf("Y finished before it paused: %v", err)
		case <-time.After(20 * time.Second):
			hookErr = errors.New("Y never reached its device stamp")
		}
	}))
	t.Cleanup(func() {
		_ = queries.Remove("test:dm_retype_stale_x")
		_ = updates.Remove("test:dm_retype_hold_y")
	})
	xDone := make(chan error, 1)
	go func() {
		_, err := api.UpdateDevice(context.WithValue(ctx, stepX{}, true), "rt-dev", &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("rt-to")})
		xDone <- err
	}()
	select {
	case <-yHolding:
	case err := <-xDone:
		t.Fatalf("the re-type returned before the re-point paused: %v (hook: %v)", err, hookErr)
	case <-time.After(30 * time.Second):
		t.Fatalf("the re-point never paused (hook: %v)", hookErr)
	}
	// X now waits on Y, for the type (or, without the pin, for rt-q in the trigger, holding the
	// device Y is about to stamp).
	waitForRowWaiter(t, sys, xDone, "the stale re-type, behind the current re-point,", yPID, "%")
	close(releaseY)
	xErr, yErr := receiveWithin(t, xDone, "the re-type"), receiveWithin(t, yDone, "the re-point")
	require.NoError(t, hookErr)
	require.NoError(t, yErr, "the current re-point completes (X: %v)", xErr)
	require.ErrorIs(t, xErr, ErrDeviceTypeMoved, "the stale re-type is refused, writing nothing")
	var dev Device
	require.NoError(t, sys.Where("tenant_id = ? AND token = ?", tenant, "rt-dev").Take(&dev).Error)
	var fromType DeviceType
	require.NoError(t, sys.Where("tenant_id = ? AND token = ?", tenant, "rt-from").Take(&fromType).Error)
	require.Equal(t, fromType.ID, dev.DeviceTypeId, "the device stays on its type")
	// The re-type succeeds once reread.
	_, err = api.UpdateDevice(ctx, "rt-dev", &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("rt-to")})
	require.NoError(t, err)
}

// A re-type checks the guard of the type it read the device on. If another re-type moved the
// device meanwhile, the device trigger would look the profile up from a type this one never
// pinned, so the update matches only the type it read and the stale re-type is refused.
func TestClaimsV20DMStaleRetypeIsRefusedPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	for _, p := range []string{"sr-p", "sr-q"} {
		_, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: p})
		require.NoError(t, err)
	}
	for typ, profile := range map[string]string{"sr-a": "sr-p", "sr-b": "sr-q"} {
		_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: typ, ProfileToken: &profile})
		require.NoError(t, err)
	}
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "sr-c"})
	require.NoError(t, err)
	_, err = api.CreateDevice(ctx, &DeviceCreateRequest{Token: "sr-dev", DeviceTypeToken: "sr-a"})
	require.NoError(t, err)
	type stepX struct{}
	var fired bool
	var hookErr error
	queries := api.RDB.Database.Callback().Query()
	require.NoError(t, queries.After("gorm:after_query").Register("test:dm_retype_moved_x", func(tx *gorm.DB) {
		if _, single := tx.Statement.Dest.(*DeviceType); !single || tx.Statement.Context.Value(stepX{}) == nil || fired {
			return
		}
		fired = true
		_, hookErr = api.UpdateDevice(ctx, "sr-dev", &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("sr-b")})
	}))
	t.Cleanup(func() { _ = queries.Remove("test:dm_retype_moved_x") })
	_, err = api.UpdateDevice(context.WithValue(ctx, stepX{}, true), "sr-dev", &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("sr-c")})
	require.True(t, fired)
	require.NoError(t, hookErr, "the device was moved to sr-b while the re-type ran")
	require.ErrorIs(t, err, ErrDeviceTypeMoved, "the re-type from sr-a is refused once the device is on sr-b")
	var dev Device
	require.NoError(t, sys.Where("tenant_id = ? AND token = ?", tenant, "sr-dev").Take(&dev).Error)
	var b DeviceType
	require.NoError(t, sys.Where("tenant_id = ? AND token = ?", tenant, "sr-b").Take(&b).Error)
	require.Equal(t, b.ID, dev.DeviceTypeId, "the device stays where the other re-type put it")
}

// A re-type whose source is gone by the time it looks is stale, not addressed to something that
// does not exist: another request moved the device and deleted the emptied type, or re-pointed
// the type and deleted the profile it left. Both are the retryable refusal. A device that is
// itself gone stays not found.
func TestClaimsV20DMRetypeFromADeletedSourceIsStalePostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	type stepX struct{}
	for _, c := range []struct {
		name  string
		reads func(tx *gorm.DB) bool
		other func(prefix string) error
		want  error
		lands string
	}{
		{"moved", func(tx *gorm.DB) bool { _, ok := tx.Statement.Dest.(*[]*Device); return ok }, func(p string) error {
			if _, err := api.UpdateDevice(ctx, p+"-dev", &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf(p + "-other")}); err != nil {
				return err
			}
			_, err := api.DeleteDeviceType(ctx, p+"-from")
			return err
		}, ErrDeviceTypeMoved, "-other"},
		{"pinned", func(tx *gorm.DB) bool { _, ok := tx.Statement.Dest.(*DeviceType); return ok }, func(p string) error {
			if _, err := api.UpdateDevice(ctx, p+"-dev", &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf(p + "-other")}); err != nil {
				return err
			}
			_, err := api.DeleteDeviceType(ctx, p+"-from")
			return err
		}, ErrDeviceTypeMoved, "-other"},
		{"repointed", func(tx *gorm.DB) bool { _, ok := tx.Statement.Dest.(*DeviceType); return ok }, func(p string) error {
			if _, err := api.UpdateDeviceType(ctx, p+"-from", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf(p + "-q")}); err != nil {
				return err
			}
			_, err := api.DeleteDeviceProfile(ctx, p+"-p")
			return err
		}, ErrDeviceTypeMoved, "-from"},
		{"deleted", func(tx *gorm.DB) bool { _, ok := tx.Statement.Dest.(*[]*Device); return ok }, func(p string) error {
			if _, err := api.DeleteDevice(ctx, p+"-dev"); err != nil {
				return err
			}
			_, err := api.DeleteDeviceType(ctx, p+"-from")
			return err
		}, gorm.ErrRecordNotFound, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := "ds-" + c.name
			for _, profile := range []string{p + "-p", p + "-q"} {
				_, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: profile})
				require.NoError(t, err)
			}
			from := p + "-p"
			_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: p + "-from", ProfileToken: &from})
			require.NoError(t, err)
			for _, typ := range []string{p + "-other", p + "-to"} {
				_, err = api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: typ})
				require.NoError(t, err)
			}
			_, err = api.CreateDevice(ctx, &DeviceCreateRequest{Token: p + "-dev", DeviceTypeToken: p + "-from"})
			require.NoError(t, err)
			var fired bool
			var hookErr error
			queries := api.RDB.Database.Callback().Query()
			require.NoError(t, queries.After("gorm:after_query").Register("test:dm_retype_source_gone", func(tx *gorm.DB) {
				if tx.Statement.Context.Value(stepX{}) == nil || fired || !c.reads(tx) {
					return
				}
				fired = true
				hookErr = c.other(p)
			}))
			defer func() { _ = queries.Remove("test:dm_retype_source_gone") }()
			_, err = api.UpdateDevice(context.WithValue(ctx, stepX{}, true), p+"-dev", &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf(p + "-to")})
			require.True(t, fired)
			require.NoError(t, hookErr, "the other request committed while the re-type ran")
			require.ErrorIs(t, err, c.want)
			if c.lands == "" {
				return
			}
			var landed string
			require.NoError(t, sys.Raw(`SELECT t.token FROM "device-management".devices d JOIN "device-management".device_types t ON t.id = d.device_type_id
 WHERE d.tenant_id = ? AND d.token = ?`, tenant, p+"-dev").Scan(&landed).Error)
			require.Equal(t, p+c.lands, landed, "the refused re-type wrote nothing")
			_, err = api.UpdateDevice(ctx, p+"-dev", &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf(p + "-to")})
			require.NoError(t, err, "a retry succeeds")
		})
	}
}

// A profile delete waits for the writers holding its profile FOR SHARE, and PostgreSQL lets a new
// FOR SHARE in past a waiting FOR NO KEY UPDATE. Writers that overlap without a gap would hold the
// delete off for as long as they keep coming, so the delete's wait is bounded: past it the delete
// refuses as busy, deleting nothing, and a retry once the writers stop succeeds.
func TestClaimsV20DMProfileDeleteWaitIsBoundedPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	id := func() uint {
		p, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: "contended"})
		require.NoError(t, err)
		return p.ID
	}()
	// A writer holds the profile as a definition write does, until released.
	type holder struct {
		pid     int64
		release chan struct{}
		done    chan error
	}
	hold := func() *holder {
		h := &holder{release: make(chan struct{}), done: make(chan error, 1)}
		held := make(chan int64, 1)
		go func() {
			h.done <- api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
				if err := lockDeviceProfileForReference(tx, id, "contended"); err != nil {
					held <- 0
					return err
				}
				var pid int64
				if err := tx.Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
					held <- 0
					return err
				}
				held <- pid
				<-h.release
				return nil
			})
		}()
		select {
		case h.pid = <-held:
		case <-time.After(10 * time.Second):
			t.Fatal("a writer could not take the profile FOR SHARE while the delete waited")
		}
		require.NotZero(t, h.pid, "the writer took the profile")
		return h
	}
	current := hold()
	returned := make(chan error, 1)
	go func() {
		_, err := api.DeleteDeviceProfile(ctx, "contended")
		returned <- err
	}()
	waitForRowWaiter(t, sys, returned, "the profile delete", current.pid, `%"device_profiles"%FOR NO KEY UPDATE%`)
	// Overlapping writers: each next one takes the profile before the previous one lets go.
	var deleteErr error
	stop := time.After(20 * time.Second)
rotate:
	for {
		next := hold()
		close(current.release)
		require.NoError(t, <-current.done)
		current = next
		select {
		case deleteErr = <-returned:
			break rotate
		case <-stop:
			close(current.release)
			<-current.done
			t.Fatal("the profile delete was held off by overlapping writers without bound")
		case <-time.After(200 * time.Millisecond):
		}
	}
	close(current.release)
	require.NoError(t, <-current.done)
	// It returned while writers were still overlapping: only its own bound can have ended it.
	require.ErrorIs(t, deleteErr, ErrDeviceProfileBusy, "the delete gave up past its bound")
	var n int64
	require.NoError(t, sys.Model(&DeviceProfile{}).Where("tenant_id = ? AND id = ?", tenant, id).Count(&n).Error)
	require.Equal(t, int64(1), n, "a busy delete deleted nothing")
	deleted, err := api.DeleteDeviceProfile(ctx, "contended")
	require.NoError(t, err, "with the writers gone the delete succeeds")
	require.True(t, deleted)
}

// A command, metric or detection-rule definition names its profile in a column with no foreign
// key, so a definition write and a profile delete are ordered by the profile's row lock, as a
// provisioning profile and its type are. A delete that wins after the write read the profile
// leaves it nothing to write; a write that wins is deleted with the profile. Either way no
// definition is left naming a profile that is gone.
func TestClaimsV20DMDefinitionNeverOutlivesItsProfilePostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	_, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: "defs-home"})
	require.NoError(t, err)
	seq := 0
	// Each reparent moves a definition of its own off defs-home.
	homed := func(kind string) string {
		seq++
		token := fmt.Sprintf("home-%s-%d", kind, seq)
		var err error
		switch kind {
		case "command":
			_, err = api.CreateCommandDefinition(ctx, &CommandDefinitionCreateRequest{Token: token, DeviceProfileToken: "defs-home", CommandKey: token})
		case "metric":
			_, err = api.CreateMetricDefinition(ctx, &MetricDefinitionCreateRequest{Token: token, DeviceProfileToken: "defs-home", MetricKey: token, DataType: string(MetricDouble)})
		default:
			_, err = api.CreateDetectionRule(ctx, &DetectionRuleCreateRequest{Token: token, DeviceProfileToken: "defs-home", Definition: `{}`})
		}
		require.NoError(t, err)
		return token
	}
	type writer struct {
		name, table string
		write       func(ctx context.Context, profile string) error
	}
	writers := []writer{
		{"command create", "command_definitions", func(ctx context.Context, profile string) error {
			_, err := api.CreateCommandDefinition(ctx, &CommandDefinitionCreateRequest{Token: "cd-" + profile, DeviceProfileToken: profile, CommandKey: "drive"})
			return err
		}},
		{"metric create", "metric_definitions", func(ctx context.Context, profile string) error {
			_, err := api.CreateMetricDefinition(ctx, &MetricDefinitionCreateRequest{Token: "md-" + profile, DeviceProfileToken: profile, MetricKey: "tempC", DataType: string(MetricDouble)})
			return err
		}},
		{"rule create", "detection_rules", func(ctx context.Context, profile string) error {
			_, err := api.CreateDetectionRule(ctx, &DetectionRuleCreateRequest{Token: "dr-" + profile, DeviceProfileToken: profile, Definition: `{}`})
			return err
		}},
	}
	for _, kind := range []string{"command", "metric", "rule"} {
		table := map[string]string{"command": "command_definitions", "metric": "metric_definitions", "rule": "detection_rules"}[kind]
		writers = append(writers, writer{kind + " reparent", table, func(ctx context.Context, profile string) error {
			token := homed(kind)
			to := dcgraphql.OptionalStringOf(profile)
			var err error
			switch kind {
			case "command":
				_, err = api.UpdateCommandDefinition(ctx, token, &CommandDefinitionUpdateRequest{DeviceProfileToken: to})
			case "metric":
				_, err = api.UpdateMetricDefinition(ctx, token, &MetricDefinitionUpdateRequest{DeviceProfileToken: to})
			default:
				_, err = api.UpdateDetectionRule(ctx, token, &DetectionRuleUpdateRequest{DeviceProfileToken: to})
			}
			return err
		}})
	}
	type pauseKey struct{}
	newProfile := func(token string) uint {
		p, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: token})
		require.NoError(t, err)
		return p.ID
	}
	naming := func(id uint) int64 {
		var total int64
		for _, table := range []string{"command_definitions", "metric_definitions", "detection_rules"} {
			var n int64
			require.NoError(t, sys.Table(`"device-management".`+table).Where("tenant_id = ? AND device_profile_id = ?", tenant, id).Count(&n).Error)
			total += n
		}
		return total
	}
	profiles := func(id uint) int64 {
		var n int64
		require.NoError(t, sys.Model(&DeviceProfile{}).Unscoped().Where("tenant_id = ? AND id = ?", tenant, id).Count(&n).Error)
		return n
	}

	// A create writes its row before it takes the profile, so a delete can also win in between.
	// The uncommitted row is invisible to it, and the create must then roll back.
	t.Run("the delete wins after the insert", func(t *testing.T) {
		var gone, table string
		var fired bool
		var hookErr error
		creates := api.RDB.Database.Callback().Create()
		require.NoError(t, creates.After("gorm:create").Register("test:dm_definition_profile_gap", func(tx *gorm.DB) {
			if tx.Statement.Context.Value(pauseKey{}) == nil || fired || tx.Statement.Table != table {
				return
			}
			fired = true
			var deleted bool
			if deleted, hookErr = api.DeleteDeviceProfile(ctx, gone); hookErr == nil && !deleted {
				hookErr = errors.New("the profile was not deleted")
			}
		}))
		t.Cleanup(func() { _ = creates.Remove("test:dm_definition_profile_gap") })
		for i, w := range writers {
			if !strings.HasSuffix(w.name, " create") {
				continue
			}
			gone, table, fired, hookErr = fmt.Sprintf("gone-gap-%d", i), w.table, false, nil
			id := newProfile(gone)
			err := w.write(context.WithValue(ctx, pauseKey{}, true), gone)
			require.True(t, fired, w.name)
			require.NoError(t, hookErr, "%s: the profile was deleted between the insert and the profile's lock", w.name)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound, w.name)
			require.Zero(t, naming(id), "%s: the create rolled back", w.name)
		}
	})

	t.Run("the delete wins after the read", func(t *testing.T) {
		var gone string
		var fired bool
		var hookErr error
		queries := api.RDB.Database.Callback().Query()
		require.NoError(t, queries.After("gorm:query").Register("test:dm_definition_profile_delete", func(tx *gorm.DB) {
			if tx.Statement.Context.Value(pauseKey{}) == nil || fired || tx.Statement.Table != "device_profiles" ||
				!strings.Contains(fmt.Sprint(tx.Statement.Vars), gone) {
				return
			}
			fired = true
			var deleted bool
			if deleted, hookErr = api.DeleteDeviceProfile(ctx, gone); hookErr == nil && !deleted {
				hookErr = errors.New("the profile was not deleted")
			}
		}))
		t.Cleanup(func() { _ = queries.Remove("test:dm_definition_profile_delete") })
		for i, w := range writers {
			gone, fired, hookErr = fmt.Sprintf("gone-read-%d", i), false, nil
			id := newProfile(gone)
			err := w.write(context.WithValue(ctx, pauseKey{}, true), gone)
			require.True(t, fired, w.name)
			require.NoError(t, hookErr, "%s: the profile was deleted after the write read it", w.name)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound, "%s: the profile is gone by the time the definition is written", w.name)
			require.Zero(t, naming(id), "%s: no definition names the deleted profile", w.name)
		}
	})

	t.Run("the definition write wins", func(t *testing.T) {
		var gone string
		var fired bool
		var deleted chan error
		hook := func(tx *gorm.DB) {
			if tx.Statement.Context.Value(pauseKey{}) == nil || fired || !takesParentShare(tx, "device_profiles") {
				return
			}
			fired = true
			writer := backendPID(t, tx)
			deleted = make(chan error, 1)
			returned := make(chan error, 1)
			go func() {
				ok, err := api.DeleteDeviceProfile(ctx, gone)
				if err == nil && !ok {
					err = errors.New("the profile was not deleted")
				}
				returned <- err
				deleted <- err
			}()
			// The delete must wait for this write to end, at the profile's row lock, and then
			// delete what it wrote.
			waitForRowWaiter(t, sys, returned, "the profile delete, while a definition naming the profile was being written,",
				writer, `%"device_profiles"%FOR NO KEY UPDATE%`)
		}
		queries := api.RDB.Database.Callback().Query()
		require.NoError(t, queries.After("gorm:query").Register("test:dm_definition_profile_race", hook))
		t.Cleanup(func() { _ = queries.Remove("test:dm_definition_profile_race") })
		for i, w := range writers {
			gone, fired = fmt.Sprintf("gone-race-%d", i), false
			id := newProfile(gone)
			require.NoError(t, w.write(context.WithValue(ctx, pauseKey{}, true), gone), w.name)
			require.True(t, fired, w.name)
			require.NoError(t, <-deleted, "%s: the delete waited for the definition and then deleted the profile", w.name)
			require.Zero(t, profiles(id), w.name)
			require.Zero(t, naming(id), "%s: the definition went with its profile", w.name)
		}
	})

	// An update that restates the profile its definition is already on has nothing to lock, and
	// must therefore write nothing to the column: the id it read may name a profile another writer
	// has since moved the definition off, and that a delete has since removed. The schedule is
	// forced: the update reads the definition on P; another update moves it to Q and commits; P is
	// deleted; then the first update writes.
	t.Run("a restated profile is not written back", func(t *testing.T) {
		var definition, table, from, to string
		var fired bool
		var hookErr error
		move := func(kind string) error {
			target := dcgraphql.OptionalStringOf(to)
			var err error
			switch kind {
			case "command":
				_, err = api.UpdateCommandDefinition(ctx, definition, &CommandDefinitionUpdateRequest{DeviceProfileToken: target})
			case "metric":
				_, err = api.UpdateMetricDefinition(ctx, definition, &MetricDefinitionUpdateRequest{DeviceProfileToken: target})
			default:
				_, err = api.UpdateDetectionRule(ctx, definition, &DetectionRuleUpdateRequest{DeviceProfileToken: target})
			}
			return err
		}
		var kind string
		queries := api.RDB.Database.Callback().Query()
		// After the read and its preload of the profile, so the update holds the definition as it
		// was on P.
		require.NoError(t, queries.After("gorm:after_query").Register("test:dm_definition_restated", func(tx *gorm.DB) {
			if tx.Statement.Context.Value(pauseKey{}) == nil || fired || tx.Statement.Table != table {
				return
			}
			fired = true
			if hookErr = move(kind); hookErr != nil {
				return
			}
			var deleted bool
			if deleted, hookErr = api.DeleteDeviceProfile(ctx, from); hookErr == nil && !deleted {
				hookErr = errors.New("the profile was not deleted")
			}
		}))
		t.Cleanup(func() { _ = queries.Remove("test:dm_definition_restated") })
		for i, k := range []string{"command", "metric", "rule"} {
			kind, fired, hookErr = k, false, nil
			table = map[string]string{"command": "command_definitions", "metric": "metric_definitions", "rule": "detection_rules"}[k]
			from, to = fmt.Sprintf("restate-from-%d", i), fmt.Sprintf("restate-to-%d", i)
			fromID, toID := newProfile(from), newProfile(to)
			definition = fmt.Sprintf("restated-%s", k)
			restate := dcgraphql.OptionalStringOf(from)
			renamed := dcgraphql.OptionalStringOf("renamed")
			paused := context.WithValue(ctx, pauseKey{}, true)
			var err error
			switch k {
			case "command":
				_, err = api.CreateCommandDefinition(ctx, &CommandDefinitionCreateRequest{Token: definition, DeviceProfileToken: from, CommandKey: definition})
				require.NoError(t, err)
				_, err = api.UpdateCommandDefinition(paused, definition, &CommandDefinitionUpdateRequest{DeviceProfileToken: restate, Name: renamed})
			case "metric":
				_, err = api.CreateMetricDefinition(ctx, &MetricDefinitionCreateRequest{Token: definition, DeviceProfileToken: from, MetricKey: definition, DataType: string(MetricDouble)})
				require.NoError(t, err)
				_, err = api.UpdateMetricDefinition(paused, definition, &MetricDefinitionUpdateRequest{DeviceProfileToken: restate, Name: renamed})
			default:
				_, err = api.CreateDetectionRule(ctx, &DetectionRuleCreateRequest{Token: definition, DeviceProfileToken: from, Definition: `{}`})
				require.NoError(t, err)
				_, err = api.UpdateDetectionRule(paused, definition, &DetectionRuleUpdateRequest{DeviceProfileToken: restate, Name: renamed})
			}
			require.True(t, fired, k)
			require.NoError(t, hookErr, "%s: the definition was moved to %s and %s was deleted after the update read it", k, to, from)
			require.NoError(t, err, "%s: the restating update applies its other fields", k)
			require.Zero(t, profiles(fromID), k)
			require.Zero(t, naming(fromID), "%s: the restating update did not write the deleted profile back", k)
			var row struct {
				DeviceProfileId uint
				Name            sql.NullString
			}
			require.NoError(t, sys.Table(`"device-management".`+table).Select("device_profile_id", "name").
				Where("tenant_id = ? AND token = ?", tenant, definition).Take(&row).Error)
			require.Equal(t, toID, row.DeviceProfileId, "%s: the definition stays where the move put it", k)
			require.Equal(t, "renamed", row.Name.String, "%s: the update's own field was written", k)
		}
	})
}

// Settling a closure that is already settled counts again: a pod of the previous release may
// have put a type back on HTTP_PULL, and readiness then refuses the route, so settle must not
// answer that the closure is settled.
func TestClaimsV20DMRouteSettleAgreesWithReadinessPostgres(t *testing.T) {
	api, ctx, tenant, sys, _ := routeExclusionPG(t)
	_, err := api.CloseDeviceRoute(ctx, RouteHTTPPull, "ops", "retire")
	require.NoError(t, err)
	settled, err := api.SettleDeviceRoute(ctx, RouteHTTPPull)
	require.NoError(t, err)
	require.Equal(t, RouteClosed, settled.State)
	require.True(t, deviceRoutes(t, api, ctx)[RouteHTTPPull].Excluded)
	// As a pod of the previous release writes it: it does not read the record.
	require.NoError(t, sys.Exec(`INSERT INTO "device-management".device_types (tenant_id, token, command_channel, created_at, updated_at)
 VALUES (?, 'returned', ?, now(), now())`, tenant, CommandChannelHTTPPull).Error)
	require.False(t, deviceRoutes(t, api, ctx)[RouteHTTPPull].Excluded, "readiness refuses a route a type is back on")
	_, err = api.SettleDeviceRoute(ctx, RouteHTTPPull)
	var draining *RouteDrainingError
	require.ErrorAs(t, err, &draining, "a repeated settle agrees with readiness")
	require.Equal(t, int64(1), draining.Open)
	require.NoError(t, sys.Exec(`DELETE FROM "device-management".device_types WHERE tenant_id = ? AND token = 'returned'`, tenant).Error)
	settled, err = api.SettleDeviceRoute(ctx, RouteHTTPPull)
	require.NoError(t, err)
	require.Equal(t, RouteClosed, settled.State)
	require.True(t, deviceRoutes(t, api, ctx)[RouteHTTPPull].Excluded)
}

// Device-management checks its own closures before each renewal. Firmware updates are
// update-management's route, so they are not among them.
func TestReleaseCheckReadsTheDeviceClosuresPostgres(t *testing.T) {
	api, ctx, tenant, sys, _ := routeExclusionPG(t)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageAttributeObservation, nil)
	closeJournalAtCleanup(t, api.ControlJournal)
	open := func(want string) {
		t.Helper()
		err := api.CheckRelease(ctx)
		require.ErrorIs(t, err, controljournal.ErrOwnerProof)
		require.True(t, strings.HasSuffix(err.Error(), "not excluded: "+want), "%v", err)
	}
	open("DESIRED_CONFIGURATION HTTP_PULL MQTT5")
	routes := []string{RouteHTTPPull, RouteMQTT5, RouteDesiredConfiguration}
	for _, route := range routes {
		_, err := api.CloseDeviceRoute(ctx, route, "ops", "retire")
		require.NoError(t, err)
	}
	open("DESIRED_CONFIGURATION HTTP_PULL MQTT5")
	require.NoError(t, sys.Exec(`UPDATE "device-management".control_route_exclusions SET closing_at = closing_at - interval '1 hour' WHERE tenant_id = ?`, tenant).Error)
	for _, route := range routes {
		_, err := api.SettleDeviceRoute(ctx, route)
		require.NoError(t, err)
	}
	require.NoError(t, api.CheckRelease(ctx))
	// Two user-management pods renew at once, each one tenant at a time.
	const passes = 250
	started := time.Now()
	var pods sync.WaitGroup
	for range 2 {
		pods.Go(func() {
			for range passes {
				if err := api.CheckRelease(ctx); errors.Is(err, controljournal.ErrStoreUnavailable) {
					t.Errorf("a renewal waited out its budget: %v", err)
				}
			}
		})
	}
	pods.Wait()
	t.Logf("%s of the evidence connection per check", time.Since(started)/(2*passes))
	// A pod that ignores the record puts a type back on the route.
	require.NoError(t, sys.Exec(`INSERT INTO "device-management".device_types (tenant_id, token, command_channel, created_at, updated_at)
 VALUES (?, 'returned', ?, now(), now())`, tenant, CommandChannelHTTPPull).Error)
	open("HTTP_PULL")
	other := core.WithTenant(t.Context(), tenant+"-other")
	err := api.CheckRelease(other)
	require.True(t, strings.HasSuffix(err.Error(), "not excluded: DESIRED_CONFIGURATION HTTP_PULL MQTT5"), "%v", err)
}

// A closure becomes a part of the route manifest only once older logins cannot write past it, and
// only while it stands. PUBLISHERS_CLEAR is taken back by one unfinished publish.
func TestClaimsV20DMRouteComponentsPostgres(t *testing.T) {
	api, ctx, tenant, sys, _ := routeExclusionPG(t)
	closed := map[string]DeviceRouteExclusion{}
	for _, route := range []string{RouteHTTPPull, RouteDesiredConfiguration, RouteMQTT5} {
		_, err := api.CloseDeviceRoute(ctx, route, "ops", "retire")
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			row, err := api.SettleDeviceRoute(ctx, route)
			closed[route] = row
			return err == nil
		}, 2*mqtt5RouteDrainWait, 100*time.Millisecond, route)
	}
	parts := func(tx *gorm.DB, tenant string) []controljournal.RouteComponentEvidence {
		t.Helper()
		inc, err := controljournal.EvidenceIncarnation(tx, tenant, time.Now())
		require.NoError(t, err)
		out := controljournal.ReadinessEvidence{Tenant: tenant}
		require.NoError(t, deviceRouteEvidence(tx, &out, bindingOf(tenant, api.RDB.EvidencePlacementOf(ctx), inc)))
		return out.RouteComponents
	}
	require.Empty(t, parts(sys, tenant), "an older login can still write past the closure")

	// The raise and everything read under it are rolled back.
	tx := sys.Begin()
	defer tx.Rollback()
	require.NoError(t, tx.Exec(`INSERT INTO "device-management".control_writer_generations (role_name, principal, protocol)
 SELECT rolname, oid, ? FROM pg_roles WHERE rolname = session_user`, controljournal.WriterProtocol).Error)
	require.NoError(t, tx.Exec(`LOCK TABLE "device-management".control_writer_admission IN ACCESS EXCLUSIVE MODE`).Error)
	writeradmission.Raise(t, tx, func(sp *gorm.DB) error {
		return sp.Exec(`UPDATE "device-management".control_writer_admission SET minimum_protocol = 2 WHERE singleton`).Error
	})
	require.Empty(t, parts(tx, tenant), "a floor below this protocol")
	require.NoError(t, tx.Exec(`UPDATE "device-management".control_writer_admission SET minimum_protocol = ? WHERE singleton`, controljournal.WriterProtocol).Error)
	var admission int64
	require.NoError(t, tx.Raw(`SELECT generation FROM "device-management".control_writer_admission`).Scan(&admission).Error)
	require.Positive(t, admission)
	part := func(route, name string) controljournal.RouteComponentEvidence {
		return controljournal.RouteComponentEvidence{Route: route, Part: name, Generation: closed[route].Generation,
			Digest: closed[route].EvidenceDigest, AdmissionGeneration: admission}
	}
	want := []controljournal.RouteComponentEvidence{
		part(RouteHTTPPull, "TYPES_CLOSED"), part(RouteDesiredConfiguration, "CLOSED"),
		part(RouteDesiredConfiguration, "PUBLISHERS_CLEAR"), part(RouteMQTT5, "LEASE_CLOSED"),
	}
	require.ElementsMatch(t, want, parts(tx, tenant))
	require.Empty(t, parts(tx, tenant+"-peer"), "another tenant's closures are not this one's")

	require.NoError(t, tx.Exec(`INSERT INTO `+desiredObligationTable+`
 (tenant_id, route, attempt_id, boot_id, placement_group, placement_epoch, erasure_epoch, device_token, revision, digest)
 VALUES (?, ?, 'late', 'old-pod', 0, 0, 0, 'unit', 1, ?)`, tenant, RouteDesiredConfiguration,
		"sha256:"+strings.Repeat("a", 64)).Error)
	require.ElementsMatch(t, slices.Concat(want[:2], want[3:]), parts(tx, tenant))
}
