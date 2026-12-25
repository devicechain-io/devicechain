// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The SQL the disabled/window seam fixes added, run on a real PostgreSQL through the real
// migration chain. Every other test of it runs on in-memory sqlite, which accepts a row-value
// `(tenant_id, device_token) NOT IN (subquery)`, a negated window predicate and
// `UPDATE … RETURNING` with its own dialect rules — so a green sqlite suite says nothing about
// whether the deployed server parses, plans and answers them the same way.
//
// Tagged `integration` so it stays out of the default `go test ./...`. hack/integration-tests.sh
// runs it against a throwaway server, as it does every module's tagged suite.
package model

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func itEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// newPostgresApi runs command-delivery's migration chain against a live server and returns an
// Api on it, with every table it touches emptied first: the instance id is fixed, so a server
// that has run this before still holds its rows.
func newPostgresApi(t *testing.T) *Api {
	return newPostgresApiOn(t, "dccmdseams")
}

func newPostgresApiOn(t *testing.T, database string) *Api {
	t.Helper()
	return postgresApiThrough(t, database, len(Migrations))
}

func postgresApiThrough(t testing.TB, database string, end int) *Api {
	t.Helper()
	api := reopenPostgresApi(t, database, end)
	sys := api.RDB.Database.WithContext(core.WithSystemContext(context.Background()))
	for _, table := range []string{"commands", "command_batches", "device_gates", "agent_proposals", "agent_actuation_fences"} {
		require.NoError(t, sys.Exec(fmt.Sprintf(`TRUNCATE TABLE "command-delivery".%q CASCADE`, table)).Error,
			"truncate %s", table)
	}
	return api
}

// reopenPostgresApi runs the first end migrations and keeps the rows of the database,
// as a pod that restarts on it does.
func reopenPostgresApi(t testing.TB, database string, end int) *Api {
	t.Helper()
	mgr := unstartedPostgresManager(t, database, end)
	require.NoError(t, mgr.ExecuteInitialize(context.Background()), "run the command-delivery migrations")
	return NewApi(mgr)
}

func unstartedPostgresManager(t testing.TB, database string, end int) *rdb.RdbManager {
	t.Helper()
	port, err := strconv.Atoi(itEnv("DC_IT_PGPORT", "5432"))
	require.NoError(t, err, "DC_IT_PGPORT must be numeric")
	host, user, pass := itEnv("DC_IT_PGHOST", "localhost"), itEnv("DC_IT_PGUSER", "postgres"),
		itEnv("DC_IT_PGPASSWORD", "postgres")
	require.NoError(t, rdbtest.EnsureDatabase(context.Background(), host, port, user, pass, database, ""))
	mgr := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: database, FunctionalArea: "command-delivery"},
		Migrations:   Migrations[:end],
		InstanceConfig: config.DatastoreConfiguration{
			Type: "postgres95",
			Configuration: map[string]interface{}{
				"hostname": host, "port": port, "username": user, "password": pass,
			},
		},
		MicroserviceConfig: config.MicroserviceDatastoreConfiguration{},
	}
	t.Cleanup(func() {
		if mgr.Database == nil {
			return
		}
		if sqldb, err := mgr.Database.DB(); err == nil {
			_ = sqldb.Close()
		}
	})
	return mgr
}

// pgCommand creates one command row and returns it.
func pgCommand(t *testing.T, api *Api, ctx context.Context, token, device string, status CommandStatus,
	after, until time.Time, window string) *Command {
	t.Helper()
	cmd := &Command{DeviceToken: device, Name: "reboot", Status: status.String()}
	if window != "" {
		cmd.DispatchAfter = sql.NullTime{Time: after, Valid: true}
		cmd.DispatchUntil = sql.NullTime{Time: until, Valid: true}
		cmd.WindowToken = sql.NullString{String: window, Valid: true}
	}
	cmd.Token = token
	require.NoError(t, api.RDB.DB(ctx).Create(withOriginClass(cmd)).Error)
	return cmd
}

// A claim or confirmation that waited for its row must decide on what is true after the wait. The
// lock holder leaves the row unchanged, so PostgreSQL does not evaluate the UPDATE's conditions
// a second time by itself.
func TestPostgresDispatchRechecksAfterLock(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchwait")
	api.PullChannels = pullResolver{pull: map[string]bool{"d": true}}
	for _, path := range []string{"id", "token", "pull", "confirm", "disable", "confirm-disabled"} {
		t.Run(path, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), path), 10*time.Second)
			defer cancel()
			id := seedWithStatus(t, api, ctx, "cmd", CommandQueued)
			var nonce string
			if path == "confirm" || path == "confirm-disabled" {
				var won bool
				var err error
				nonce, won, err = api.MarkSent(ctx, id)
				require.NoError(t, err)
				require.True(t, won)
			}
			db := api.RDB.DB(ctx)
			disable := path == "disable" || path == "confirm-disabled"
			if !disable {
				now, err := rdb.WallNow(db, time.Now)
				require.NoError(t, err)
				require.NoError(t, db.Model(&Command{}).Where("id = ?", id).Update("expires_at", now.Add(time.Second)).Error)
			}
			tx := db.Begin()
			defer tx.Rollback()
			before, err := rdb.LockPinned[Command](tx, id, "UPDATE")
			require.NoError(t, err)
			done := make(chan struct{})
			var next string
			var won bool
			go func() {
				defer close(done)
				switch path {
				case "token":
					next, won, err = api.MarkSentByToken(ctx, "cmd")
				case "pull":
					var rows []*PulledCommand
					rows, err = api.PullCommands(ctx, "d", 1)
					won = len(rows) != 0
				case "confirm", "confirm-disabled":
					next, won, err = api.ConfirmDispatch(ctx, "cmd", nonce)
				default:
					next, won, err = api.MarkSent(ctx, id)
				}
			}()
			require.Eventually(t, func() bool {
				var waiting bool
				return tx.Raw(`SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_locks
WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting).Error == nil && waiting
			}, 3*time.Second, 10*time.Millisecond)
			if disable {
				_, gateErr := api.SetDeviceDisabled(ctx, "d", true)
				require.NoError(t, gateErr)
			} else {
				now, clockErr := rdb.WallNow(tx, time.Now)
				require.NoError(t, clockErr)
				require.True(t, now.Before(before.ExpiresAt.Time), "claim must block before expiry")
				require.NoError(t, tx.Exec("SELECT pg_sleep_until(?)", before.ExpiresAt.Time).Error)
			}
			require.NoError(t, tx.Commit().Error)
			<-done
			require.NoError(t, err)
			require.False(t, won, "ineligible dispatch won after lock wait")
			require.Empty(t, next)
			after := commandRow(t, api, ctx, "cmd")
			want := before.Status
			switch path {
			case "confirm":
				want = CommandParked.String() // the expiry sweep then records EXPIRED, not TIMEOUT
			case "confirm-disabled":
				want = CommandHeld.String() // enabling the device releases it
			}
			require.Equal(t, want, after.Status)
			require.False(t, after.SentTime.Valid, "nothing was sent")
			require.Equal(t, before.DispatchNonce, after.DispatchNonce)
			require.Equal(t, before.DeliveryAttempts, after.DeliveryAttempts)
		})
	}
}

// The device is disabled when the transport confirms and enabled again before the refused command
// is settled. The command must end where the enable, or the hold reconciler, can find it.
func TestPostgresARefusedConfirmSurvivesAnEnable(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchwait")
	ctx := core.WithTenant(t.Context(), "refused-then-enabled")
	id := seedWithStatus(t, api, ctx, "cmd", CommandQueued)
	nonce, won, err := api.MarkSent(ctx, id)
	require.NoError(t, err)
	require.True(t, won)
	_, err = api.SetDeviceDisabled(ctx, "d", true)
	require.NoError(t, err)

	enabled := false
	require.NoError(t, api.RDB.Database.Callback().Update().Before("gorm:update").Register("enable", func(tx *gorm.DB) {
		set, _ := tx.Statement.Dest.(map[string]any)
		if status := set["status"]; !enabled && (status == CommandHeld.String() || status == CommandParked.String()) {
			enabled = true
			_, gateErr := api.SetDeviceDisabled(ctx, "d", false)
			assert.NoError(t, gateErr)
		}
	}))
	_, won, err = api.ConfirmDispatch(ctx, "cmd", nonce)
	require.NoError(t, err)
	require.False(t, won)
	require.True(t, enabled, "the device was never enabled during the settlement")
	require.Equal(t, CommandHeld.String(), commandRow(t, api, ctx, "cmd").Status)
	released, err := api.ReleaseHeldForDevice(ctx, "d")
	require.NoError(t, err)
	require.EqualValues(t, 1, released)
	_, won, err = api.MarkSent(ctx, id)
	require.NoError(t, err)
	require.True(t, won, "the command was not sent after the enable")
}

// A device that acknowledged the command has it. A refused confirm must not make it claimable.
func TestPostgresARefusedConfirmKeepsADeliveredCommand(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchwait")
	for _, reason := range []string{"disabled", "expired"} {
		t.Run(reason, func(t *testing.T) {
			ctx := core.WithTenant(t.Context(), "delivered-"+reason)
			id := seedWithStatus(t, api, ctx, "cmd", CommandQueued)
			nonce, won, err := api.MarkSent(ctx, id)
			require.NoError(t, err)
			require.True(t, won)
			set := map[string]any{"delivered_time": time.Now()}
			if reason == "expired" {
				set["expires_at"] = time.Now().Add(-time.Minute)
			} else {
				_, err = api.SetDeviceDisabled(ctx, "d", true)
				require.NoError(t, err)
			}
			require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Where("id = ?", id).Updates(set).Error)
			_, won, err = api.ConfirmDispatch(ctx, "cmd", nonce)
			require.NoError(t, err)
			require.False(t, won)
			after := commandRow(t, api, ctx, "cmd")
			require.Equal(t, CommandSent.String(), after.Status)
			require.True(t, after.SentTime.Valid)
		})
	}
}

// A deleted device's or a stopped agent's command is refused at once, even while its row is locked:
// a wait that timed out would tell the transport to try again. The row is left to the deletion or
// the stop.
func TestPostgresAFencedConfirmDoesNotWait(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchwait")
	api.KillFeed = NewKillFeed(0, nil)
	api.KillFeed.Beat(time.Now())
	for _, fence := range []string{"deletion", "agent"} {
		t.Run(fence, func(t *testing.T) {
			ctx := core.WithTenant(t.Context(), "fenced-"+fence)
			id := seedWithStatus(t, api, ctx, "cmd", CommandQueued)
			db := api.RDB.DB(ctx)
			if fence == "agent" {
				require.NoError(t, db.Create(&AgentActuationFence{Enabled: true, Epoch: 1, UpdatedAt: time.Now()}).Error)
				require.NoError(t, db.Model(&Command{}).Where("id = ?", id).
					Updates(map[string]any{"proposal_token": "p", "cause_kind": CauseKindProposal}).Error)
			}
			nonce, won, err := api.MarkSent(ctx, id)
			require.NoError(t, err)
			require.True(t, won)
			before := commandRow(t, api, ctx, "cmd")

			holder := db.Begin()
			defer holder.Rollback()
			_, err = rdb.LockPinned[Command](holder, id, "UPDATE")
			require.NoError(t, err)
			if fence == "agent" {
				require.NoError(t, db.Model(&AgentActuationFence{}).Where("tenant_id = ?", "fenced-agent").Update("enabled", false).Error)
			} else {
				_, err = api.CancelDeletedDeviceCommands(ctx, "d", 0, time.Now().Add(time.Minute))
				require.NoError(t, err)
			}
			short, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			_, won, err = api.ConfirmDispatch(short, "cmd", nonce)
			require.NoError(t, err, "the confirmation waited for a row it can never confirm")
			require.False(t, won)
			require.Equal(t, before, commandRow(t, api, ctx, "cmd"))
		})
	}
}

// A pull that already took one command must answer with it, even when another command of the
// device expired after the pull read it and is locked by someone else.
func TestPostgresPullDoesNotWaitForAnIneligibleCommand(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchwait")
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "pull-ineligible"), 5*time.Second)
	defer cancel()
	seedWithStatus(t, api, ctx, "first", CommandQueued)
	second := seedWithStatus(t, api, ctx, "second", CommandQueued)
	holder := api.RDB.DB(core.WithTenant(t.Context(), "pull-ineligible")).Begin()
	defer holder.Rollback()
	rows, err := api.pullCommands(ctx, "d", 2, false, func(ctx context.Context, c *Command) (*Command, error) {
		if c.ID == second {
			require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Where("id = ?", second).
				Update("expires_at", time.Now().Add(-time.Minute)).Error)
			_, lockErr := rdb.LockPinned[Command](holder, second, "UPDATE")
			require.NoError(t, lockErr)
		}
		return api.claimForPull(ctx, c, "d")
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "first", rows[0].Command.Token)
	require.Equal(t, CommandQueued.String(), commandRow(t, api, ctx, "second").Status)
}

// Expiry and the window are judged at one reading of the database's clock.
func TestPostgresAClaimReadsTheClockOnce(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchwait")
	ctx := core.WithTenant(t.Context(), "clock")
	query := api.RDB.Database.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return api.eligibleNow(tx.WithContext(ctx).Model(&Command{})).Find(&[]Command{})
	})
	require.Equal(t, 1, strings.Count(query, "clock_timestamp()"), query)
}

func TestPostgresDrainReadExcludesADisabledDevice(t *testing.T) {
	api := newPostgresApi(t)
	a, b := core.WithTenant(context.Background(), "A"), core.WithTenant(context.Background(), "B")
	pgCommand(t, api, a, "a-off", "dev-off", CommandParked, time.Time{}, time.Time{}, "")
	pgCommand(t, api, a, "a-on", "dev-on", CommandParked, time.Time{}, time.Time{}, "")
	pgCommand(t, api, b, "b-off", "dev-off", CommandParked, time.Time{}, time.Time{}, "")

	got, err := api.DrainableCommands(a, "dev-off", 32)
	require.NoError(t, err)
	require.Equal(t, []string{"a-off"}, tokensOf(got), "control: drainable before the disable")

	_, err = api.SetDeviceDisabled(a, "dev-off", true)
	require.NoError(t, err)
	got, err = api.DrainableCommands(a, "dev-off", 32)
	require.NoError(t, err)
	assert.Empty(t, tokensOf(got), "the drain read offered a disabled device's backlog")
	got, err = api.DrainableCommands(a, "dev-on", 32)
	require.NoError(t, err)
	assert.Equal(t, []string{"a-on"}, tokensOf(got))
	got, err = api.DrainableCommands(b, "dev-off", 32)
	require.NoError(t, err)
	assert.Equal(t, []string{"b-off"}, tokensOf(got), "the same token in another tenant is not disabled")
}

func TestPostgresAConfirmAfterTheWindowClosedParks(t *testing.T) {
	api := newPostgresApi(t)
	ctx := core.WithTenant(context.Background(), "A")
	now := time.Now()
	cmd := pgCommand(t, api, ctx, "late", "dev-1", CommandQueued, now.Add(-time.Hour), now.Add(time.Hour), "mw")
	nonce, claimed, err := api.MarkSent(ctx, cmd.ID)
	require.NoError(t, err)
	require.True(t, claimed)

	// Control: inside the window the confirm wins, and parks nothing.
	next, won, err := api.ConfirmDispatch(ctx, "late", nonce)
	require.NoError(t, err)
	require.True(t, won, "control: a confirm inside the window wins")

	require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Where("token = ?", "late").
		Update("dispatch_until", now.Add(-time.Second)).Error)
	_, won, err = api.ConfirmDispatch(ctx, "late", next)
	require.NoError(t, err)
	require.False(t, won)
	row := commandRow(t, api, ctx, "late")
	assert.Equal(t, CommandParked.String(), row.Status, "a refused confirm outside the window left the row SENT")
	assert.False(t, row.SentTime.Valid)
	assert.Equal(t, next, row.DispatchNonce.String)
}

func TestPostgresParkRefusesACalledOffBatch(t *testing.T) {
	api := newPostgresApi(t)
	ctx := core.WithTenant(context.Background(), "A")
	batch := seedBatchWithCommands(t, api, ctx, "fleet-pg", map[string]string{"pump-pg": CommandQueued.String()})
	row := commandRow(t, api, ctx, "cmd-pump-pg")
	nonce, claimed, err := api.MarkSent(ctx, row.ID)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Where("token = ?", "cmd-pump-pg").
		Updates(map[string]any{"dispatch_after": time.Now().Add(-2 * time.Hour),
			"dispatch_until": time.Now().Add(-time.Second), "window_token": "mw"}).Error)
	_, err = api.CancelCommandBatch(ctx, batch)
	require.NoError(t, err)

	_, err = api.settleRefusedConfirm(api.RDB.DB(ctx), "token = ? AND dispatch_nonce = ?", []any{"cmd-pump-pg", nonce})
	require.NoError(t, err)
	assert.Equal(t, CommandSent.String(), commandRow(t, api, ctx, "cmd-pump-pg").Status,
		"a called-off batch's command was parked, which makes it claimable again")
}

// More than one chunk, so the RETURNING answer is gathered across statements.
func TestPostgresReconcileDisabledReportsExactlyWhatItEnabled(t *testing.T) {
	api := newPostgresApi(t)
	a, b := core.WithTenant(context.Background(), "A"), core.WithTenant(context.Background(), "B")
	n := gateChunk + 7
	tokens := make([]string, 0, n)
	for i := 0; i < n; i++ {
		tokens = append(tokens, fmt.Sprintf("d-%04d", i))
	}
	_, err := api.ReconcileDisabled(a, tokens, time.Now())
	require.NoError(t, err)
	_, err = api.ReconcileDisabled(b, tokens[:3], time.Now())
	require.NoError(t, err)
	time.Sleep(20 * time.Millisecond)

	enabled, err := api.ReconcileDisabled(a, tokens[:1], time.Now())
	require.NoError(t, err)
	assert.ElementsMatch(t, tokens[1:], enabled, "the enable half's RETURNING answer")

	got, err := api.DisabledAmong(a, tokens)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{tokens[0]: true}, got)
	got, err = api.DisabledAmong(b, tokens[:3])
	require.NoError(t, err)
	assert.Len(t, got, 3, "another tenant's record was changed")

	// A newer fact is not overwritten, and is not reported.
	readStarted := time.Now().Add(-time.Hour)
	_, err = api.SetDeviceDisabled(a, tokens[2], true)
	require.NoError(t, err)
	enabled, err = api.ReconcileDisabled(a, tokens[:1], readStarted)
	require.NoError(t, err)
	assert.Empty(t, enabled, "a row newer than the read was enabled by an older list")
}

func TestPostgresRepointMovesAndReleasesWaitingCommands(t *testing.T) {
	api := newPostgresApi(t)
	ctx := core.WithTenant(context.Background(), "A")
	other := core.WithTenant(context.Background(), "B")
	after := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
	for i := 0; i < 4; i++ {
		pgCommand(t, api, ctx, fmt.Sprintf("c-%d", i), fmt.Sprintf("dev-%d", i), CommandQueued,
			after, after.Add(time.Hour), "plant-a")
	}
	pgCommand(t, api, ctx, "c-sent", "dev-0", CommandSent, after, after.Add(time.Hour), "plant-a")
	pgCommand(t, api, other, "b-0", "dev-0", CommandQueued, after, after.Add(time.Hour), "plant-a")

	keys, err := api.WaitingCommandKeys(ctx, "plant-a")
	require.NoError(t, err)
	require.Len(t, keys, 4, "one key per waiting device, in this tenant only, SENT excluded")

	b := after.Add(48 * time.Hour)
	moved, err := api.RepointWindow(ctx, "plant-a", "reboot", []string{"dev-0", "dev-1"},
		&DispatchHold{WindowToken: "plant-b", DispatchAfter: b, DispatchUntil: b.Add(time.Hour)})
	require.NoError(t, err)
	assert.Equal(t, int64(2), moved)
	released, err := api.RepointWindow(ctx, "plant-a", "reboot", []string{"dev-2"}, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(1), released)

	r0 := commandRow(t, api, ctx, "c-0")
	assert.Equal(t, "plant-b", r0.WindowToken.String)
	assert.True(t, r0.DispatchAfter.Time.Equal(b))
	r2 := commandRow(t, api, ctx, "c-2")
	assert.False(t, r2.WindowToken.Valid || r2.DispatchAfter.Valid || r2.DispatchUntil.Valid, "release cleared the hold")
	assert.Equal(t, "plant-a", commandRow(t, api, ctx, "c-3").WindowToken.String, "an unnamed device moved")
	assert.Equal(t, "plant-a", commandRow(t, api, ctx, "c-sent").WindowToken.String, "a SENT row was re-pointed")
	assert.Equal(t, "plant-a", commandRow(t, api, other, "b-0").WindowToken.String, "another tenant's row moved")
}

// A waiting command its device's profile no longer defines is failed on Postgres through the
// real write path: every undelivered status, NOT_DELIVERED with the fixed reason, and nothing
// outside the named devices, the key, the window, the undelivered statuses or the tenant.
func TestPostgresFailUndefinedWaitingFailsOnlyTheNamedWaitingRows(t *testing.T) {
	api := newPostgresApi(t)
	ctx := core.WithTenant(context.Background(), "A")
	other := core.WithTenant(context.Background(), "B")
	after := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
	for i, status := range []CommandStatus{CommandQueued, CommandHeld, CommandParked} {
		pgCommand(t, api, ctx, fmt.Sprintf("u-%d", i), "dev-0", status, after, after.Add(time.Hour), "plant-a")
	}
	pgCommand(t, api, ctx, "u-sent", "dev-0", CommandSent, after, after.Add(time.Hour), "plant-a")
	pgCommand(t, api, ctx, "u-other-device", "dev-1", CommandQueued, after, after.Add(time.Hour), "plant-a")
	pgCommand(t, api, ctx, "u-other-window", "dev-0", CommandQueued, after, after.Add(time.Hour), "plant-b")
	pgCommand(t, api, other, "u-other-tenant", "dev-0", CommandQueued, after, after.Add(time.Hour), "plant-a")
	otherKey := &Command{DeviceToken: "dev-0", Name: "read", Status: CommandQueued.String(),
		WindowToken: sql.NullString{String: "plant-a", Valid: true}}
	otherKey.Token = "u-other-key"
	require.NoError(t, api.RDB.DB(ctx).Create(withOriginClass(otherKey)).Error)

	failed, err := api.FailUndefinedWaiting(ctx, "plant-a", "reboot", []string{"dev-0"})
	require.NoError(t, err)
	assert.Equal(t, int64(3), failed)
	for i := 0; i < 3; i++ {
		row := commandRow(t, api, ctx, fmt.Sprintf("u-%d", i))
		assert.Equal(t, CommandFailed.String(), row.Status)
		assert.Equal(t, OutcomeNotDelivered.String(), row.Outcome.String)
		assert.Equal(t, CommandUndefinedReason, row.Error.String)
	}
	assert.Equal(t, CommandSent.String(), commandRow(t, api, ctx, "u-sent").Status, "a SENT row was failed")
	assert.Equal(t, CommandQueued.String(), commandRow(t, api, ctx, "u-other-device").Status, "an unnamed device was failed")
	assert.Equal(t, CommandQueued.String(), commandRow(t, api, ctx, "u-other-window").Status, "another window's row was failed")
	assert.Equal(t, CommandQueued.String(), commandRow(t, api, ctx, "u-other-key").Status, "another command key was failed")
	assert.Equal(t, CommandQueued.String(), commandRow(t, api, other, "u-other-tenant").Status, "another tenant's row was failed")
}

// The deletion floor on the real engine: the gate upsert keeps the later floor, the cancel is
// bounded by the delete's time, every claim path refuses a covered command, and a command for
// the device re-created after the delete is still claimed. SQLite cannot check the correlated
// subquery against the area's schema-qualified tables, which is what this is for.
func TestPostgresADeletedDevicesCommandsAreNeitherKeptNorClaimed(t *testing.T) {
	api := newPostgresApi(t)
	a, b := core.WithTenant(context.Background(), "A"), core.WithTenant(context.Background(), "B")
	old := pgCommand(t, api, a, "old", "valve-7", CommandHeld, time.Time{}, time.Time{}, "")
	other := pgCommand(t, api, b, "other", "valve-7", CommandQueued, time.Time{}, time.Time{}, "")
	deleted := time.Now().UTC().Add(time.Second)
	n, err := api.CancelDeletedDeviceCommands(a, "valve-7", 0, deleted)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Equal(t, CommandCancelled.String(), loadOrFail(t, api, a, old.ID).Status)
	require.Equal(t, CommandQueued.String(), loadOrFail(t, api, b, other.ID).Status, "another tenant's device was touched")

	// An older redelivered fact does not lower the floor.
	_, err = api.CancelDeletedDeviceCommands(a, "valve-7", 0, deleted.Add(-time.Hour))
	require.NoError(t, err)
	var gate DeviceGate
	require.NoError(t, api.RDB.DB(a).Where("device_token = ?", "valve-7").First(&gate).Error)
	require.True(t, gate.DeletedThrough.Valid)
	require.WithinDuration(t, deleted, gate.DeletedThrough.Time, time.Millisecond, "the floor moved back")

	// A command the fact did not reach (inserted under the floor) is refused by every claim.
	raced := pgCommand(t, api, a, "raced", "valve-7", CommandQueued, time.Time{}, time.Time{}, "")
	_, ok, err := api.MarkSent(a, raced.ID)
	require.NoError(t, err)
	require.False(t, ok, "MarkSent claimed a command the deletion covers")
	_, ok, err = api.MarkSentByToken(a, "raced")
	require.NoError(t, err)
	require.False(t, ok, "MarkSentByToken claimed a command the deletion covers")
	// Another device of the same tenant, its command as old as the raced one, is not covered.
	bystander := pgCommand(t, api, a, "bystander", "pump-1", CommandQueued, time.Time{}, time.Time{}, "")
	_, ok, err = api.MarkSent(a, bystander.ID)
	require.NoError(t, err)
	require.True(t, ok, "the floor of one device refused another device's command")

	// The re-created device's command, made after the floor, is claimed.
	require.NoError(t, api.RDB.DB(a).Model(&DeviceGate{}).Where("device_token = ?", "valve-7").
		Update("deleted_through", time.Now().UTC().Add(-time.Minute)).Error)
	fresh := pgCommand(t, api, a, "fresh", "valve-7", CommandQueued, time.Time{}, time.Time{}, "")
	_, ok, err = api.MarkSent(a, fresh.ID)
	require.NoError(t, err)
	require.True(t, ok, "a command for the re-created device was refused")
	_, ok, err = api.MarkSent(b, other.ID)
	require.NoError(t, err)
	require.True(t, ok, "another tenant's floor-free device was refused")
}

func TestPostgresDeletionIncarnationAndRetirement(t *testing.T) {
	api := newPostgresApi(t)
	ctx := core.WithTenant(context.Background(), "A")
	other := core.WithTenant(context.Background(), "B")
	at := time.Now().UTC().Add(-time.Hour)
	_, err := api.CancelDeletedDeviceCommands(ctx, "valve-7", 17, at)
	require.NoError(t, err)
	stale := pgCommand(t, api, ctx, "late-stale", "valve-7", CommandQueued, time.Time{}, time.Time{}, "")
	fresh := pgCommand(t, api, ctx, "skewed-fresh", "valve-7", CommandQueued, time.Time{}, time.Time{}, "")
	foreign := pgCommand(t, api, other, "foreign", "valve-7", CommandQueued, time.Time{}, time.Time{}, "")
	require.NoError(t, api.RDB.DB(ctx).Model(stale).Update("device_incarnation", 17).Error)
	require.NoError(t, api.RDB.DB(ctx).Model(fresh).Updates(map[string]any{"device_incarnation": 23, "created_at": at.Add(-time.Hour)}).Error)
	_, ok, err := api.MarkSent(ctx, stale.ID)
	require.NoError(t, err)
	assert.False(t, ok, "identity must cover a row newer than the time floor")
	n, err := api.RetireCoveredCommands(ctx, 1)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	got := loadOrFail(t, api, ctx, stale.ID)
	assert.Equal(t, CommandCancelled.String(), got.Status)
	assert.Equal(t, OutcomeNotDelivered.String(), got.Outcome.String)
	assert.Equal(t, CommandQueued.String(), loadOrFail(t, api, other, foreign.ID).Status)
	_, ok, err = api.MarkSent(ctx, fresh.ID)
	require.NoError(t, err)
	assert.True(t, ok, "a larger incarnation must survive a creation clock before deletion")
}

func TestPostgresRosterFactOrdering(t *testing.T) {
	api := newPostgresApi(t)
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "A"), 10*time.Second)
	defer cancel()
	other := core.WithTenant(t.Context(), "B")
	const token = "valve-7"
	fact := func(id uint64, generation int64, disabled bool) *contract.DeviceRosterEvent {
		return &contract.DeviceRosterEvent{DeviceToken: token, Disabled: disabled,
			DeviceIncarnation: id, StateGeneration: &generation}
	}
	apply := func(ctx context.Context, event *contract.DeviceRosterEvent, wantResume bool) {
		t.Helper()
		resume, err := api.ApplyRosterFact(ctx, event)
		require.NoError(t, err)
		require.Equal(t, wantResume, resume)
	}
	readGate := func(ctx context.Context) DeviceGate {
		t.Helper()
		var row DeviceGate
		require.NoError(t, api.RDB.DB(ctx).Take(&row, "device_token = ?", token).Error)
		return row
	}
	apply(other, fact(17, 900, true), false)
	apply(ctx, fact(17, 900, true), false)
	old := readGate(ctx)
	apply(ctx, fact(17, 900, false), false)
	require.Equal(t, old, readGate(ctx), "a contradictory tie leaves the row and timestamp intact")
	_, err := api.CancelDeletedDeviceCommands(ctx, token, 17, old.UpdatedAt)
	require.NoError(t, err)
	deleted := readGate(ctx)
	apply(ctx, fact(17, 901, false), false)
	require.Equal(t, deleted, readGate(ctx))

	readStarted, err := api.DatabaseNow(ctx)
	require.NoError(t, err)
	// Probe the lock immediately after the comparison read, before the UPDATE can
	// take a lock of its own. A competing writer's upsert can also block on the seed.
	probe, stop := context.WithCancel(ctx)
	defer stop()
	var lockErr error
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:roster_gate_lock", func(db *gorm.DB) {
		if db.Statement.Context == probe {
			lockErr = api.RDB.DB(ctx).Exec("SELECT id FROM device_gates WHERE tenant_id = ? AND device_token = ? FOR UPDATE NOWAIT", "A", token).Error
		}
	}))
	apply(probe, fact(23, 1, false), true)
	require.True(t, rdb.IsLockNotAvailable(lockErr), "the comparison read must lock the row: %v", lockErr)
	replacement := readGate(ctx)
	retry := fact(23, 0, false)
	retry.Enabled = true
	apply(ctx, retry, true)
	require.Equal(t, replacement, readGate(ctx), "a stale explicit enable resumes without rewriting the row")
	_, err = api.ReconcileDisabled(ctx, []string{token}, readStarted)
	require.NoError(t, err)
	require.Equal(t, replacement, readGate(ctx), "a correction begun before the fact leaves it intact")

	// Hold a newer disable uncommitted while a second writer tries to apply an older enable.
	tx := api.RDB.DB(ctx).Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Model(&replacement).Updates(map[string]any{
		"disabled": true, "roster_generation": 3, "updated_at": rdb.WallNowExpr(tx, time.Now),
	}).Error)
	done := make(chan error, 1)
	go func() {
		enable := fact(23, 2, false)
		enable.Enabled = true
		resume, err := api.ApplyRosterFact(ctx, enable)
		if err == nil && resume {
			err = fmt.Errorf("stale enable requested resume")
		}
		done <- err
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := tx.Raw("SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))").Scan(&waiting).Error
		return err == nil && waiting
	}, 3*time.Second, 10*time.Millisecond, "the second writer must wait for the newer row")
	require.NoError(t, tx.Commit().Error)
	require.NoError(t, <-done)
	winner := readGate(ctx)
	require.True(t, winner.Disabled)
	require.Equal(t, sql.NullInt64{Int64: 3, Valid: true}, winner.RosterGeneration)

	_, err = api.ReconcileDisabled(ctx, []string{token}, winner.UpdatedAt.Add(time.Second))
	require.NoError(t, err)
	require.Equal(t, winner, readGate(ctx), "a correction that agrees keeps the pair")
	enabled, err := api.ReconcileDisabled(ctx, nil, winner.UpdatedAt.Add(time.Second))
	require.NoError(t, err)
	require.Equal(t, []string{token}, enabled)
	corrected := readGate(ctx)
	require.False(t, corrected.Disabled)
	require.False(t, corrected.RosterIncarnation.Valid)
	require.False(t, corrected.RosterGeneration.Valid)
	require.Equal(t, deleted.DeletedThrough, corrected.DeletedThrough)
	require.Equal(t, deleted.DeletedIncarnation, corrected.DeletedIncarnation)
	apply(ctx, fact(23, 3, true), false)
	require.True(t, readGate(ctx).Disabled, "redelivery repairs the correction's unversioned enable")
	apply(ctx, fact(23, 4, false), true)
	_, err = api.ReconcileDisabled(ctx, []string{token}, readGate(ctx).UpdatedAt.Add(time.Second))
	require.NoError(t, err)
	apply(ctx, fact(23, 4, false), true)
	require.False(t, readGate(ctx).Disabled, "redelivery repairs the correction's unversioned disable")
	apply(ctx, &contract.DeviceRosterEvent{DeviceToken: token, Disabled: true}, false)
	require.False(t, readGate(ctx).RosterGeneration.Valid)
	apply(ctx, fact(23, 4, false), true)
	require.False(t, readGate(ctx).Disabled, "redelivery repairs the unordered disable")
	require.Equal(t, old.RosterGeneration, readGate(other).RosterGeneration)
	require.True(t, readGate(other).Disabled)
}

func TestPostgresRosterGateMigrationReplayWithOldConnection(t *testing.T) {
	name := fmt.Sprintf("dccdroster%d", time.Now().UnixNano())
	migration := NewDeviceGateOrderSchema()
	end := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == migration.ID })
	require.Positive(t, end)
	api := reopenPostgresApi(t, name, end)
	system := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, system.Connection(func(conn *gorm.DB) error {
		old := conn.Session(&gorm.Session{})
		insert := func(token string) error {
			return old.Exec("INSERT INTO device_gates (tenant_id, device_token, disabled) VALUES ('a', ?, true)", token).Error
		}
		read := func() error {
			var row struct {
				DeviceToken string
				Disabled    bool
			}
			err := old.Raw("SELECT * FROM device_gates WHERE tenant_id = 'a' AND device_token = ?", "old").Scan(&row).Error
			if err == nil {
				require.Equal(t, "old", row.DeviceToken)
				require.True(t, row.Disabled)
			}
			return err
		}
		require.NoError(t, insert("old"))
		require.NoError(t, read())
		require.NoError(t, migration.Migrate(system))
		require.NoError(t, migration.Migrate(system))
		if err := read(); err != nil {
			require.Equal(t, "0A000", rdb.SQLState(err))
			require.ErrorContains(t, err, "cached plan must not change result type")
		}
		require.NoError(t, read(), "the same warmed connection can retry")
		require.NoError(t, insert("after"))
		var rows []DeviceGate
		require.NoError(t, system.Select("disabled", "roster_incarnation", "roster_generation").Order("id").Find(&rows).Error)
		require.Len(t, rows, 2)
		for _, row := range rows {
			require.True(t, row.Disabled)
			require.False(t, row.RosterIncarnation.Valid)
			require.False(t, row.RosterGeneration.Valid)
		}
		return nil
	}))
}
