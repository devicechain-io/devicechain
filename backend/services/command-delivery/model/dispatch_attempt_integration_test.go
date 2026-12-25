// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWarmFinalPullPG(t *testing.T) {
	for i, m := range Migrations {
		if m.ID != "20270418000001" {
			continue
		}
		api := postgresApiThrough(t, "dcwarmfinal", i)
		sys := api.RDB.DB(core.WithSystemContext(t.Context()))
		require.NoError(t, sys.Migrator().DropTable(&dispatchAttemptSnapshot{}))
		ctx := core.WithTenant(t.Context(), "A")
		api.PullChannels = pullResolver{pull: map[string]bool{"d": true}}
		enqueuePull(t, api, ctx, "last", nil, ptr(int32(1)))
		id := commandRow(t, api, ctx, "last").ID
		require.NoError(t, api.RDB.DB(ctx).Connection(func(conn *gorm.DB) error {
			old := NewApi(&rdb.RdbManager{Database: conn.Session(&gorm.Session{})})
			_, err := old.loadCommand(ctx, id)
			require.NoError(t, err)
			eligible, args := pullableWhere(time.Now())
			var page []Command
			require.NoError(t, old.RDB.DB(ctx).Where(eligible, args...).Limit(1).Find(&page).Error)
			require.Len(t, page, 1)
			require.NoError(t, m.Migrate(sys))
			require.NoError(t, m.Migrate(sys))
			// The unchanged post-commit First must succeed on its first reuse.
			got, err := old.claimForPull(pagePinned(t, old, ctx), &page[0], "d")
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, "last", got.Token)
			require.EqualValues(t, 1, got.DeliveryAttempts.Int32)
			return nil
		}))
		return
	}
	t.Fatal("dispatch attempt migration not registered")
}

func TestRecoveryAttemptPG(t *testing.T) {
	api := newPostgresApiOn(t, "dcrecovery")
	ctx := core.WithTenant(t.Context(), "A")
	service := serviceClaims()
	service.Subject = "lwm2m-ingest"
	lw := auth.WithClaims(ctx, service)
	db := api.RDB.DB(ctx)
	cmd := pgCommand(t, api, ctx, "cmd", "d", CommandQueued, time.Time{}, time.Time{}, "")
	block := func(predicate string) func() {
		require.NoError(t, db.Exec("ALTER TABLE command_dispatch_attempts ADD CONSTRAINT fail_write CHECK ("+predicate+") NOT VALID").Error)
		return func() {
			require.NoError(t, db.Exec("ALTER TABLE command_dispatch_attempts DROP CONSTRAINT fail_write").Error)
		}
	}
	mqtt := pgCommand(t, api, ctx, "mqtt", "other", CommandQueued, time.Time{}, time.Time{}, "")
	var statements []string
	recorded := NewApi(&rdb.RdbManager{Database: db.Session(&gorm.Session{Logger: sqlRecorder{captured: &statements}})})
	_, sent, err := recorded.MarkSent(WithDispatchRoute(ctx, "sweep"), mqtt.ID)
	require.NoError(t, err)
	require.True(t, sent)
	// tenant fence, audit, command update. An enforcing build first reads this tenant's
	// policy, locks the command and reads its purge record.
	wantStatements := 3
	if control.Enforced {
		wantStatements = 6
	}
	require.Len(t, statements, wantStatements)
	unblock := block("false")
	_, won, err := api.MarkSent(WithLwM2MBroker(ctx), cmd.ID)
	unblock()
	require.Error(t, err)
	require.False(t, won)
	assertStatus(t, api, ctx, "cmd", CommandQueued)
	nonce, won, err := api.MarkSent(WithLwM2MBroker(ctx), cmd.ID)
	require.NoError(t, err)
	require.True(t, won)
	scanned := commandRow(t, api, ctx, "cmd")
	next, won, err := api.ConfirmDispatch(lw, "cmd", nonce)
	require.NoError(t, err)
	require.True(t, won)
	_, moved, err := api.ParkStranded(ctx, scanned)
	require.NoError(t, err)
	require.False(t, moved)
	scanned = commandRow(t, api, ctx, "cmd")
	require.Equal(t, next, scanned.DispatchNonce.String)
	unblock = block("NOT recovery_only")
	_, moved, err = api.ParkStranded(ctx, scanned)
	unblock()
	require.Error(t, err)
	require.False(t, moved)
	assertStatus(t, api, ctx, "cmd", CommandSent)
	_, moved, err = api.ParkStranded(ctx, scanned)
	require.NoError(t, err)
	require.True(t, moved)
	parked := commandRow(t, api, ctx, "cmd")
	require.Equal(t, CommandParked.String(), parked.Status)
	page, err := api.DrainableCommands(lw, "d", 1)
	require.NoError(t, err)
	require.Len(t, page, 1)
	page, err = api.DrainableCommands(ctx, "d", 1)
	require.NoError(t, err)
	require.Empty(t, page)
	_, won, err = api.MarkSentByToken(ctx, "cmd")
	require.NoError(t, err)
	require.False(t, won)
	_, won, err = api.MarkSent(ctx, cmd.ID)
	require.NoError(t, err)
	require.False(t, won)
	pull, err := api.PullCommands(ctx, "d", 1)
	require.NoError(t, err)
	require.Empty(t, pull)
	claim, err := api.claimForPull(pagePinned(t, api, ctx), parked, "d")
	require.NoError(t, err)
	require.Nil(t, claim)

	// A legacy pull rotates only the parent nonce. Its retry must still work.
	require.NoError(t, db.Model(cmd).Updates(map[string]any{"status": "SENT", "dispatch_nonce": "legacy", "delivery_attempts": 1, "sent_time": time.Now().Add(-time.Hour)}).Error)
	pull, err = api.PullCommands(ctx, "d", 1)
	require.NoError(t, err)
	require.Len(t, pull, 1)
	require.Equal(t, 2, pull[0].Attempt)
	// An ACK can arrive on the same nonce after the scan.
	id, _ := sentWithNonce(t, api, ctx, "ack")
	require.NoError(t, db.Model(&Command{}).Where("id = ?", id).Update("delivery_attempts", 1).Error)
	scanned = commandRow(t, api, ctx, "ack")
	ok, err := api.AcknowledgeDelivery(ctx, "ack", "d")
	require.NoError(t, err)
	require.True(t, ok)
	_, moved, err = api.ParkStranded(ctx, scanned)
	require.NoError(t, err)
	require.False(t, moved)
	assertStatus(t, api, ctx, "ack", CommandSent)
}

func TestAttemptPurgePG(t *testing.T) {
	api := newPostgresApiOn(t, "dcattemptpurge")
	sys := core.WithSystemContext(t.Context())
	db := api.RDB.DB(sys)
	require.NoError(t, db.Exec("TRUNCATE command_dispatch_attempts").Error)
	for _, tenant := range []string{"A", "B"} {
		sentWithNonce(t, api, core.WithTenant(t.Context(), tenant), "cmd")
	}
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(sys, db, plan, "A", time.Now(), nil)
	require.NoError(t, err)
	var tenants []string
	require.NoError(t, db.Model(&CommandDispatchAttempt{}).Pluck("tenant_id", &tenants).Error)
	require.Equal(t, []string{"B"}, tenants)
	require.NoError(t, api.RDB.DB(core.WithTenant(t.Context(), "B")).Unscoped().Where("token = ?", "cmd").Delete(&Command{}).Error)
	var count int64
	require.NoError(t, db.Model(&CommandDispatchAttempt{}).Count(&count).Error)
	require.Zero(t, count)
}
