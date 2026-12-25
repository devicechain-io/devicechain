// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Separate pools, as on two replicas. The mutation is paused after it
// releases its selection lock and before its per-command transaction.
func PullRacePostgres(t *testing.T, reclaim bool) (*Api, context.Context, func() error) {
	return pullRacePostgres(t, reclaim, false)
}

// PullRaceReopenPostgres closes the route and opens it again, so that the
// route reads OPEN at the claim but under a later generation.
func PullRaceReopenPostgres(t *testing.T, reclaim bool) (*Api, context.Context, func() error) {
	return pullRacePostgres(t, reclaim, true)
}

func pullRacePostgres(t *testing.T, reclaim, reopen bool) (*Api, context.Context, func() error) {
	const name = "dcclaimshttpgraphql"
	api, ctx, _ := historyPostgres(t, name)
	closer := reopenPostgresApi(t, name, len(Migrations))
	pgCommand(t, api, ctx, "item", "pump", CommandQueued, time.Time{}, time.Time{}, "")
	if reclaim {
		got, err := api.PullCommands(ctx, "pump", 1)
		require.NoError(t, err)
		require.Len(t, got, 1)
		ageSent(t, api, ctx, "item", 2*PullAckWait)
	}
	return api, ctx, func() error {
		if _, err := closer.CloseCommandRoute(ctx, RouteHTTPPull, "ops", "retire"); err != nil || !reopen {
			return err
		}
		_, err := closer.ReopenCommandRoute(ctx, RouteHTTPPull, "ops", "restore")
		return err
	}
}

func TestClaimsV20CDHTTPPullMigrationPostgres(t *testing.T) {
	api, ctx, sys := historyPostgres(t, "dcclaimshttpddl")
	beforeWriterEvidence(t, sys)
	require.NoError(t, sys.Exec("DROP TABLE control_http_pull_exclusions").Error)
	busy := sys.Begin()
	defer busy.Rollback()
	require.NoError(t, busy.Exec("LOCK TABLE commands, command_batches, purged_tenants, control_route_exclusions IN ROW EXCLUSIVE MODE").Error)
	for range 2 {
		require.NoError(t, NewHTTPPullExclusionSchema().Migrate(sys))
	}
	require.NoError(t, busy.Rollback().Error)
	row, err := api.CloseCommandRoute(ctx, RouteHTTPPull, "ops", "retire")
	require.NoError(t, err)
	require.NoError(t, NewHTTPPullExclusionSchema().Migrate(sys))
	again, err := api.CloseCommandRoute(ctx, RouteHTTPPull, "ops", "retry")
	require.NoError(t, err)
	require.Equal(t, row.Generation, again.Generation)
	tx := sys.Begin()
	defer tx.Rollback()
	require.NoError(t, tx.Exec("ALTER TABLE control_http_pull_exclusions DROP CONSTRAINT control_http_pull_exclusion_closed").Error)
	require.Error(t, checkHTTPPullExclusions(tx))
	require.NoError(t, tx.Rollback().Error)
}

func TestClaimsV20CDHTTPPullDrainPostgres(t *testing.T) {
	const name = "dcclaimshttpdrain"
	api, ctx, sys := historyPostgres(t, name)
	closer := reopenPostgresApi(t, name, len(Migrations))
	evidence := func() controljournal.RouteEvidence { return routeEvidence(t, api, ctx)[RouteHTTPPull] }
	require.Equal(t, RouteOpen, evidence().Subject)
	routeCommand(t, api, ctx, "one")
	got, err := api.PullCommands(ctx, "pump-one", 1)
	require.NoError(t, err)
	require.Len(t, got, 1)
	ageSent(t, api, ctx, "one", 2*PullAckWait)
	// Pause the reclaim *inside* the UPDATE transaction. Closing cannot
	// commit until the second attempt and its exposure are durable.
	entered, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	require.NoError(t, api.RDB.Database.Callback().Update().Before("gorm:update").Register("test:pause_reclaim", func(tx *gorm.DB) {
		if tx.Statement.Table == "commands" {
			if updates, ok := tx.Statement.Dest.(map[string]any); ok && updates["delivery_attempts"] != nil {
				close(entered)
				<-release
			}
		}
	}))
	done := make(chan error, 1)
	go func() {
		got, err := api.PullCommands(ctx, "pump-one", 1)
		if err == nil && len(got) != 1 {
			err = errors.New("lost reclaim")
		}
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("reclaim returned early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("reclaim never reached UPDATE")
	}
	closing := make(chan error, 1)
	go func() { _, err := closer.CloseCommandRoute(ctx, RouteHTTPPull, "ops", "retire"); closing <- err }()
	waitForWaiterUnlessReturned(t, sys, closing, "HTTP close")
	close(release)
	require.NoError(t, <-done)
	require.NoError(t, <-closing)
	require.Equal(t, "CLOSING (2 outstanding attempts)", evidence().Subject)
	_, err = closer.SettleCommandRoute(ctx, RouteHTTPPull)
	var pending *PullDrainingError
	require.ErrorAs(t, err, &pending)
	require.EqualValues(t, 2, pending.Attempts)
	_, err = api.RecordPulledResponse(ctx, "one", "pump-one", true, nil, nil)
	require.NoError(t, err)
	_, err = closer.SettleCommandRoute(ctx, RouteHTTPPull)
	require.NoError(t, err)
	require.Equal(t, controljournal.RouteEvidence{Route: RouteHTTPPull, Subject: RouteClosed}, evidence())
	_, err = api.PullCommands(ctx, "pump-one", 1)
	require.ErrorIs(t, err, ErrCommandRouteExcluded, "even an empty selection is fenced")
	_, err = closer.ReopenCommandRoute(ctx, RouteHTTPPull, "ops", "restore")
	require.NoError(t, err)
	require.Equal(t, RouteOpen, evidence().Subject)
}

func TestClaimsV20CDHTTPPullPurgePostgres(t *testing.T) {
	api, ctx, sys := historyPostgres(t, "dcclaimshttppurge")
	peer := core.WithTenant(t.Context(), "peer")
	// Hold an old selection across close, sweep and recreation. Restore the
	// exact command (even its primary key) so the CAS alone cannot save us.
	original := routeCommand(t, api, ctx, "reuse")
	var now time.Time
	api.afterPullSelection = func() {
		for _, c := range []context.Context{ctx, peer} {
			_, err := api.CloseCommandRoute(c, RouteHTTPPull, "ops", "retire")
			require.NoError(t, err)
		}
		system := core.WithSystemContext(ctx)
		plan, err := tenantpurge.Classify(system, sys)
		require.NoError(t, err)
		var column string
		for _, entry := range plan.OfClass(tenantpurge.ClassDirect) {
			if entry.Table.String() == "command-delivery.control_http_pull_exclusions" {
				column = entry.Column
			}
		}
		require.Equal(t, "tenant_id", column)
		now = time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
		_, err = tenantpurge.PlantFence(system, sys, plan, "acme", now, now, nil)
		require.NoError(t, err)
		_, err = api.SettleCommandRoute(ctx, RouteHTTPPull)
		require.Error(t, err)
		_, err = tenantpurge.Sweep(system, sys, plan, "acme", now, nil)
		require.NoError(t, err)
		require.NoError(t, tenantpurge.LiftFence(system, sys, plan, "acme", now, nil))
		require.Equal(t, RouteOpen, routeEvidence(t, api, ctx)[RouteHTTPPull].Subject)
		require.Equal(t, "CLOSING (0 outstanding attempts)", routeEvidence(t, api, peer)[RouteHTTPPull].Subject)
		_, err = api.SettleCommandRoute(ctx, RouteHTTPPull)
		require.Error(t, err)

		require.NoError(t, api.RDB.DB(ctx).Create(original).Error)
	}
	got, err := api.PullCommands(ctx, "pump-reuse", 1)
	require.ErrorIs(t, err, ErrCommandRouteExcluded)
	require.Empty(t, got)
	require.Equal(t, CommandQueued.String(), commandStatus(t, sys, "reuse"))
	api.afterPullSelection = nil
	got, err = api.PullCommands(ctx, "pump-reuse", 1)
	require.NoError(t, err)
	require.Len(t, got, 1, "a fresh pull belongs to the new tenant")
	next, err := api.CloseCommandRoute(ctx, RouteHTTPPull, "ops", "new tenant")
	require.NoError(t, err)
	require.Equal(t, now.UnixMicro(), next.ErasureEpoch)
}

// Exercise the legacy SQL path, not an assertion about a running image.
// A prior writer has no route lock and records no external grant.
func TestClaimsV20CDHTTPPullOldWriterPostgres(t *testing.T) {
	const name = "dcclaimshttpold"
	api, ctx, sys := historyPostgres(t, name)
	old := reopenPostgresApi(t, name, len(Migrations))
	routeCommand(t, api, ctx, "old")
	_, err := api.CloseCommandRoute(ctx, RouteHTTPPull, "ops", "retire")
	require.NoError(t, err)
	_, err = api.SettleCommandRoute(ctx, RouteHTTPPull)
	require.NoError(t, err)
	t.Run("legacy", func(t *testing.T) {
		enableRouteExclusion(t, false)
		for attempt := 1; attempt <= 2; attempt++ {
			got, err := old.PullCommands(ctx, "pump-old", 1)
			require.NoError(t, err)
			require.Len(t, got, 1)
			require.Equal(t, attempt, got[0].Attempt)
			ageSent(t, old, ctx, "old", 2*PullAckWait)
		}
	})
	var n int64
	require.NoError(t, sys.Model(&externalRouteHistory{}).Count(&n).Error)
	require.Zero(t, n)
	e := routeEvidence(t, api, ctx)[RouteHTTPPull]
	require.Equal(t, "CLOSING (2 outstanding attempts)", e.Subject)
	require.False(t, e.Excluded)
	_, err = api.SettleCommandRoute(ctx, RouteHTTPPull)
	require.Error(t, err)
	_, err = api.PullCommands(ctx, "pump-old", 1)
	require.ErrorIs(t, err, ErrCommandRouteExcluded)
	legacy := controljournal.ReadinessEvidence{WriterProtocol: 1}
	require.Equal(t, "LIVE_OLD_WRITER", legacy.WriterBlocker(controljournal.CommandDelivery))
}

// Closing holds the route's exclusive lock for its whole transaction. A
// cancellation and a batch creation take no route lock, so neither waits on
// it, neither deadlocks with it, and the close then settles over their result.
func TestClaimsV20CDHTTPPullCloseBesideCancelAndBatchPostgres(t *testing.T) {
	const name = "dcclaimshttpconc"
	api, ctx, sys := historyPostgres(t, name)
	closer := reopenPostgresApi(t, name, len(Migrations))
	person := as(ctx, personClaims())
	routeCommand(t, api, ctx, "victim")

	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	require.NoError(t, closer.RDB.Database.Callback().Create().Before("gorm:create").Register("test:pause_http_close", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.Table, "control_http_pull_exclusions") {
			close(entered)
			<-release
		}
	}))
	closing := make(chan error, 1)
	go func() { _, err := closer.CloseCommandRoute(ctx, RouteHTTPPull, "ops", "retire"); closing <- err }()
	select {
	case <-entered:
	case err := <-closing:
		t.Fatalf("close returned before its write: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("close never reached its write")
	}

	type outcome struct {
		batch *CommandBatch
		err   error
	}
	cancelled, created := make(chan outcome, 1), make(chan outcome, 1)
	go func() {
		_, err := api.CancelCommand(person, "victim")
		cancelled <- outcome{err: err}
	}()
	go func() {
		b, err := api.CreateCommandBatch(person, batchRequest("during", deviceTokens(3)))
		created <- outcome{b, err}
	}()
	for _, c := range []chan outcome{cancelled, created} {
		select {
		case o := <-c:
			require.NoError(t, o.err, "waited on or failed beside the close")
			if o.batch != nil {
				require.Equal(t, 3, o.batch.Accepted)
			}
		case err := <-closing:
			t.Fatalf("close finished while paused: %v", err)
		case <-time.After(10 * time.Second):
			t.Fatal("a cancellation or batch creation waited on the route lock")
		}
	}
	once.Do(func() { close(release) })
	require.NoError(t, <-closing)
	require.Equal(t, CommandCancelled.String(), commandStatus(t, sys, "victim"))
	_, err := closer.SettleCommandRoute(ctx, RouteHTTPPull)
	require.NoError(t, err, "nothing is SENT, so the route settles over both")
	require.Equal(t, controljournal.RouteEvidence{Route: RouteHTTPPull, Subject: RouteClosed}, routeEvidence(t, api, ctx)[RouteHTTPPull])
}

// A pull command whose attempt count is not positive is an error. The
// route stays CLOSING and never reports CLOSED.
func TestClaimsV20CDHTTPPullInvalidAttemptsPostgres(t *testing.T) {
	const name = "dcclaimshttpbad"
	api, ctx, sys := historyPostgres(t, name)
	closer := reopenPostgresApi(t, name, len(Migrations))
	routeCommand(t, api, ctx, "bad")
	got, err := api.PullCommands(ctx, "pump-bad", 1)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.NoError(t, sys.Exec("UPDATE commands SET delivery_attempts = 0 WHERE token = 'bad'").Error)
	_, err = closer.CloseCommandRoute(ctx, RouteHTTPPull, "ops", "retire")
	require.NoError(t, err)
	_, err = closer.SettleCommandRoute(ctx, RouteHTTPPull)
	require.ErrorIs(t, err, ErrCommandRouteEvidenceInvalid)
	var state string
	require.NoError(t, sys.Raw("SELECT state FROM control_http_pull_exclusions WHERE tenant_id = 'acme'").Scan(&state).Error)
	require.Equal(t, RouteClosing, state)
}

// pauseUpdate stops the first update that match accepts, inside its transaction.
func pauseUpdate(t *testing.T, api *Api, name string, match func(*gorm.DB) bool) (entered chan struct{}, release func()) {
	t.Helper()
	entered, gate := make(chan struct{}), make(chan struct{})
	var enter, open sync.Once
	require.NoError(t, api.RDB.Database.Callback().Update().Before("gorm:update").Register(name, func(tx *gorm.DB) {
		if match(tx) {
			enter.Do(func() { close(entered); <-gate })
		}
	}))
	release = func() { open.Do(func() { close(gate) }) }
	t.Cleanup(release)
	return entered, release
}

func reached(t *testing.T, entered <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s never reached its write", what)
	}
}

// An ACK and the closure meet on the route lock. The ACK that is first commits before the
// route can settle; the one that is second waits, then is refused. An ACK whose replica
// stops inside its transaction cannot hold the closure back for good.
func TestClaimsV20CDHTTPPullAckBesideClosePostgres(t *testing.T) {
	const name = "dcclaimshttpack"
	api, ctx, sys := historyPostgres(t, name)
	closer := reopenPostgresApi(t, name, len(Migrations))
	hung := reopenPostgresApi(t, name, len(Migrations))
	oneway := func(token string) {
		t.Helper()
		routeCommand(t, api, ctx, token)
		require.NoError(t, sys.Exec("UPDATE commands SET delivery_mode = ? WHERE token = ?", DeliveryModeOneway, token).Error)
		got, err := api.PullCommands(ctx, "pump-"+token, 1)
		require.NoError(t, err)
		require.Len(t, got, 1)
	}
	oneway("first")
	oneway("hung")
	acked := func(tx *gorm.DB) bool {
		updates, ok := tx.Statement.Dest.(map[string]any)
		return ok && tx.Statement.Table == "commands" && updates["delivered_time"] != nil
	}
	type answer struct {
		ok  bool
		err error
	}
	ack := func(api *Api, token string) chan answer {
		done := make(chan answer, 1)
		go func() {
			ok, err := api.AcknowledgeDelivery(ctx, token, "pump-"+token)
			done <- answer{ok, err}
		}()
		return done
	}
	try := func(change func(context.Context, string) (CommandRouteExclusion, error)) error {
		_, err := change(ctx, RouteHTTPPull)
		return err
	}
	closeRoute := func(ctx context.Context, route string) (CommandRouteExclusion, error) {
		return closer.CloseCommandRoute(ctx, route, "ops", "retire")
	}

	entered, release := pauseUpdate(t, api, "test:pause_ack", acked)
	first := ack(api, "first")
	reached(t, entered, "the first ACK")
	closing := make(chan error, 1)
	go func() { closing <- try(closeRoute) }()
	waitForWaiterUnlessReturned(t, sys, closing, "the closure")
	release()
	require.Equal(t, answer{ok: true}, <-first)
	require.NoError(t, <-closing)

	entered, release = pauseUpdate(t, hung, "test:hang_ack", acked)
	stuck := ack(hung, "hung")
	reached(t, entered, "the hung ACK")
	require.Error(t, try(closer.SettleCommandRoute))
	require.Eventually(t, func() bool {
		var pending *PullDrainingError
		return errors.As(try(closer.SettleCommandRoute), &pending)
	}, 20*time.Second, 200*time.Millisecond, "the hung ACK kept the route lock")
	release()
	require.Error(t, (<-stuck).err)
	require.Equal(t, CommandSent.String(), commandStatus(t, sys, "hung"))

	// A parked command still counts: the device can answer it.
	require.NoError(t, sys.Exec("UPDATE commands SET status = ? WHERE token = 'hung'", CommandParked.String()).Error)
	var pending *PullDrainingError
	require.ErrorAs(t, try(closer.SettleCommandRoute), &pending)
	require.EqualValues(t, 1, pending.Attempts)
	_, err := api.RecordPulledResponse(ctx, "hung", "pump-hung", true, nil, nil)
	require.NoError(t, err)

	entered, release = pauseUpdate(t, closer, "test:pause_settle", func(tx *gorm.DB) bool {
		return strings.Contains(tx.Statement.Table, "control_http_pull_exclusions")
	})
	go func() { closing <- try(closer.SettleCommandRoute) }()
	reached(t, entered, "the settlement")
	second := ack(api, "first")
	waiting := make(chan error, 1)
	waitForWaiterUnlessReturned(t, sys, waiting, "the second ACK")
	release()
	require.NoError(t, <-closing)
	require.Equal(t, answer{}, <-second)
	require.Equal(t, CommandFailed.String(), commandStatus(t, sys, "first"))
}
