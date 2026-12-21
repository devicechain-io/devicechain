// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type routeTestPublisher struct {
	sent   chan string
	inside chan struct{}
	pause  chan struct{}
}

func (p *routeTestPublisher) PublishDesiredConfiguration(_ context.Context, token string, _ *DeviceConfigurationRevision) {
	if p.pause != nil {
		close(p.inside)
		<-p.pause
	}
	p.sent <- token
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

	for _, route := range []string{RouteOTA, RouteMQTT5, "MARK_COMMAND_SENT"} {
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

	// LWM2M and SPARKPLUG: a key that opens the closed route is refused, on create and update.
	profile := &DeviceProfile{}
	profile.Token = "route-profile"
	require.NoError(t, api.RDB.DB(ctx).Create(profile).Error)
	define := func(token, key string) error {
		_, err := api.CreateCommandDefinition(ctx, &CommandDefinitionCreateRequest{Token: token, DeviceProfileToken: profile.Token, CommandKey: key})
		return err
	}
	_, err = api.CloseDeviceRoute(ctx, RouteLwM2M, "ops", "retire LwM2M")
	require.NoError(t, err)
	require.ErrorIs(t, define("lw", "lwm2m.reboot"), ErrDeviceRouteExcluded)
	require.NoError(t, define("drive", "drive"))
	rekey := func(key string) error {
		_, err := api.UpdateCommandDefinition(ctx, "drive", &CommandDefinitionUpdateRequest{CommandKey: dcgraphql.OptionalStringOf(key)})
		return err
	}
	require.ErrorIs(t, rekey("lwm2m.reboot"), ErrDeviceRouteExcluded)
	require.NoError(t, rekey("sparkplug.rebirth"), "SPARKPLUG is still open")
	_, err = api.CloseDeviceRoute(ctx, RouteSparkplug, "ops", "retire Sparkplug")
	require.NoError(t, err)
	require.ErrorIs(t, define("sp", "sparkplug.reboot"), ErrDeviceRouteExcluded)
	_, err = api.SettleDeviceRoute(ctx, RouteSparkplug)
	require.ErrorAs(t, err, &draining)
	require.NoError(t, rekey("drive"))
	for _, route := range []string{RouteLwM2M, RouteSparkplug} {
		_, err = api.SettleDeviceRoute(ctx, route)
		require.NoError(t, err, route)
	}

	// LORAWAN: any integration can carry a downlink.
	_, err = api.CloseDeviceRoute(ctx, RouteLoRaWAN, "ops", "retire LoRaWAN downlinks")
	require.NoError(t, err)
	_, err = api.CreateIntegration(ctx, &IntegrationCreateRequest{Token: "chirp", Type: string(IntegrationChirpStackV4), Enabled: true, DeviceTypeTokens: []string{"sensor"}})
	require.ErrorIs(t, err, ErrDeviceRouteExcluded)
	_, err = api.SettleDeviceRoute(ctx, RouteLoRaWAN)
	require.NoError(t, err)

	// DESIRED_CONFIGURATION: a closed route publishes nothing, and has nothing to count.
	require.NoError(t, api.sendDesiredConfiguration(ctx, "d-arid", &DeviceConfigurationRevision{Revision: 1}))
	require.Equal(t, "d-arid", <-publisher.sent)
	_, err = api.CloseDeviceRoute(ctx, RouteDesiredConfiguration, "ops", "retire desired delivery")
	require.NoError(t, err)
	require.ErrorIs(t, api.sendDesiredConfiguration(ctx, "d-arid", &DeviceConfigurationRevision{Revision: 1}), ErrDeviceRouteExcluded)
	require.NoError(t, api.sendDesiredConfiguration(peer, "d-peer", &DeviceConfigurationRevision{Revision: 1}))
	require.Equal(t, "d-peer", <-publisher.sent, "another tenant's delivery is not fenced")
	require.False(t, deviceRoutes(t, api, ctx)[RouteDesiredConfiguration].Excluded)
	_, err = api.SettleDeviceRoute(ctx, RouteDesiredConfiguration)
	require.NoError(t, err)
	got := deviceRoutes(t, api, ctx)
	for _, route := range []string{RouteHTTPPull, RouteLwM2M, RouteSparkplug, RouteLoRaWAN, RouteDesiredConfiguration} {
		require.Equal(t, excludedOnly(route), got[route], route)
	}
	require.False(t, got[RouteOTA].Excluded)
	require.False(t, got[RouteMQTT5].Excluded)
	require.Empty(t, publisher.sent, "a refused delivery sent nothing")

	// The served readiness passes the same binding.
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageAttributeObservation, nil)
	served, err := api.ControlReadiness(ctx, tenant)
	require.NoError(t, err)
	excluded := map[string]bool{}
	for _, r := range served.Routes {
		excluded[r.Route] = r.Excluded
	}
	require.True(t, excluded[RouteHTTPPull] && excluded[RouteDesiredConfiguration] && excluded[RouteLoRaWAN], "%+v", served.Routes)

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
	reopened, err := api.ReopenDeviceRoute(ctx, RouteHTTPPull, "ops", "restore")
	require.NoError(t, err)
	require.Equal(t, RouteOpen, reopened.State)
	require.False(t, deviceRoutes(t, api, ctx)[RouteHTTPPull].Excluded)
	require.NoError(t, pullType(api, ctx, "pull-3"), "a reopened route opens again")
	closing, err = api.CloseDeviceRoute(ctx, RouteHTTPPull, "ops", "retire again")
	require.NoError(t, err)
	require.EqualValues(t, 2, closing.Generation, "a new closure is a new generation")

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
	go func() { sent <- api.sendDesiredConfiguration(ctx, "d-arid", &DeviceConfigurationRevision{Revision: 1}) }()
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
	api, ctx, _, sys, publisher := routeExclusionPG(t)
	maintenance := sys.Begin()
	defer maintenance.Rollback()
	require.NoError(t, maintenance.Exec(`LOCK TABLE "device-management".control_route_exclusions IN ACCESS EXCLUSIVE MODE`).Error)
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	enableRouteExclusion(t, false)
	_, err := api.CloseDeviceRoute(ctx, RouteHTTPPull, "ops", "retire")
	require.ErrorIs(t, err, ErrDeviceRouteClosureUnavailable, "a closure never exists without its fence")
	require.NoError(t, pullType(api, bounded, "dormant-pull"), "a dormant write does not wait on the route's table")
	require.NoError(t, api.sendDesiredConfiguration(bounded, "d-arid", &DeviceConfigurationRevision{Revision: 1}))
	require.Equal(t, "d-arid", <-publisher.sent)
	_, err = api.CreateIntegration(bounded, &IntegrationCreateRequest{Token: "dormant", Type: string(IntegrationChirpStackV4), Enabled: true, DeviceTypeTokens: []string{"sensor"}})
	require.NoError(t, err)

	enableRouteExclusion(t, true)
	require.ErrorIs(t, pullType(api, bounded, "engaged-pull"), ErrDeviceRouteBusy, "the control: the engaged fence reads the table, and its own bound ends the wait before the context does")
	require.ErrorIs(t, api.sendDesiredConfiguration(bounded, "d-arid", &DeviceConfigurationRevision{Revision: 1}), ErrDeviceRouteBusy)
	require.Empty(t, publisher.sent)
}
