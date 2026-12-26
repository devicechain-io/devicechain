// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-microservice/test/writeradmission"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func routeExclusionApi(t *testing.T, database string) (*Api, context.Context, *gorm.DB) {
	t.Helper()
	api := newPostgresApiOn(t, database)
	enableRouteExclusion(t, true)
	ctx := core.WithTenant(t.Context(), "acme")
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, sys.Exec(`TRUNCATE control_route_exclusions, control_http_pull_exclusions, control_activation_identities, control_activation_releases,
 control_activation_stages, control_delivery_holds, control_admission_policies, purged_tenants`).Error)
	return api, ctx, sys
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

// waitForWaiterUnlessReturned waits until a session waits on a lock, and fails at once if the
// operation that should be waiting has returned instead.
func waitForWaiterUnlessReturned(t *testing.T, db *gorm.DB, returned <-chan error, what string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case err := <-returned:
			t.Fatalf("%s returned early instead of waiting: %v", what, err)
		default:
		}
		var waiting int64
		require.NoError(t, db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting).Error)
		if waiting >= 1 {
			return
		}
		require.True(t, time.Now().Before(deadline), "%s never waited", what)
		time.Sleep(10 * time.Millisecond)
	}
}

// routeEvidence reads the two command routes as the readiness snapshot does.
func routeEvidence(t *testing.T, api *Api, ctx context.Context) map[string]controljournal.RouteEvidence {
	t.Helper()
	tenant, _ := core.TenantFromContext(ctx)
	out := controljournal.ReadinessEvidence{Tenant: tenant}
	require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		inc, err := controljournal.EvidenceIncarnation(tx, tenant, time.Now())
		if err != nil {
			return err
		}
		return commandRouteEvidence(tx, &out, dispatchEpoch(tenant, api.RDB.EvidencePlacementOf(ctx), inc))
	}))
	got := map[string]controljournal.RouteEvidence{}
	for _, r := range out.Routes {
		got[r.Route] = r
	}
	return got
}

func routeCommand(t *testing.T, api *Api, ctx context.Context, token string) *Command {
	t.Helper()
	return pgCommand(t, api, ctx, token, "pump-"+token, CommandQueued, time.Time{}, time.Time{}, "")
}

func commandStatus(t *testing.T, sys *gorm.DB, token string) string {
	t.Helper()
	var cmd Command
	require.NoError(t, sys.Where("token = ?", token).Take(&cmd).Error)
	return cmd.Status
}

// A closed route refuses its legacy claim for that tenant only, and readiness counts it
// excluded only once it is CLOSED with a matching digest under the tenant's current binding.
func TestClaimsV20CDRouteExclusionPostgres(t *testing.T) {
	api, ctx, sys := routeExclusionApi(t, "dcclaimsroute")
	for range 2 {
		require.NoError(t, NewControlRouteExclusionSchema().Migrate(sys))
	}
	tx := sys.Begin()
	require.NoError(t, tx.Exec(`ALTER TABLE "command-delivery".control_route_exclusions DROP CONSTRAINT control_route_exclusion_closed`).Error)
	require.Error(t, CheckControlRouteExclusions(tx), "a changed catalog is not this migration's table")
	require.NoError(t, tx.Rollback().Error)
	// A row missing what its state attests is refused by the table, not only by readiness.
	for _, malformed := range []string{
		`INSERT INTO "command-delivery".control_route_exclusions (tenant_id, route, state, generation, placement_group, placement_epoch, erasure_epoch, closing_at, evidence_digest, actor, reason)
 VALUES ('bad', 'MARK_COMMAND_SENT', 'CLOSED', 1, 0, 0, 0, now(), sha256('x'), 'ops', 'bad')`,
		`INSERT INTO "command-delivery".control_route_exclusions (tenant_id, route, state, generation, placement_group, placement_epoch, erasure_epoch, closing_at, closed_at, actor, reason)
 VALUES ('bad', 'MARK_COMMAND_SENT', 'CLOSED', 1, 0, 0, 0, now(), now(), 'ops', 'bad')`,
		`INSERT INTO "command-delivery".control_route_exclusions (tenant_id, route, state, generation, placement_group, placement_epoch, erasure_epoch, closing_at, actor, reason)
 VALUES ('bad', 'MARK_COMMAND_SENT', 'OPEN', 1, 0, 0, 0, now(), 'ops', 'bad')`,
	} {
		require.Error(t, sys.Exec(malformed).Error, malformed)
	}
	require.NoError(t, sys.Exec(`INSERT INTO "command-delivery".control_route_exclusions (tenant_id, route, state, generation, placement_group, placement_epoch, erasure_epoch, closing_at, closed_at, evidence_digest, actor, reason)
 VALUES ('bad', 'MARK_COMMAND_SENT', 'CLOSED', 1, 0, 0, 0, now(), now(), sha256('x'), 'ops', 'well formed')`).Error, "the control: a complete row is accepted")
	require.NoError(t, sys.Exec(`DELETE FROM "command-delivery".control_route_exclusions WHERE tenant_id = 'bad'`).Error)

	peer := core.WithTenant(t.Context(), "peer")
	routeCommand(t, api, ctx, "a1")
	routeCommand(t, api, ctx, "a2")
	routeCommand(t, api, peer, "p1")
	nonce, won, err := api.MarkSentByToken(ctx, "a1")
	require.NoError(t, err)
	require.True(t, won, "control: the route is open")

	for _, bad := range []struct{ route, actor, reason string }{
		{"HTTP_PUSH", "ops", "retire"}, {RouteMarkCommandSent, " ", "retire"}, {RouteMarkCommandSent, "ops", ""},
	} {
		_, err := api.CloseCommandRoute(ctx, bad.route, bad.actor, bad.reason)
		require.ErrorIs(t, err, errControlDeferred, "%+v", bad)
	}
	_, err = api.CloseCommandRoute(core.WithSystemContext(ctx), RouteMarkCommandSent, "ops", "retire")
	require.ErrorIs(t, err, errControlDeferred, "a closure names its tenant")

	closing, err := api.CloseCommandRoute(ctx, RouteMarkCommandSent, "ops", "retire the LwM2M consumer")
	require.NoError(t, err)
	require.Equal(t, RouteClosing, closing.State)
	require.EqualValues(t, 1, closing.Generation)
	again, err := api.CloseCommandRoute(ctx, RouteMarkCommandSent, "someone", "else")
	require.NoError(t, err)
	require.True(t, closing.ClosingAt.Equal(again.ClosingAt), "a repeated close keeps the first record")

	_, won, err = api.MarkSentByToken(ctx, "a2")
	require.ErrorIs(t, err, ErrCommandRouteExcluded)
	require.False(t, won)
	require.Equal(t, CommandQueued.String(), commandStatus(t, sys, "a2"), "a refused claim takes nothing")
	_, won, err = api.MarkSentByToken(peer, "p1")
	require.NoError(t, err)
	require.True(t, won, "another tenant's route stays open")

	// The other route is still open, and closes on its own record.
	next, won, err := api.ConfirmDispatch(ctx, "a1", nonce)
	require.NoError(t, err)
	require.True(t, won)
	_, err = api.CloseCommandRoute(ctx, RouteConfirmCommandDispatch, "ops", "retire")
	require.NoError(t, err)
	_, won, err = api.ConfirmDispatch(ctx, "a1", next)
	require.ErrorIs(t, err, ErrCommandRouteExcluded)
	require.False(t, won)
	require.Equal(t, CommandSent.String(), commandStatus(t, sys, "a1"), "a refused confirm leaves the row for the stranded pass")

	// CLOSING is no evidence, and a SENT command keeps the closure open.
	require.False(t, routeEvidence(t, api, ctx)[RouteMarkCommandSent].Excluded)
	_, err = api.SettleCommandRoute(ctx, RouteMarkCommandSent)
	var draining *RouteDrainingError
	require.ErrorAs(t, err, &draining)
	require.EqualValues(t, 1, draining.Sent)
	require.NoError(t, sys.Model(&Command{}).Where("token = ?", "a1").Updates(map[string]any{"status": CommandSuccessful.String(), "outcome": OutcomeSucceeded.String()}).Error)
	closed, err := api.SettleCommandRoute(ctx, RouteMarkCommandSent)
	require.NoError(t, err)
	require.Equal(t, RouteClosed, closed.State)
	require.Len(t, closed.EvidenceDigest, 32)
	got := routeEvidence(t, api, ctx)
	require.Equal(t, controljournal.RouteEvidence{Route: RouteMarkCommandSent, Excluded: true}, got[RouteMarkCommandSent])
	require.False(t, got[RouteConfirmCommandDispatch].Excluded, "CONFIRM is still CLOSING")

	// A record whose digest does not match what it says is not evidence.
	require.NoError(t, sys.Model(&CommandRouteExclusion{}).Where("tenant_id = ? AND route = ?", "acme", RouteMarkCommandSent).
		Update("generation", 7).Error)
	require.False(t, routeEvidence(t, api, ctx)[RouteMarkCommandSent].Excluded)
	require.NoError(t, sys.Model(&CommandRouteExclusion{}).Where("tenant_id = ? AND route = ?", "acme", RouteMarkCommandSent).
		Update("generation", 1).Error)
	require.True(t, routeEvidence(t, api, ctx)[RouteMarkCommandSent].Excluded)
	// Settle does not report such a record as settled; close restarts it, CLOSING, at a new
	// generation, and it settles again.
	require.NoError(t, sys.Exec(`UPDATE "command-delivery".control_route_exclusions SET closing_at = closing_at - interval '1 second' WHERE tenant_id = 'acme' AND route = ?`, RouteMarkCommandSent).Error)
	_, err = api.SettleCommandRoute(ctx, RouteMarkCommandSent)
	require.ErrorIs(t, err, ErrCommandRouteEvidenceInvalid)
	recovered, err := api.CloseCommandRoute(ctx, RouteMarkCommandSent, "ops", "repair")
	require.NoError(t, err)
	require.Equal(t, RouteClosing, recovered.State)
	require.EqualValues(t, 2, recovered.Generation)
	_, won, err = api.MarkSentByToken(ctx, "a2")
	require.ErrorIs(t, err, ErrCommandRouteExcluded, "the refusal holds through the repair")
	recovered, err = api.SettleCommandRoute(ctx, RouteMarkCommandSent)
	require.NoError(t, err)
	require.Equal(t, RouteClosed, recovered.State)
	require.True(t, routeEvidence(t, api, ctx)[RouteMarkCommandSent].Excluded)

	// Nothing reopens the route while an activation could rely on it.
	for _, fence := range []string{
		`INSERT INTO control_activation_stages (tenant_id, prepared_epoch, prepared_revision) VALUES ('acme', 2, 2)`,
		`INSERT INTO control_delivery_holds VALUES ('acme', 1, 1, sha256('binding'), NULL)`,
		`INSERT INTO control_admission_policies (tenant_id, requested, effective, revision, activation_epoch) VALUES ('acme', 'ENFORCE', 'ENFORCE', 2, 2)`,
		`INSERT INTO control_activation_identities (tenant_id, incarnation, placement_group, placement_epoch, erasure_epoch,
 epoch, revision, request_id, target, binding_hash, state, prepared_at) VALUES ('acme', 1, 0, 0, 0, 2, 2, 'open', 'SHADOW', sha256('b'), 'PREPARED', now())`,
	} {
		require.NoError(t, sys.Exec(fence).Error)
		_, err := api.ReopenCommandRoute(ctx, RouteMarkCommandSent, "ops", "restore")
		require.ErrorIs(t, err, ErrCommandRouteFenced, fence)
		require.NoError(t, sys.Exec(`TRUNCATE control_activation_stages, control_delivery_holds, control_admission_policies, control_activation_identities`).Error)
	}
	// A hold already returned is kept as history and fences nothing, as at the delivery gate.
	require.NoError(t, sys.Exec(`INSERT INTO control_delivery_holds VALUES ('acme', 1, 1, sha256('binding'), 2)`).Error)
	reopened, err := api.ReopenCommandRoute(ctx, RouteMarkCommandSent, "ops", "restore")
	require.NoError(t, err)
	require.Equal(t, RouteOpen, reopened.State)
	require.False(t, routeEvidence(t, api, ctx)[RouteMarkCommandSent].Excluded)
	_, won, err = api.MarkSentByToken(ctx, "a2")
	require.NoError(t, err)
	require.True(t, won, "a reopened route claims again")
	closing, err = api.CloseCommandRoute(ctx, RouteMarkCommandSent, "ops", "retire again")
	require.NoError(t, err)
	require.EqualValues(t, 3, closing.Generation, "a new closure is a new generation")

	// A purge erases the record with the tenant. A record surviving from before the
	// purge would no longer match the binding, and would not count.
	require.NoError(t, sys.Model(&Command{}).Where("tenant_id = ?", "acme").Updates(map[string]any{"status": CommandSuccessful.String(), "outcome": OutcomeSucceeded.String()}).Error)
	_, err = api.SettleCommandRoute(ctx, RouteMarkCommandSent)
	require.NoError(t, err)
	var survivor CommandRouteExclusion
	require.NoError(t, sys.Where("tenant_id = ? AND route = ?", "acme", RouteMarkCommandSent).Take(&survivor).Error)
	plan, err := tenantpurge.Classify(core.WithSystemContext(ctx), sys)
	require.NoError(t, err)
	now := time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(core.WithSystemContext(ctx), sys, plan, "acme", now, now, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(core.WithSystemContext(ctx), sys, plan, "acme", now, nil)
	require.NoError(t, err)
	require.NoError(t, tenantpurge.LiftFence(core.WithSystemContext(ctx), sys, plan, "acme", now, nil))
	var left int64
	require.NoError(t, sys.Model(&CommandRouteExclusion{}).Where("tenant_id = ?", "acme").Count(&left).Error)
	require.Zero(t, left, "the purge sweeps the record")
	require.NoError(t, sys.Create(&survivor).Error)
	require.False(t, routeEvidence(t, api, ctx)[RouteMarkCommandSent].Excluded, "a record from an earlier incarnation is no evidence")
	_, err = api.SettleCommandRoute(ctx, RouteMarkCommandSent)
	require.ErrorIs(t, err, errControlDeferred)
	restarted, err := api.CloseCommandRoute(ctx, RouteMarkCommandSent, "ops", "new incarnation")
	require.NoError(t, err)
	require.Equal(t, RouteClosing, restarted.State, "the refusal restarts, it does not lapse")
	require.EqualValues(t, 4, restarted.Generation)
	require.Equal(t, now.UnixMicro(), restarted.ErasureEpoch)
}

// A claim that took the route's lock before the closure committed finishes first, and the
// closure counts it. A claim after the closure is refused. Without the exclusive lock the
// closure would return while the claim was still about to commit SENT.
func TestClaimsV20CDRouteClosureWaitsForClaimPostgres(t *testing.T) {
	api, ctx, sys := routeExclusionApi(t, "dcclaimsrouterace")
	routeCommand(t, api, ctx, "r1")
	routeCommand(t, api, ctx, "r2")
	type pauseKey struct{}
	entered, release := make(chan struct{}), make(chan struct{})
	require.NoError(t, api.RDB.Database.Callback().Update().Before("gorm:update").Register("test:route_pause", func(tx *gorm.DB) {
		if tx.Statement.Context.Value(pauseKey{}) != nil && tx.Statement.Table == "commands" {
			close(entered)
			<-release
		}
	}))
	claimed := make(chan error, 1)
	go func() {
		_, won, err := api.MarkSentByToken(context.WithValue(ctx, pauseKey{}, true), "r1")
		if err == nil && !won {
			err = errors.New("the paused claim lost")
		}
		claimed <- err
	}()
	<-entered
	closed := make(chan error, 1)
	go func() {
		_, err := api.CloseCommandRoute(ctx, RouteMarkCommandSent, "ops", "retire")
		closed <- err
	}()
	waitForWaiterUnlessReturned(t, sys, closed, "the closure, while a claim held the route,")
	close(release)
	require.NoError(t, <-claimed)
	require.NoError(t, <-closed)
	require.Equal(t, CommandSent.String(), commandStatus(t, sys, "r1"))
	_, err := api.SettleCommandRoute(ctx, RouteMarkCommandSent)
	var draining *RouteDrainingError
	require.ErrorAs(t, err, &draining, "the claim that finished first must be counted")
	_, _, err = api.MarkSentByToken(ctx, "r2")
	require.ErrorIs(t, err, ErrCommandRouteExcluded)
}

// A claim that starts while a closure holds the route's lock must read the record only
// after it gets the lock. Read before the lock (or in the same statement, whose snapshot
// predates the wait), it sees the route open and commits SENT after the closure returned.
func TestClaimsV20CDRouteClaimReadsAfterTheLockPostgres(t *testing.T) {
	api, ctx, sys := routeExclusionApi(t, "dcclaimsrouteorder")
	routeCommand(t, api, ctx, "o1")
	type pauseKey struct{}
	entered, release := make(chan struct{}), make(chan struct{})
	require.NoError(t, api.RDB.Database.Callback().Create().Before("gorm:create").Register("test:route_close_pause", func(tx *gorm.DB) {
		if tx.Statement.Context.Value(pauseKey{}) != nil && tx.Statement.Table == "control_route_exclusions" {
			close(entered)
			<-release
		}
	}))
	closed := make(chan error, 1)
	go func() {
		_, err := api.CloseCommandRoute(context.WithValue(ctx, pauseKey{}, true), RouteMarkCommandSent, "ops", "retire")
		closed <- err
	}()
	<-entered
	claimed := make(chan error, 1)
	go func() {
		_, won, err := api.MarkSentByToken(ctx, "o1")
		if err == nil && won {
			err = errors.New("the claim won after the closure")
		}
		claimed <- err
	}()
	waitForLockWaiters(t, sys, 1)
	close(release)
	require.NoError(t, <-closed)
	require.ErrorIs(t, <-claimed, ErrCommandRouteExcluded)
	require.Equal(t, CommandQueued.String(), commandStatus(t, sys, "o1"))
	_, err := api.SettleCommandRoute(ctx, RouteMarkCommandSent)
	require.NoError(t, err, "nothing was taken, so the closure settles at once")
}

// With enforcement off, a legacy claim does not touch the route's table at all: it succeeds
// while maintenance holds ACCESS EXCLUSIVE on it, and no closure can be written. The same
// lock with the fence engaged refuses the claim within its bound, with a clear error.
func TestClaimsV20CDRouteFenceDormantPostgres(t *testing.T) {
	api, ctx, sys := routeExclusionApi(t, "dcclaimsroutedormant")
	routeCommand(t, api, ctx, "d1")
	routeCommand(t, api, ctx, "d2")
	maintenance := sys.Begin()
	defer maintenance.Rollback()
	require.NoError(t, maintenance.Exec(`LOCK TABLE "command-delivery".control_route_exclusions IN ACCESS EXCLUSIVE MODE`).Error)

	enableRouteExclusion(t, false)
	_, err := api.CloseCommandRoute(ctx, RouteMarkCommandSent, "ops", "retire")
	require.ErrorIs(t, err, ErrCommandRouteClosureUnavailable, "a closure never exists without its fence")
	claimCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, won, err := api.MarkSentByToken(claimCtx, "d1")
	require.NoError(t, err, "a dormant claim does not wait on the route's table")
	require.True(t, won)

	// Settle and reopen are refused before they look at the table, as close is: an off
	// build must not finish or lift a closure its claims do not honour.
	_, err = api.SettleCommandRoute(claimCtx, RouteMarkCommandSent)
	require.ErrorIs(t, err, ErrCommandRouteClosureUnavailable)
	_, err = api.ReopenCommandRoute(claimCtx, RouteMarkCommandSent, "ops", "back")
	require.ErrorIs(t, err, ErrCommandRouteClosureUnavailable)

	enableRouteExclusion(t, true)
	_, won, err = api.MarkSentByToken(claimCtx, "d2")
	require.ErrorIs(t, err, ErrCommandRouteBusy, "the control: the engaged fence reads the table, and its own bound ends the wait before the context does")
	require.False(t, won)
	require.Equal(t, CommandQueued.String(), commandStatus(t, sys, "d2"))
}

// The fenced claim on the path an enforcing build takes: the activation check is on and the
// database defaults to REPEATABLE READ, so the claim's transaction is opened READ COMMITTED by
// the activation read, not by the fence. The fence narrows lock_timeout for its own statements
// only: the claim's UPDATE runs under the session's own setting, and so does the session's
// next transaction after the fence refused one.
func TestClaimsV20CDRouteFenceUnderActivationPostgres(t *testing.T) {
	api, ctx, sys := routeExclusionApi(t, "dcclaimsroutestrict")
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionContinue
	}
	require.NotNil(t, api.activationTx(api.RDB.DB(ctx)), "the claim must take the activation path")
	routeCommand(t, api, ctx, "s1")
	routeCommand(t, api, ctx, "s2")
	for name, value := range map[string]string{"default_transaction_isolation": "repeatable read", "lock_timeout": "7s"} {
		require.NoError(t, sys.Exec(`DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET `+name+` = %L', current_database(), '`+value+`'); END $$`).Error)
	}
	t.Cleanup(func() {
		reset := sys.WithContext(core.WithSystemContext(context.Background()))
		for _, name := range []string{"default_transaction_isolation", "lock_timeout"} {
			_ = reset.Exec(fmt.Sprintf(`DO $$ BEGIN EXECUTE format('ALTER DATABASE %%I RESET %s', current_database()); END $$`, name)).Error
		}
	})
	pool, err := sys.DB()
	require.NoError(t, err)
	pool.SetMaxIdleConns(0) // reconnect so the new defaults apply
	pool.SetMaxIdleConns(10)
	// Two connections: maintenance holds one below, so the claim and the read after it
	// share the other.
	pool.SetMaxOpenConns(2)
	t.Cleanup(func() { pool.SetMaxOpenConns(0) })
	var level, timeout string
	require.NoError(t, sys.Raw("SELECT current_setting('transaction_isolation'), current_setting('lock_timeout')").Row().Scan(&level, &timeout))
	require.Equal(t, "repeatable read", level)
	require.Equal(t, "7s", timeout)

	type inside struct{ level, timeout string }
	seen := make(chan inside, 4)
	require.NoError(t, api.RDB.Database.Callback().Update().Before("gorm:update").Register("test:route_strict_settings", func(tx *gorm.DB) {
		if tx.Statement.Table != "commands" {
			return
		}
		var got inside
		if err := tx.Statement.ConnPool.QueryRowContext(tx.Statement.Context,
			"SELECT current_setting('transaction_isolation'), current_setting('lock_timeout')").Scan(&got.level, &got.timeout); err != nil {
			got.level = err.Error()
		}
		seen <- got
	}))
	t.Cleanup(func() { _ = api.RDB.Database.Callback().Update().Remove("test:route_strict_settings") })

	_, won, err := api.MarkSentByToken(ctx, "s1")
	require.NoError(t, err)
	require.True(t, won)
	require.Equal(t, inside{"read committed", "7s"}, <-seen, "the claim's UPDATE runs read committed under the session's own lock_timeout")

	maintenance := sys.Begin()
	defer maintenance.Rollback()
	require.NoError(t, maintenance.Exec(`LOCK TABLE "command-delivery".control_route_exclusions IN ACCESS EXCLUSIVE MODE`).Error)
	_, won, err = api.MarkSentByToken(ctx, "s2")
	require.ErrorIs(t, err, ErrCommandRouteBusy)
	require.False(t, won)
	require.Empty(t, seen, "a refused claim writes nothing")
	require.NoError(t, sys.Raw("SELECT current_setting('lock_timeout')").Row().Scan(&timeout))
	require.Equal(t, "7s", timeout, "the session that took the refusal keeps its own lock_timeout")
	require.NoError(t, maintenance.Rollback().Error)
	require.Equal(t, CommandQueued.String(), commandStatus(t, sys, "s2"))
}

// Command-delivery checks its own closures before each renewal, any number in a row. This build
// cannot prove an adapter clear, so those three stay open.
func TestReleaseCheckReadsTheCommandClosuresPostgres(t *testing.T) {
	api, ctx, sys := routeExclusionApi(t, "dcclaimsrelease")
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	closeJournalAtCleanup(t, api.ControlJournal)
	open := func(ctx context.Context, want string) {
		t.Helper()
		err := api.CheckRelease(ctx)
		require.ErrorIs(t, err, controljournal.ErrOwnerProof)
		require.True(t, strings.HasSuffix(err.Error(), "not excluded: "+want), "%v", err)
	}
	const all = "CONFIRM_COMMAND_DISPATCH HTTP_PULL LORAWAN LWM2M MARK_COMMAND_SENT SPARKPLUG"
	open(ctx, all)
	routes := []string{RouteMarkCommandSent, RouteConfirmCommandDispatch, RouteHTTPPull}
	for _, route := range routes {
		_, err := api.CloseCommandRoute(ctx, route, "ops", "retire")
		require.NoError(t, err)
	}
	open(ctx, all)
	for _, route := range routes {
		_, err := api.SettleCommandRoute(ctx, route)
		require.NoError(t, err)
	}
	open(ctx, "LORAWAN LWM2M SPARKPLUG")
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
	open(core.WithTenant(t.Context(), "other"), all)
	_, err := api.ReopenCommandRoute(ctx, RouteConfirmCommandDispatch, "ops", "return")
	require.NoError(t, err)
	open(ctx, "CONFIRM_COMMAND_DISPATCH LORAWAN LWM2M SPARKPLUG")
	// A table the closures live in is inspected with the guard, at most a second behind.
	const rename = `ALTER TABLE "command-delivery".control_route_exclusions RENAME CONSTRAINT %s TO %s`
	require.NoError(t, sys.Exec(fmt.Sprintf(rename, "control_route_exclusion_closed", "changed")).Error)
	defer func() {
		require.NoError(t, sys.Exec(fmt.Sprintf(rename, "changed", "control_route_exclusion_closed")).Error)
	}()
	require.Eventually(t, func() bool {
		err := api.CheckRelease(ctx)
		return err != nil && strings.HasSuffix(err.Error(), "guard INCORRECT")
	}, 5*time.Second, 100*time.Millisecond)
}

// The store reports each part it can prove, and one closure proves both HTTP pull parts.
func TestClaimsV20CDRouteComponentsPostgres(t *testing.T) {
	api, ctx, sys := historyPostgres(t, "dcclaimscomponents")
	key := historyKey(t, api, ctx)
	require.NoError(t, initializeCleanHistory(api.RDB.DB(ctx), key))
	closed := map[string]CommandRouteExclusion{}
	for _, route := range []string{RouteMarkCommandSent, RouteConfirmCommandDispatch, RouteHTTPPull} {
		_, err := api.CloseCommandRoute(ctx, route, "ops", "retire")
		require.NoError(t, err)
		closed[route], err = api.SettleCommandRoute(ctx, route)
		require.NoError(t, err)
	}
	parts := func(tx *gorm.DB) []controljournal.RouteComponentEvidence {
		t.Helper()
		out := adapterEvidence(key, true)
		require.NoError(t, commandRouteEvidence(tx, &out, key))
		return out.RouteComponents
	}
	require.Empty(t, parts(sys), "an older login can still write past the closure")

	tx := sys.Begin()
	defer tx.Rollback()
	require.NoError(t, tx.Exec(`INSERT INTO "command-delivery".control_writer_generations (role_name, principal, protocol)
 SELECT rolname, oid, ? FROM pg_roles WHERE rolname = session_user`, controljournal.WriterProtocol).Error)
	require.NoError(t, tx.Exec(`LOCK TABLE "command-delivery".control_writer_admission IN ACCESS EXCLUSIVE MODE`).Error)
	writeradmission.Raise(t, tx, func(sp *gorm.DB) error {
		return sp.Exec(`UPDATE "command-delivery".control_writer_admission SET minimum_protocol = ? WHERE singleton`, controljournal.WriterProtocol).Error
	})
	var admission int64
	require.NoError(t, tx.Raw(`SELECT generation FROM "command-delivery".control_writer_admission`).Scan(&admission).Error)
	part := func(route, name string) controljournal.RouteComponentEvidence {
		return controljournal.RouteComponentEvidence{Route: route, Part: name, Generation: closed[route].Generation,
			Digest: closed[route].EvidenceDigest, AdmissionGeneration: admission}
	}
	claims := []controljournal.RouteComponentEvidence{part(RouteMarkCommandSent, "CLOSED"),
		part(RouteConfirmCommandDispatch, "CLOSED"), part(RouteHTTPPull, "CLAIMS_CLOSED"), part(RouteHTTPPull, "RESPONSES_CLEAR")}
	clean := func(generation int64) (out []controljournal.RouteComponentEvidence) {
		row := key.historyRow(externalClean)
		row.Generation = generation
		for _, route := range []string{"LORAWAN", "LWM2M", "SPARKPLUG"} {
			c, err := row.cleanComponent(route)
			require.NoError(t, err)
			c.AdmissionGeneration = admission
			out = append(out, c)
		}
		return out
	}
	require.ElementsMatch(t, append(clean(1), claims...), parts(tx))

	require.NoError(t, tx.Exec(`UPDATE control_external_route_history SET state = 'EXPOSED', generation = 2`).Error)
	require.ElementsMatch(t, claims, parts(tx), "an exposed history clears no adapter")
}
