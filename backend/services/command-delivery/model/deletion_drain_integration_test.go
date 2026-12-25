// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// An enforcing fixture: every claim reads the activation, and so the hold.
func deletionApi(t *testing.T, database string) (*Api, *gorm.DB) {
	t.Helper()
	api, sys := shadowUncertainApi(t, database)
	require.NoError(t, sys.Exec("TRUNCATE control_delivery_holds, purged_tenants").Error)
	api.commandBoundary = func(*cj.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionContinue
	}
	return api, sys
}

// shadowClaim claims a new queued command for one SHADOW send.
func shadowClaim(t *testing.T, api *Api, tenant string) (*Command, func() (bool, error)) {
	t.Helper()
	ctx := core.WithTenant(t.Context(), tenant)
	cmd := pgCommand(t, api, ctx, uuid.NewString(), "pump", CommandQueued, time.Time{}, time.Time{}, "")
	return cmd, func() (bool, error) {
		claim, leave, err := api.enterShadowSend(ctx, true)
		if err != nil {
			return false, err
		}
		defer leave()
		_, won, err := api.MarkSent(claim, cmd.ID)
		return won, err
	}
}

// drainAs runs the deletion's drain on db for a tenant row with ID 7.
func drainAs(db *gorm.DB, tenant string) error {
	return cj.CloseDeliveryForDeletion(db.WithContext(core.WithSystemContext(context.Background())), tenant,
		func(*gorm.DB) (uint, error) { return 7, nil })
}

func deletionHold(t *testing.T, sys *gorm.DB, tenant string) cj.DeliveryHold {
	t.Helper()
	var hold cj.DeliveryHold
	require.NoError(t, sys.Where("tenant_id = ?", tenant).Limit(1).Find(&hold).Error)
	return hold
}

// The drain runs with table rights only, as the purge login has them: no
// ownership, nothing on the search path, and the admission tables read-only.
func restrictedConnection(t *testing.T, database string, sys *gorm.DB) *gorm.DB {
	t.Helper()
	for _, statement := range []string{
		`DO $$ BEGIN CREATE ROLE dc_drain_it LOGIN PASSWORD 'drain'; EXCEPTION WHEN duplicate_object THEN NULL; END $$`,
		`GRANT USAGE ON SCHEMA "command-delivery" TO dc_drain_it`,
		`GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA "command-delivery" TO dc_drain_it`,
		`GRANT USAGE ON ALL SEQUENCES IN SCHEMA "command-delivery" TO dc_drain_it`,
		`REVOKE INSERT, UPDATE, DELETE ON "command-delivery".control_writer_admission, "command-delivery".control_writer_generations FROM dc_drain_it`,
	} {
		require.NoError(t, sys.Exec(statement).Error)
	}
	db, err := gorm.Open(postgres.Open(fmt.Sprintf("host=%s port=%s user=dc_drain_it password=drain dbname=%s sslmode=disable",
		itEnv("DC_IT_PGHOST", "localhost"), itEnv("DC_IT_PGPORT", "5432"), database)), &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() {
		if raw, err := db.DB(); err == nil {
			_ = raw.Close()
		}
	})
	return db
}

func TestDeletionHoldStopsNewSendsAndWaitsForOpenOnesPG(t *testing.T) {
	api, sys := deletionApi(t, "dcdeletiondrain")
	login := restrictedConnection(t, "dcdeletiondrain", sys)
	ctx := core.WithTenant(t.Context(), "acme")

	open, send := shadowClaim(t, api, "acme")
	won, err := send()
	require.NoError(t, err)
	require.True(t, won)

	err = drainAs(login, "acme")
	require.ErrorIs(t, err, cj.ErrSendsOpen)
	require.ErrorContains(t, err, fmt.Sprintf("1 command send(s) still open (command %d IN_FLIGHT)", open.ID))
	// Tenant was never activated: the hold is recognisable and still open.
	hold := deletionHold(t, sys, "acme")
	want := sha256.Sum256([]byte("tenant deletion\x00acme\x007"))
	require.Equal(t, want[:], hold.BindingHash)
	require.EqualValues(t, 7, hold.Incarnation)
	require.EqualValues(t, 1, hold.Epoch)
	require.Nil(t, hold.ReturnedEpoch)

	// A held tenant in SHADOW sends nothing more.
	refused, send := shadowClaim(t, api, "acme")
	won, err = send()
	require.ErrorIs(t, err, cj.ErrOwnerProof)
	require.False(t, won)
	assertStatus(t, api, ctx, refused.Token, CommandQueued)

	// A tenant without a hold claims and records as before.
	other, send := shadowClaim(t, api, "other")
	won, err = send()
	require.NoError(t, err)
	require.True(t, won)
	assertStatus(t, api, core.WithTenant(t.Context(), "other"), other.Token, CommandSent)
	var pending int64
	require.NoError(t, unresolved(api.RDB.DB(core.WithTenant(t.Context(), "other")), "other").Count(&pending).Error)
	require.EqualValues(t, 1, pending)

	// The running process ends its own send under the hold, and the drain passes.
	require.NoError(t, api.finishTenant(ctx, "acme"))
	require.NoError(t, drainAs(login, "acme"))
	require.Equal(t, hold, deletionHold(t, sys, "acme"), "a repeated pass rewrote the hold")
}

// A hold that arrives while a claim sits between its check and its commit must
// wait for it, and go ahead of the claims that follow.
func TestDeletionDrainWaitsForAClaimInProgressPG(t *testing.T) {
	api, sys := deletionApi(t, "dcdeletionrace")
	var once atomic.Bool
	inside, release := make(chan struct{}), make(chan struct{})
	require.NoError(t, api.RDB.Database.Callback().Create().Before("gorm:create").Register("deletion:pause", func(tx *gorm.DB) {
		if tx.Statement.Table == "command_dispatch_reservations" && once.CompareAndSwap(false, true) {
			close(inside)
			<-release
		}
	}))
	waiting := func() (n int64) {
		require.NoError(t, sys.Raw(`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
 AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&n).Error)
		return n
	}
	type claim struct {
		won bool
		err error
	}
	run := func(send func() (bool, error)) chan claim {
		done := make(chan claim, 1)
		go func() {
			won, err := send()
			done <- claim{won, err}
		}()
		return done
	}

	// Both commands first: an insert also takes the tenant's lock.
	_, send := shadowClaim(t, api, "acme")
	_, later := shadowClaim(t, api, "acme")
	first := run(send)
	<-inside
	drained := make(chan error, 1)
	go func() { drained <- drainAs(api.RDB.Database, "acme") }()
	require.Eventually(t, func() bool { return waiting() == 1 || len(drained) == 1 }, time.Second, 5*time.Millisecond)
	second := run(later)
	require.Eventually(t, func() bool { return waiting() == 2 || len(second) == 1 }, time.Second, 5*time.Millisecond)
	close(release)

	got := <-first
	require.NoError(t, got.err)
	require.True(t, got.won)
	require.ErrorIs(t, <-drained, cj.ErrSendsOpen, "the drain did not see the claim that was in progress")
	got = <-second
	require.ErrorIs(t, got.err, cj.ErrOwnerProof, "a later claim overtook the deletion")
	require.False(t, got.won)
}

// After the fence there is nothing to close and no hold could be written. A
// released hold is closed again; an open one of an activation is left alone.
func TestDeletionDrainFencedAndEarlierHoldsPG(t *testing.T) {
	_, sys := deletionApi(t, "dcdeletionfence")
	require.NoError(t, sys.Exec(`INSERT INTO purged_tenants (token, epoch, planted_at) VALUES ('gone', now(), now())`).Error)
	require.NoError(t, drainAs(sys, "gone"))
	require.Empty(t, deletionHold(t, sys, "gone").TenantId)

	other := sha256.Sum256([]byte("activation"))
	require.NoError(t, sys.Exec(`INSERT INTO control_delivery_holds VALUES ('held', 7, 3, ?, NULL), ('freed', 7, 3, ?, 4)`,
		other[:], other[:]).Error)
	require.NoError(t, drainAs(sys, "held"))
	require.NoError(t, drainAs(sys, "freed"))
	require.Equal(t, other[:], deletionHold(t, sys, "held").BindingHash)
	require.Nil(t, deletionHold(t, sys, "freed").ReturnedEpoch)
}

// The process that sent died before it settled, so nothing else ends its row. Only an
// old ordinary send in flight is ended: anything else still blocks the deletion.
func TestDeletionEndsTheOrdinarySendsOfADeadProcessPG(t *testing.T) {
	api, sys := deletionApi(t, "dcdeletiondead")
	login := restrictedConnection(t, "dcdeletiondead", sys)
	const old, enforced = "start_before = now() - interval '6 minutes'",
		`, attempt = jsonb_set(attempt::jsonb, '{Holder,Workload}', '"mqtt-command-publisher"')::text`
	for tenant, tc := range map[string]struct {
		set  string
		ends bool
	}{
		"dead":     {old, true},
		"young":    {"start_before = now() - interval '4 minutes'", false},
		"enforced": {old + enforced, false},
		"unknown":  {old + ", state = 'UNKNOWN'", false},
		"reserved": {old + ", state = 'RESERVED'", false},
	} {
		t.Run(tenant, func(t *testing.T) {
			_, send := shadowClaim(t, api, tenant)
			won, err := send()
			require.NoError(t, err)
			require.True(t, won)
			require.NoError(t, sys.Exec("UPDATE command_dispatch_reservations SET "+tc.set+" WHERE tenant_id = ?", tenant).Error)
			purge := func() error {
				return login.Exec(`DELETE FROM "command-delivery".command_dispatch_reservations WHERE tenant_id = ?`, tenant).Error
			}
			require.ErrorContains(t, purge(), "DISPATCH_ATTEMPT_UNRESOLVED")
			if !tc.ends {
				require.ErrorIs(t, drainAs(login, tenant), cj.ErrSendsOpen)
				require.ErrorContains(t, purge(), "DISPATCH_ATTEMPT_UNRESOLVED")
				return
			}
			require.NoError(t, drainAs(login, tenant))
			require.NoError(t, purge())
			var left int64
			require.NoError(t, sys.Model(&dispatchReservation{}).Where("tenant_id = ?", tenant).Count(&left).Error)
			require.Zero(t, left)
		})
	}
}
