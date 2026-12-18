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
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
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
	require.NoError(t, db.Exec(`TRUNCATE control_activation_identities, control_activation_releases,
		control_activation_stages, control_admission_policies, purged_tenants`).Error)
	for _, tenant := range []string{"active", "peer"} {
		ctx := core.WithTenant(t.Context(), tenant)
		op := commandOperation{Binding: controljournal.ActivationBinding{TenantId: tenant, Incarnation: 1, ErasureEpoch: new(int64),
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
	for _, row := range []any{&commandIdentity{}, &commandRelease{}} {
		var tenants []string
		require.NoError(t, db.Model(row).Pluck("tenant_id", &tenants).Error)
		require.Equal(t, []string{"peer"}, tenants)
	}
}

func TestClaimsV20CDDispatchNonceAndCoverage(t *testing.T) {
	api := newPostgresApiOn(t, "dcclaimscoverage")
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
