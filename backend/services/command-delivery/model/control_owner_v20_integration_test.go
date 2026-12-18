// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestClaimsV20CDExactCatalogAndLegacyCompanion(t *testing.T) {
	api := postgresApiThrough(t, "dcclaimscatalog", bridgeMigrations(t))
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	// Always roll back the upgrade, leaving the historical fixture reusable.
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec(`PREPARE old_policy AS SELECT * FROM "command-delivery".control_admission_policies;
		PREPARE old_claim AS UPDATE "command-delivery".commands SET status='SENT',dispatch_nonce='old'
		WHERE tenant_id='active' AND token='old';
		EXECUTE old_policy; EXECUTE old_claim`).Error)
	for range 2 {
		require.NoError(t, NewCommandOwnerV20().Migrate(tx))
	}
	require.NoError(t, inspectCommandGuard(tx, false))
	require.NoError(t, tx.SavePoint("bridge").Error)
	const dormant = `CREATE OR REPLACE FUNCTION "command-delivery".dc_require_dispatch_control_v2()
		RETURNS trigger LANGUAGE plpgsql AS $body$` + dispatchWriterSource + `$body$`
	require.NoError(t, tx.Exec(dormant).Error)
	require.Error(t, NewCommandGuardV20().Migrate(tx))
	require.NoError(t, tx.RollbackTo("bridge").Error)
	for range 2 {
		require.NoError(t, NewCommandGuardV20().Migrate(tx))
		require.NoError(t, tx.Exec("EXECUTE old_policy").Error)
	}
	for _, drift := range []string{
		`ALTER TABLE "command-delivery".commands ENABLE TRIGGER dc_enforce_dispatch_control`,
		`ALTER TABLE "command-delivery".command_control_verdicts DISABLE TRIGGER dc_lock_dispatch_coverage`,
		`ALTER TABLE "command-delivery".command_batches DISABLE TRIGGER dc_require_control_batch_enqueue`,
		`ALTER TABLE "command-delivery".commands DISABLE TRIGGER dc_require_control_enqueue`,
		`ALTER TABLE "command-delivery".control_activation_releases ALTER COLUMN binding_hash DROP NOT NULL`,
		`ALTER TABLE "command-delivery".control_admission_policies DROP CONSTRAINT control_admission_policies_revision_check`,
		`SET LOCAL dc.control_enqueue='unsafe'`,
		`SET LOCAL dc.dispatch_nonce='unsafe'`,
	} {
		require.NoError(t, tx.SavePoint("drift").Error)
		require.NoError(t, tx.Exec(drift).Error)
		require.Error(t, NewCommandGuardV20().Migrate(tx), drift)
		require.NoError(t, tx.RollbackTo("drift").Error)
	}
	for range 2 {
		require.NoError(t, NewDispatchGateSchema().Migrate(tx))
	}
	require.NoError(t, tx.SavePoint("handoff").Error)
	require.NoError(t, tx.Exec(`ALTER TABLE "command-delivery".command_dispatch_reservations DISABLE TRIGGER dc_protect_attempt`).Error)
	require.Error(t, NewDispatchGateSchema().Migrate(tx))
	require.NoError(t, tx.RollbackTo("handoff").Error)
	require.NoError(t, tx.Exec(`INSERT INTO "command-delivery".commands (tenant_id,token,device_token,name,status)
		VALUES ('active','old','device','a','QUEUED');
		INSERT INTO "command-delivery".control_activation_stages VALUES ('active',17,3)`).Error)
	blocked := tx.Exec("EXECUTE old_claim")
	require.NoError(t, blocked.Error)
	require.Zero(t, blocked.RowsAffected)
}

func TestClaimsV20CDCrashReplayAndPurge(t *testing.T) {
	api := newPostgresApiOn(t, "dcclaimsowner")
	sys := core.WithSystemContext(t.Context())
	db := api.RDB.DB(sys)
	require.NoError(t, db.Exec(`TRUNCATE command_dispatch_gates, command_dispatch_reservations, control_handoff_receipts, control_activation_identities, control_activation_releases,
		control_activation_stages, control_admission_policies, purged_tenants`).Error)
	for _, tenant := range []string{"active", "peer"} {
		ctx := core.WithTenant(t.Context(), tenant)
		op := commandOperation{DMErasureEpoch: new(int64), Binding: controljournal.ActivationBinding{TenantId: tenant, Incarnation: 1, ErasureEpoch: new(int64),
			Epoch: 17, Revision: 3, Target: control.ModeEnforce, RequestID: "activate"}, SignedBinding: []byte("binding")}
		for _, phase := range []controljournal.OwnerState{controljournal.OwnerPrepared, controljournal.OwnerCommitted, controljournal.OwnerReleased} {
			op.Phase = phase
			if phase == controljournal.OwnerReleased {
				op.Authorization = []byte("authorized")
			}
			for range 2 {
				require.NoError(t, api.applyCommandOperation(ctx, op, func(commandOperation) error { return nil }))
			}
		}
	}
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(sys, db, plan, "active", time.Now().UTC(), nil)
	require.NoError(t, err)
	for _, row := range []any{&commandIdentity{}, &commandRelease{}, &dispatchGate{}} {
		var tenants []string
		require.NoError(t, db.Model(row).Pluck("tenant_id", &tenants).Error)
		require.Equal(t, []string{"peer"}, tenants)
	}
}

func TestClaimsV20CDDispatchNonceAndCoverage(t *testing.T) {
	// Exercise the 107 writer before 110 makes a reservation mandatory.
	api := postgresApiThrough(t, "dcclaimscoverage107", bridgeMigrations(t)+2)
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec(`SET search_path="command-delivery",pg_catalog;
INSERT INTO commands (tenant_id,token,name,status,device_token,created_at,origin_class)
 SELECT 't','c'||n,'reboot',s,'pump',now(),'SCHEDULE' FROM unnest(ARRAY['QUEUED','HELD','PARKED','SENT']) WITH ORDINALITY q(s,n);
PREPARE legacy AS UPDATE commands SET status='SENT',dispatch_nonce='old' WHERE tenant_id='t' AND token='c1';
INSERT INTO control_activation_identities VALUES ('t',1,0,0,0,17,3,'a','ENFORCE',sha256('binding'),'RELEASED',now(),now(),now());
INSERT INTO control_activation_releases VALUES ('t',1,0,0,0,17,3,'a','ENFORCE',sha256('binding'),sha256('release'),'release',now());
INSERT INTO control_admission_policies VALUES ('t','ENFORCE','ENFORCE',3,now(),17);
EXECUTE legacy;
DO $$
BEGIN
 BEGIN
 INSERT INTO commands (tenant_id,token,name,status,device_token) VALUES ('t','try','a','QUEUED','p');
 RAISE EXCEPTION 'legacy enqueue';
 EXCEPTION WHEN serialization_failure THEN NULL; END;
 BEGIN
 INSERT INTO command_batches (tenant_id,token,name,target_kind,allow_partial,resolved,accepted) VALUES ('t','b','a','LIST',false,1,1);
 RAISE EXCEPTION 'legacy batch';
 EXCEPTION WHEN serialization_failure THEN NULL; END;
 IF EXISTS (SELECT FROM commands WHERE token='c1' AND status='SENT') THEN RAISE EXCEPTION 'legacy grant'; END IF;
END;
$$;
SELECT set_config('dc.control_enqueue',jsonb_build_array('t',17,3,'direct','direct')::text,true);
INSERT INTO commands (tenant_id,token,name,status,device_token) VALUES ('t','direct','a','QUEUED','p');
SELECT set_config('dc.control_enqueue',jsonb_build_array('t',17,3,'batch','b')::text,true);
INSERT INTO command_batches (tenant_id,token,name,target_kind,allow_partial,resolved,accepted) VALUES ('t','b','a','LIST',false,1,1);
INSERT INTO commands (tenant_id,token,name,status,device_token,batch_id,batch_token)
SELECT 't','child','a','HELD','p',id,token FROM command_batches WHERE token='b';
INSERT INTO command_control_floors VALUES ('t',0,0,'PRESENT',1,0,0,now(),now());
INSERT INTO command_control_verdicts
 SELECT 't',0,0,id,token,created_at,status,dispatch_nonce,device_token,name,origin_class,'DIRECT','',1,0,0,
 now(), now()+interval '2s', jsonb_build_object('ObservedAt',now(),'ValidUntil',now()+interval '2s','Result','ADMITTED',
 'Generation',1,'FloorCoverageEpoch',0,'CoverageEpoch','a','DeviceCoverage',jsonb_build_object('Device',1,'Generation',1))::text,17,3
 FROM commands WHERE token IN ('c1','c2','c3','c4');
`).Error)
	var available bool
	require.NoError(t, db.Raw("SELECT pg_try_advisory_xact_lock(hashtext('t'), hashtext('pump'))").Scan(&available).Error)
	require.False(t, available, "the very first verdict insert must serialize coverage")
	require.NoError(t, tx.Exec(`SELECT set_config('dc.dispatch_nonce','new',true);
DO $$
BEGIN
 UPDATE commands SET status='SENT',dispatch_nonce='legacy' WHERE token='c1';
 IF FOUND THEN RAISE EXCEPTION 'wrong nonce'; END IF;
 UPDATE control_activation_identities SET placement_epoch=1;
 UPDATE control_activation_releases SET placement_epoch=1;
 UPDATE commands SET status='SENT',dispatch_nonce='new' WHERE token='c1';
 IF FOUND THEN RAISE EXCEPTION 'wrong placement'; END IF;
 UPDATE control_activation_identities SET placement_epoch=0;
 UPDATE control_activation_releases SET placement_epoch=0;
 INSERT INTO purged_tenants VALUES ('t', now()-interval '1 day',now()-interval '1 day',now()-interval '1 hour');
 UPDATE control_activation_identities SET erasure_epoch=(extract(epoch FROM now()-interval '1 day')*1000000)::bigint;
 UPDATE control_activation_releases SET erasure_epoch=(extract(epoch FROM now()-interval '1 day')*1000000)::bigint;
 UPDATE commands SET status='SENT',dispatch_nonce='new' WHERE token='c1';
 IF FOUND THEN RAISE EXCEPTION 'wrong erasure'; END IF;
 DELETE FROM purged_tenants WHERE token='t';
 UPDATE control_activation_identities SET erasure_epoch=0;
 UPDATE control_activation_releases SET erasure_epoch=0;
 UPDATE command_control_verdicts SET decision=jsonb_set(decision::jsonb,'{Result}','"WOULD_REFUSE"')::text WHERE token='c1';
 UPDATE commands SET status='SENT',dispatch_nonce='new' WHERE token='c1';
 IF FOUND THEN RAISE EXCEPTION 'held grant'; END IF;
 UPDATE command_control_verdicts SET decision=jsonb_set(decision::jsonb,'{Result}','"ADMITTED"')::text WHERE token='c1';
 UPDATE command_control_floors SET synced_at=now()-interval '2s';
 UPDATE commands SET status='SENT',dispatch_nonce='new' WHERE token='c1';
 IF FOUND THEN RAISE EXCEPTION 'stale grant'; END IF;
 UPDATE command_control_floors SET synced_at=now();
 UPDATE command_control_verdicts SET decision=jsonb_set(decision::jsonb,'{CoverageEpoch}','"b"')::text WHERE token='c2';
 UPDATE commands SET status='SENT',dispatch_nonce='new' WHERE token='c1';
 IF FOUND THEN RAISE EXCEPTION 'peer grant'; END IF;
 UPDATE command_control_verdicts SET decision=jsonb_set(decision::jsonb,'{CoverageEpoch}','"a"')::text WHERE token='c2';
 UPDATE commands SET status='SENT',dispatch_nonce='new' WHERE token in ('c1','c2','c3','c4');
 IF (SELECT count(*) FROM commands WHERE dispatch_nonce='new') <> 4 THEN RAISE EXCEPTION 'good grant'; END IF;
 BEGIN
 UPDATE commands SET dispatch_nonce='next' WHERE token='c4';
 RAISE EXCEPTION 'confirmation';
 EXCEPTION WHEN serialization_failure THEN NULL; END;
 UPDATE commands SET delivered_time=now() WHERE token='c4';
 IF NOT FOUND THEN RAISE EXCEPTION 'ack'; END IF;
END;
$$;
`).Error)
}

func TestDispatchGatePostgresWriterAndDrain(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchgate")
	sys := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.Exec(`TRUNCATE command_dispatch_gates, command_dispatch_reservations, control_handoff_receipts,
 command_control_verdicts, command_control_floors, control_activation_identities, control_activation_releases,
 control_activation_stages, control_admission_policies, purged_tenants`).Error)
	f := newDispatchFixture(t)
	api.commandBoundary = f.API.commandBoundary
	f.API = api
	f.db = api.RDB.DB(f.ctx)
	cmd := pgCommand(t, api, f.ctx, "command", "pump", CommandQueued, time.Time{}, time.Time{}, "")
	require.NoError(t, sys.Exec(`INSERT INTO control_admission_policies VALUES ('acme','ENFORCE','ENFORCE',3,now(),17)`).Error)
	installReleasedCommandOwner(t, f.db, 17, 3)
	require.NoError(t, f.db.Create(&f.gate).Error)
	send := f.reserve(t)
	nonce := send.Body.Attempts[0].WinningNonce
	// A fresh, matching verdict and even the predecessor's transaction
	// marker are insufficient to confirm an existing broker grant.
	old := sys.Begin()
	require.NoError(t, old.Error)
	defer old.Rollback()
	require.NoError(t, old.Exec(`UPDATE command_control_verdicts SET status='SENT',dispatch_nonce=? WHERE command_id=?`, nonce, cmd.ID).Error)
	require.NoError(t, old.Exec("SELECT set_config('dc.dispatch_nonce','legacy',true)").Error)
	require.ErrorContains(t, old.Exec("UPDATE commands SET dispatch_nonce='legacy' WHERE id=?", cmd.ID).Error,
		"dispatch confirmation requires admission")
	require.NoError(t, old.Rollback().Error)
	_, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	_, err = f.Seal(f.ctx, f.seal)
	require.ErrorIs(t, err, ErrDrainPending)
	require.Error(t, sys.Exec("DELETE FROM command_dispatch_reservations WHERE tenant_id='acme'").Error)
	require.NoError(t, inspectHandoffGuard(sys))
	require.Equal(t, h.InFlight, func() h.AttemptState {
		var r dispatchReservation
		require.NoError(t, f.db.Take(&r).Error)
		return r.State
	}())
}

// pgDispatchFixture queues one command per token, then provisions an ENFORCE
// tenant whose dispatch gate is open, on its own database. Commands are queued
// first: once the tenant enforces, the enqueue guard requires admission.
func pgDispatchFixture(t *testing.T, database string, tokens ...string) (*dispatchFixture, *gorm.DB, []h.Envelope[h.ReserveRequest]) {
	t.Helper()
	return pgDispatchFixtureSeeded(t, database, nil, tokens...)
}

// pgDispatchFixtureSeeded also runs seed while the queued commands may still change.
func pgDispatchFixtureSeeded(t *testing.T, database string, seed func(*dispatchFixture), tokens ...string) (*dispatchFixture, *gorm.DB, []h.Envelope[h.ReserveRequest]) {
	t.Helper()
	api := newPostgresApiOn(t, database)
	sys := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.Exec(`TRUNCATE command_dispatch_gates, command_dispatch_reservations, control_handoff_receipts,
 command_control_verdicts, command_control_floors, control_activation_identities, control_activation_releases,
 control_activation_stages, control_admission_policies, purged_tenants`).Error)
	f := newDispatchFixture(t)
	api.commandBoundary = f.API.commandBoundary
	f.API = api
	f.db = api.RDB.DB(f.ctx)
	requests := make([]h.Envelope[h.ReserveRequest], len(tokens))
	for n, token := range tokens {
		cmd := pgCommand(t, api, f.ctx, token, "pump", CommandQueued, time.Time{}, time.Time{}, "")
		requests[n] = f.request
		requests[n].Body.CommandToken = cmd.Token
		requests[n].Body.Binding = f.gate.binding(uuid.NewString())
	}
	if seed != nil {
		seed(f)
	}
	require.NoError(t, sys.Exec(`INSERT INTO control_admission_policies VALUES ('acme','ENFORCE','ENFORCE',3,now(),17)`).Error)
	installReleasedCommandOwner(t, f.db, 17, 3)
	require.NoError(t, f.db.Create(&f.gate).Error)
	return f, sys, requests
}

// waitForLockWaiters returns once n sessions of this database wait on a
// lock: the reservations under test have reached a serialization point.
func waitForLockWaiters(t *testing.T, db *gorm.DB, n int64) {
	t.Helper()
	require.Eventually(t, func() bool {
		var waiting int64
		err := db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting).Error
		return err == nil && waiting >= n
	}, 10*time.Second, 10*time.Millisecond)
}

// The gate row is the serialization point for the reservation caps. Two
// reservations for one device count the unresolved attempts under the gate
// lock, so only one of them can take the last per-device slot. Without the
// lock both count the same fifteen rows and both commit.
func TestDispatchGatePostgresLockSerializesDeviceCap(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcdispatchcap", "cap-0", "cap-1")
	for n := range h.MaxPerDevice - 1 {
		require.NoError(t, sys.Exec(`INSERT INTO command_dispatch_reservations
 (tenant_id,incarnation,request_id,reservation_id,winning_nonce,sequence,command_id,device,attempt,original,state,start_before)
 VALUES ('acme',1,?,?,?,1,?,'pump','{}','{}','RESERVED',now()+interval '1 hour')`,
			uuid.NewString(), uuid.NewString(), uuid.NewString(), 100000+n).Error)
	}
	// Hold the gate as a concurrent transition would, then release both
	// reservations against it at once.
	blocker := sys.Begin()
	require.NoError(t, blocker.Error)
	defer blocker.Rollback()
	require.NoError(t, blocker.Exec(`SELECT 1 FROM command_dispatch_gates WHERE tenant_id = 'acme' FOR UPDATE`).Error)
	// Both reads observe one DM snapshot, so neither defers to the other's
	// observation and only the gate can serialize the count.
	f.observedAt = time.Now().UTC().Truncate(time.Microsecond)
	results := make(chan error, len(requests))
	for _, in := range requests {
		go func() {
			_, err := f.ReserveDispatch(f.ctx, in)
			results <- err
		}()
	}
	waitForLockWaiters(t, sys, int64(len(requests)))
	require.NoError(t, blocker.Commit().Error)
	won := 0
	for range requests {
		select {
		case err := <-results:
			if err == nil {
				won++
			}
		case <-time.After(30 * time.Second):
			t.Fatal("a reservation did not finish")
		}
	}
	var unresolved int64
	require.NoError(t, sys.Model(&dispatchReservation{}).Where("tenant_id = 'acme' AND device = 'pump' AND state IN ?",
		[]h.AttemptState{h.Reserved, h.InFlight, h.Unknown}).Count(&unresolved).Error)
	require.Equal(t, 1, won, "exactly one reservation may take the last per-device slot")
	require.EqualValues(t, h.MaxPerDevice, unresolved)
}

// An owner step holds the tenant's activation lock and then reads the gate.
// A reservation must queue behind it rather than hold the gate while it
// waits for that lock in the dispatch guard, which would deadlock.
func TestDispatchGatePostgresActivationLockOrder(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcdispatchorder", "order")
	in := requests[0]
	owner := sys.Begin()
	require.NoError(t, owner.Error)
	defer owner.Rollback()
	require.NoError(t, owner.Exec("SELECT pg_advisory_xact_lock(hashtextextended('acme', 20270405000106))").Error)
	done := make(chan error, 1)
	go func() {
		_, err := f.ReserveDispatch(f.ctx, in)
		done <- err
	}()
	waitForLockWaiters(t, sys, 1)
	require.NoError(t, owner.Exec("SET LOCAL lock_timeout = '5s'").Error)
	require.NoError(t, owner.Exec(`SELECT 1 FROM command_dispatch_gates WHERE tenant_id = 'acme' FOR UPDATE`).Error,
		"the owner step waited on a reservation that holds the gate")
	require.NoError(t, owner.Commit().Error)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the reservation did not finish")
	}
}
