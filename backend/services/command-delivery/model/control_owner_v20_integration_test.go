// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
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
		require.NoError(t, NewShadowHandoffsSchema().Migrate(tx))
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
	require.NoError(t, db.Exec(`TRUNCATE command_shadow_publishers, command_shadow_boots, command_dispatch_gates, command_dispatch_reservations, control_handoff_receipts, control_activation_identities, control_activation_releases,
		control_activation_stages, control_admission_policies, purged_tenants`).Error)
	for _, tenant := range []string{"active", "peer"} {
		ctx := core.WithTenant(t.Context(), tenant)
		op := commandOperation{DMErasureEpoch: new(int64), Binding: controljournal.ActivationBinding{TenantId: tenant, Incarnation: 1, ErasureEpoch: new(int64),
			Epoch: 17, Revision: 3, Target: control.ModeEnforce, RequestID: "activate"}, Deadline: time.Now().Add(time.Minute)}
		for _, phase := range []controljournal.OwnerState{controljournal.OwnerPrepared, controljournal.OwnerCommitted, controljournal.OwnerReleased} {
			op.Phase = phase
			if phase == controljournal.OwnerReleased {
				op.Authorization = []byte("authorized")
			}
			for range 2 {
				_, err := api.applyCommandOperation(ctx, op)
				require.NoError(t, err)
			}
		}
	}
	registerTestBoot(t, api, "cd", "v2")
	active := core.WithTenant(t.Context(), "active")
	claim, leave, err := api.EnterShadowSend(active)
	require.NoError(t, err)
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(sys, db, plan, "active", time.Now().UTC(), nil)
	require.NoError(t, err)
	var exempt bool
	for _, e := range plan.OfClass(tenantpurge.ClassExempt) {
		if e.Table.Schema == "command-delivery" && e.Table.Name == "command_shadow_boots" {
			exempt = true
		}
	}
	require.True(t, exempt)
	require.ErrorContains(t, api.shadowClear(sys, nil), api.shadow.boot.BootID)
	require.Same(t, claim.Value(shadowClaimKey{}), api.shadow.count("active"))
	require.Error(t, api.StopShadowSends(sys))
	leave()
	require.NoError(t, api.StopShadowSends(sys))
	for _, row := range []any{&commandIdentity{}, &commandRelease{}, &dispatchGate{}} {
		var tenants []string
		require.NoError(t, db.Model(row).Pluck("tenant_id", &tenants).Error)
		require.Equal(t, []string{"peer"}, tenants)
	}
}

// The enqueue guard keeps nothing between statements, so each insert is judged
// against the tenant's record as it stands. Every planted guard breaks exactly
// the cases named beside it.
func TestClaimsV20CDEnqueueJudgesEveryTenantAndStatement(t *testing.T) {
	api := newPostgresApiOn(t, "dcclaimsenqueue")
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	const (
		oneStatement = "second tenant in one statement"
		oneTx        = "second tenant in one transaction"
		sameTx       = "record created after an insert in the same transaction"
		savepoint    = "insert rolled back to a savepoint releases the fence"
		pooled       = "next transaction on the same connection"
		waits        = "activation waits for an open insert"
		visible      = "activation committed between the rows and the trigger"
	)
	// Fires before the guard, so a case can stop an insert whose rows are in.
	require.NoError(t, db.Exec(`CREATE FUNCTION "command-delivery".aa_pause() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF current_setting('dc.pause', true) = 'on' THEN PERFORM pg_advisory_xact_lock(4, 2); END IF;
 RETURN NULL;
END $$;
CREATE TRIGGER aa_pause AFTER INSERT ON "command-delivery".commands FOR EACH STATEMENT EXECUTE FUNCTION "command-delivery".aa_pause()`).Error)
	first := strings.Replace(enqueueSourceV20, "FROM inserted ORDER BY tenant_id LOOP", "FROM inserted ORDER BY tenant_id LIMIT 1 LOOP", 1)
	unfenced := strings.Replace(enqueueSourceV20, "PERFORM pg_advisory_xact_lock_shared(", "PERFORM abs(", 1)
	session := strings.Replace(enqueueSourceV20, "pg_advisory_xact_lock_shared(", "pg_advisory_lock_shared(", 1)
	remembers := strings.NewReplacer(
		"BEGIN\n  FOR", "BEGIN\n  IF current_setting('dc.plant', true) = 'open' THEN RETURN NULL; END IF;\n  FOR",
		"CONTINUE WHEN unguarded;", "IF unguarded THEN PERFORM set_config('dc.plant', 'open', false); CONTINUE; END IF;",
	).Replace(enqueueSourceV20)
	for _, tc := range []struct {
		name, source string
		broken       []string
		volatility   string
	}{
		{"shipped", enqueueSourceV20, nil, "VOLATILE"},
		{"marked stable", enqueueSourceV20, []string{visible}, "STABLE"},
		{"only the first tenant", first, []string{oneStatement}, "VOLATILE"},
		{"no fence", unfenced, []string{savepoint, waits}, "VOLATILE"},
		{"fence outlives its transaction", session, []string{savepoint, waits}, "VOLATILE"},
		{"answer remembered on the connection", remembers, []string{oneTx, sameTx, pooled}, "VOLATILE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.broken == nil, tc.source == enqueueSourceV20 && tc.volatility == "VOLATILE")
			require.NoError(t, db.Exec(`CREATE OR REPLACE FUNCTION "command-delivery".dc_require_control_enqueue() RETURNS trigger
LANGUAGE plpgsql `+tc.volatility+` AS $control$`+tc.source+`$control$`).Error)
			insert := func(tx *gorm.DB, tenants ...string) error {
				return tx.Exec(`INSERT INTO "command-delivery".commands (tenant_id,token,name,status,device_token)
					SELECT x, gen_random_uuid(), 'reboot', 'QUEUED', 'pump' FROM unnest(string_to_array(?, ',')) x`, strings.Join(tenants, ",")).Error
			}
			prepare := func(tx *gorm.DB, tenant string) {
				require.NoError(t, tx.Exec(`INSERT INTO "command-delivery".control_activation_stages VALUES (?,17,3)`, tenant).Error)
			}
			fenceFree := func(tenant string) (free bool) {
				require.NoError(t, db.Raw("SELECT pg_try_advisory_xact_lock(hashtextextended(?, 20270405000106))", tenant).Scan(&free).Error)
				return free
			}
			refused := func(err error) bool {
				return err != nil && strings.Contains(err.Error(), "command enqueue requires admission")
			}
			id := strings.ReplaceAll(tc.name, " ", "-")
			open, late, guarded := "a-open-"+id, "b-late-"+id, "c-guarded-"+id
			prepare(db, guarded)
			cases := map[string]func(conn *gorm.DB) bool{
				oneStatement: func(conn *gorm.DB) bool { return refused(insert(conn, open, guarded)) },
				oneTx: func(conn *gorm.DB) (held bool) {
					_ = conn.Transaction(func(tx *gorm.DB) error {
						require.NoError(t, insert(tx, open))
						err := insert(tx, guarded)
						held = refused(err)
						return err
					})
					return held
				},
				sameTx: func(conn *gorm.DB) (held bool) {
					_ = conn.Transaction(func(tx *gorm.DB) error {
						require.NoError(t, insert(tx, open+"-tx"))
						prepare(tx, open+"-tx")
						err := insert(tx, open+"-tx")
						held = refused(err)
						return err
					})
					return held
				},
				savepoint: func(conn *gorm.DB) (held bool) {
					_ = conn.Transaction(func(tx *gorm.DB) error {
						require.NoError(t, tx.SavePoint("first").Error)
						require.NoError(t, insert(tx, late))
						held = !fenceFree(late)
						require.NoError(t, tx.RollbackTo("first").Error)
						held = held && fenceFree(late)
						prepare(db, late)
						err := insert(tx, late)
						held = held && refused(err)
						return err
					})
					return held
				},
				pooled: func(conn *gorm.DB) bool {
					require.NoError(t, conn.Transaction(func(tx *gorm.DB) error { return insert(tx, open+"-next") }))
					prepare(db, open+"-next")
					return refused(conn.Transaction(func(tx *gorm.DB) error { return insert(tx, open+"-next") }))
				},
				waits: func(conn *gorm.DB) (held bool) {
					require.NoError(t, conn.Transaction(func(tx *gorm.DB) error {
						err := insert(tx, open+"-wait")
						held = !fenceFree(open + "-wait")
						return err
					}))
					return held && fenceFree(open+"-wait")
				},
			}
			cases[visible] = func(conn *gorm.DB) bool {
				tenant := open + "-seen"
				gate := db.Begin()
				require.NoError(t, gate.Error)
				defer gate.Rollback()
				require.NoError(t, gate.Exec("SELECT pg_advisory_xact_lock(4, 2)").Error)
				require.NoError(t, conn.Exec("SELECT set_config('dc.pause', 'on', false)").Error)
				done := make(chan error, 1)
				go func() { done <- insert(conn, tenant) }()
				require.Eventually(t, func() (paused bool) {
					err := gate.Raw(`SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory'
						AND classid = 4 AND objid = 2 AND NOT granted)`).Scan(&paused).Error
					return err == nil && paused
				}, 10*time.Second, 5*time.Millisecond)
				prepare(db, tenant)
				require.NoError(t, gate.Commit().Error)
				return refused(<-done)
			}
			var broken []string
			for name, run := range cases {
				require.NoError(t, db.Connection(func(conn *gorm.DB) error {
					conn = conn.Session(&gorm.Session{}) // one refusal must not fail the next call
					if !run(conn) {
						broken = append(broken, name)
					}
					return conn.Exec("SELECT pg_advisory_unlock_all(), set_config('dc.plant', '', false), set_config('dc.pause', '', false)").Error
				}))
			}
			require.ElementsMatch(t, tc.broken, broken)
		})
	}
}

// Every statement shape that writes these tables reaches the guard with its new
// rows. COPY is not here because nothing uses it on them.
func TestClaimsV20CDEveryInsertShapeIsJudged(t *testing.T) {
	api := newPostgresApiOn(t, "dcclaimsshapes")
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	ctx := machineryCtx(core.WithTenant(t.Context(), "staged"))
	create := func(token string) (*Command, error) {
		return api.CreateCommand(ctx, &CommandCreateRequest{Token: token, DeviceToken: "pump", Name: "reboot"})
	}
	original, err := create("original")
	require.NoError(t, err)
	_, err = api.CreateCommandBatch(ctx, batchRequest("first", []string{"pump"}))
	require.NoError(t, err)
	require.NoError(t, db.Exec(`INSERT INTO "command-delivery".control_activation_stages VALUES ('staged',17,3)`).Error)
	count := func() (n int64) {
		require.NoError(t, db.Raw(`SELECT (SELECT count(*) FROM "command-delivery".commands) + (SELECT count(*) FROM "command-delivery".command_batches)`).Scan(&n).Error)
		return n
	}
	before := count()

	const into = `INSERT INTO "command-delivery".commands (tenant_id,token,name,status,device_token) `
	for name, stmt := range map[string]string{
		"several rows, the last guarded": into + `VALUES ('free','a','x','QUEUED','p'),('free','b','x','QUEUED','p'),('staged','c','x','QUEUED','p')`,
		"insert select":                  into + `SELECT 'staged','d'||n,'x','QUEUED','p' FROM generate_series(1,3) n`,
		"on conflict do nothing":         into + `VALUES ('staged','original','x','QUEUED','p'),('staged','e','x','QUEUED','p') ON CONFLICT DO NOTHING`,
		"on conflict do update": into + `VALUES ('staged','original','x','QUEUED','p'),('staged','f','x','QUEUED','p')
			ON CONFLICT (tenant_id, token) WHERE deleted_at IS NULL DO UPDATE SET updated_at = now()`,
	} {
		require.ErrorContains(t, db.Exec(stmt).Error, "command enqueue requires admission", name)
	}
	// This build makes the previous release's calls while enforcement is off.
	_, err = create("new")
	require.ErrorContains(t, err, "command enqueue requires admission")
	_, err = api.CreateCommandBatch(ctx, batchRequest("second", []string{"pump"}))
	require.ErrorContains(t, err, "command enqueue requires admission")
	require.Equal(t, before, count(), "a refusal undoes its whole statement")

	// A replay writes nothing, so there is nothing to refuse: the caller gets the
	// first result, whether the lookup or the insert finds it.
	again, err := create("original")
	require.NoError(t, err)
	require.Equal(t, original.ID, again.ID)
	replay := db.Exec(into + `VALUES ('staged','original','x','QUEUED','p') ON CONFLICT DO NOTHING`)
	require.NoError(t, replay.Error)
	require.Zero(t, replay.RowsAffected)
	require.Equal(t, before, count())
}

// An activation step holds the fence and then wants the policy or stage row.
// Whoever waits for something behind that fence must not hold those rows.
func TestClaimsV20CDWaitersHoldNoActivationRow(t *testing.T) {
	api := newPostgresApiOn(t, "dcclaimswaiters")
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	tenant := core.WithTenant(t.Context(), "w")
	require.NoError(t, db.Exec(`INSERT INTO "command-delivery".control_admission_policies (tenant_id,requested,effective,revision) VALUES ('w','INHERIT','SHADOW',1);
INSERT INTO "command-delivery".control_activation_stages VALUES ('w',17,3)`).Error)
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionContinue
	}
	waiting := func(t *testing.T, holder *gorm.DB) {
		t.Helper()
		require.Eventually(t, func() (blocked bool) {
			err := holder.Raw("SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))").Scan(&blocked).Error
			return err == nil && blocked
		}, 10*time.Second, 5*time.Millisecond)
	}
	for _, tc := range []struct {
		name, hold, row string
		run             func() error
	}{
		{"enqueue", "SELECT pg_advisory_xact_lock(hashtextextended('w', 20270405000106))", "control_admission_policies", func() error {
			_, err := api.commandActivation(api.RDB.DB(tenant))
			return err
		}},
		{"drain", `LOCK TABLE "command-delivery".commands IN ROW EXCLUSIVE MODE`, "control_activation_stages", func() error {
			_, _, err := api.CommandGrantsClear(tenant, control.PolicyStamp{Tenant: "w", Epoch: 17, Revision: 3})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			holder := db.Begin()
			require.NoError(t, holder.Error)
			defer holder.Rollback()
			require.NoError(t, holder.Exec(tc.hold).Error)
			done := make(chan error, 1)
			go func() { done <- tc.run() }()
			waiting(t, holder)
			require.NoError(t, db.Exec(`SELECT 1 FROM "command-delivery".`+tc.row+` WHERE tenant_id = 'w' FOR UPDATE NOWAIT`).Error)
			require.NoError(t, holder.Commit().Error)
			require.ErrorIs(t, <-done, errControlDeferred)
		})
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
DO $$
BEGIN
 INSERT INTO commands (tenant_id,token,name,status,device_token,batch_id,batch_token)
 SELECT 't','mixed'||n,'a','HELD','q',CASE WHEN n=1 THEN id END,CASE WHEN n=1 THEN token END
 FROM command_batches, generate_series(1,2) n WHERE token='b';
 RAISE EXCEPTION 'one admitted row covered another';
EXCEPTION WHEN serialization_failure THEN NULL;
END;
$$;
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
	api.qualifyAdapterSites = true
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
	// An erasure is held, and says by which attempt.
	for _, table := range []string{"command_dispatch_reservations", "command_dispatch_gates"} {
		require.ErrorContains(t, sys.Exec("DELETE FROM "+table+" WHERE tenant_id='acme'").Error,
			h.PurgeHeldReason+": request "+send.Body.Attempts[0].Request.Binding.RequestID)
	}
	rearm := sys.Exec("UPDATE commands SET status='QUEUED' WHERE id=?", cmd.ID)
	require.NoError(t, rearm.Error)
	require.Zero(t, rearm.RowsAffected, "an unresolved command returned to the queue")
	require.NoError(t, inspectHandoffGuard(sys))
	require.Equal(t, h.InFlight, func() h.AttemptState {
		var r dispatchReservation
		require.NoError(t, f.db.Take(&r).Error)
		return r.State
	}())
	// Once drained, the purge may take the closed gate. It sends no decision.
	f.settle(t, send, h.ConfirmedHandoff, testDigest(send))
	_, err = f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
	plan, err := tenantpurge.Classify(core.WithSystemContext(t.Context()), sys)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(core.WithSystemContext(t.Context()), sys, plan, "acme", time.Now().UTC(), nil)
	require.NoError(t, err)
	var left int64
	require.NoError(t, sys.Model(&dispatchGate{}).Count(&left).Error)
	require.Zero(t, left)
}

// The store, not only the model, keeps a refused command out of the queue.
func TestDispatchGatePostgresRejectedStaysSent(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcdispatchrejected", "refused")
	f.request = requests[0]
	send := f.adapterSend(t, h.LPWAN, h.SiteLPWAN)
	a := send.Body.Attempts[0]
	require.ErrorContains(t, sys.Exec("UPDATE command_dispatch_reservations SET state='HANDED_OFF', rejected=true WHERE winning_nonce=?", a.WinningNonce).Error,
		"dispatch_rejected_send")
	f.refuse(t, send)
	for _, status := range []CommandStatus{CommandQueued, CommandHeld, CommandParked} {
		rearm := sys.Exec("UPDATE commands SET status=? WHERE id=?", status.String(), a.CommandID)
		require.NoError(t, rearm.Error)
		require.Zero(t, rearm.RowsAffected, "a refused command became %s", status)
	}
	_, err := f.API.MarkResponse(f.ctx, a.Request.CommandToken, "pump", a.WinningNonce, false, ReachUnsent, nil, new("refused"))
	require.NoError(t, err)
	require.Equal(t, CommandFailed.String(), loadOrFail(t, f.API, f.ctx, a.CommandID).Status)
}

func TestDispatchGatePostgresRejectedThenAnswered(t *testing.T) {
	for _, answerFirst := range []bool{false, true} {
		database := map[bool]string{false: "dcdispatchsettled", true: "dcdispatchanswered"}[answerFirst]
		t.Run(database, func(t *testing.T) {
			f, _, requests := pgDispatchFixture(t, database, "refused")
			f.request = requests[0]
			f.rejectedAndAnswered(t, h.LPWAN, h.SiteLPWAN, answerFirst)
		})
	}
}

// Request IDs are uuid values here, so the page order and the cursor are theirs.
func TestDispatchGatePostgresListUnresolved(t *testing.T) {
	f, _, requests := pgDispatchFixture(t, "dcdispatchlist", "listed")
	f.request = requests[0]
	want := f.unresolvedRows(t)
	for _, limit := range []int{1, 2, h.MaxUnresolvedAttempts} {
		require.Equal(t, want, f.listAll(t, limit), "limit %d", limit)
	}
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
	api.qualifyAdapterSites = true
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
			} else {
				require.ErrorIs(t, err, errControlDeferred)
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

// The live confirmation and the HTTP re-pull both reserve from SENT, and a
// re-pull that never began goes back to its earlier hand-out. All of it runs
// through the real dispatch guard.
func TestDispatchGatePostgresSentPaths(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcdispatchsent", "confirm", "repull")
	f.lapse = func(t *testing.T, id uint) {
		require.NoError(t, sys.Transaction(func(tx *gorm.DB) error {
			// Age the row as time would. No writer can do this.
			return errors.Join(tx.Exec("ALTER TABLE commands DISABLE TRIGGER dc_enforce_dispatch_control_v2").Error,
				tx.Exec("UPDATE commands SET sent_time = now() - interval '2 hours' WHERE id = ?", id).Error,
				tx.Exec("ALTER TABLE commands ENABLE ALWAYS TRIGGER dc_enforce_dispatch_control_v2").Error)
		}))
	}
	f.request = requests[0]
	broker := f.reserve(t)
	_, err := f.BeginSend(f.ctx, broker)
	require.NoError(t, err)
	f.settle(t, broker, h.ConfirmedHandoff, testDigest(broker))
	f.at(h.LPWAN, h.SiteLPWAN)
	f.request.Body.Binding.RequestID = uuid.NewString()
	f.request.Body.PreviousNonce = broker.Body.Attempts[0].WinningNonce
	confirm := f.reserve(t)
	_, err = f.BeginSend(f.ctx, confirm)
	require.NoError(t, err)
	f.settle(t, confirm, h.DefinitiveNoSend, testDigest(confirm))
	require.Equal(t, CommandQueued.String(), loadOrFail(t, f.API, f.ctx, confirm.Body.Attempts[0].CommandID).Status)

	f.request = requests[1]
	before, send := f.repull(t)
	nonce := send.Body.Attempts[0].WinningNonce
	undo := "UPDATE commands SET sent_time = ?, delivery_attempts = 1 WHERE id = ?"
	require.ErrorContains(t, sys.Exec(undo, before.SentTime, before.ID).Error, "dispatch confirmation requires admission",
		"only the transaction that records the outcome may restore the hand-out")
	require.Error(t, sys.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("UPDATE command_dispatch_reservations SET state='NOT_SENT' WHERE winning_nonce = ?", nonce).Error; err != nil {
			return err
		}
		return tx.Exec(undo, time.Now(), before.ID).Error
	}), "to exactly the state before it")
	f.settle(t, send, h.DefinitiveNoSend, h.Digest{})
	after := loadOrFail(t, f.API, f.ctx, before.ID)
	require.Equal(t, CommandSent.String(), after.Status)
	require.True(t, before.SentTime.Time.Equal(after.SentTime.Time))
	require.Equal(t, before.DeliveryAttempts, after.DeliveryAttempts)
	require.Equal(t, nonce, after.DispatchNonce.String)
	require.ErrorContains(t, sys.Exec("UPDATE commands SET sent_time = ?, delivery_attempts = 0 WHERE id = ?", before.SentTime, before.ID).Error,
		"dispatch confirmation requires admission", "the recorded outcome refunded a second attempt later")
}

// A cancellation locks a batch's commands in id order. A response listing them
// the other way round must not hold one while it waits for the other.
func TestDispatchGatePostgresBeginLockOrder(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcdispatchbegin", "low", "high")
	var send h.Envelope[h.Send]
	for _, in := range requests {
		f.request = in
		f.at(h.HTTPPull, h.SiteHTTPPull)
		one := f.reserve(t)
		attempts := append(one.Body.Attempts, send.Body.Attempts...)
		send = one
		send.Body.Attempts = attempts
	}
	require.Greater(t, send.Body.Attempts[0].CommandID, send.Body.Attempts[1].CommandID)
	cancel := sys.Begin()
	require.NoError(t, cancel.Error)
	defer cancel.Rollback()
	require.NoError(t, cancel.Exec("SELECT 1 FROM commands WHERE token = 'low' FOR UPDATE").Error)
	done := make(chan error, 1)
	go func() {
		_, err := f.BeginSend(f.ctx, send)
		done <- err
	}()
	waitForLockWaiters(t, sys, 1)
	require.NoError(t, cancel.Exec("SELECT 1 FROM commands WHERE token = 'high' FOR UPDATE NOWAIT").Error,
		"the begin holds a later command while it waits for an earlier one")
	require.NoError(t, cancel.Rollback().Error)
	select {
	case err := <-done:
		// A slow machine may use up the start budget. Nothing else may refuse it.
		if err != nil {
			require.ErrorIs(t, err, errControlDeferred)
			for _, a := range send.Body.Attempts {
				if !a.StartBefore.After(time.Now()) {
					return
				}
			}
			t.Fatal("the begin was refused inside its start budget")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the begin did not finish")
	}
}

// A reopening deletes a tenant's verdicts in no particular order, so the
// expiry sweep must not wait for one while it holds another.
func TestDispatchGatePostgresExpirySkipsLockedVerdicts(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcdispatchexpiry", "held", "free")
	scaleJournal(t, f.API)
	for _, in := range requests {
		f.request = in
		f.reserve(t)
	}
	require.NoError(t, sys.Exec("UPDATE command_control_verdicts SET refresh_after = now() - interval '1 hour'").Error)
	reopen := sys.Begin()
	require.NoError(t, reopen.Error)
	defer reopen.Rollback()
	require.NoError(t, reopen.Exec("SELECT 1 FROM command_control_verdicts WHERE token = 'held' FOR UPDATE").Error)
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	f.API.expireDispatchVerdicts(ctx, 0, time.Now())
	require.NoError(t, ctx.Err(), "the sweep waited for a locked verdict")
	var left []string
	require.NoError(t, sys.Raw("SELECT token FROM command_control_verdicts").Scan(&left).Error)
	require.Equal(t, []string{"held"}, left)
}

// batched puts the fixture's command in a batch that stop then calls off.
func batched(t *testing.T, database string) (f *dispatchFixture, sys *gorm.DB, stop func()) {
	t.Helper()
	b := CommandBatch{OriginClass: sql.NullString{String: string(control.ClassManual), Valid: true}}
	f, sys, requests := pgDispatchFixtureSeeded(t, database, func(f *dispatchFixture) {
		b.Token, b.TenantId = uuid.NewString(), "acme"
		require.NoError(t, f.db.Create(&b).Error)
		require.NoError(t, f.db.Model(&Command{}).Where("token = ?", "cancelled").UpdateColumn("batch_id", b.ID).Error)
	}, "cancelled")
	f.request = requests[0]
	return f, sys, func() {
		require.NoError(t, f.db.Model(&CommandBatch{}).Where("id = ?", b.ID).UpdateColumn("cancelled_at", time.Now()).Error)
	}
}

type batchStop struct {
	stopped bool
	err     error
}

func (f *dispatchFixture) stopBatch(id uint) chan batchStop {
	done := make(chan batchStop, 1)
	go func() {
		stopped, err := f.API.stopCancelledBatchCommand(f.ctx, "id = ?", []any{id})
		done <- batchStop{stopped, err}
	}()
	return done
}

func (f *dispatchFixture) notStopped(t *testing.T, done chan batchStop) {
	t.Helper()
	select {
	case got := <-done:
		require.NoError(t, got.err)
		require.False(t, got.stopped, "recorded as never delivered over an unresolved attempt")
	case <-time.After(30 * time.Second):
		t.Fatal("the cancel did not finish")
	}
	assertStatus(t, f.API, f.ctx, "cancelled", CommandSent)
}

// A cancel that waits for a concurrent begin must see the begin it waited for.
func TestCancelledBatchWaitsForABeginOnPostgres(t *testing.T) {
	f, sys, cancel := batched(t, "dcdispatchcancelbegin")
	send := f.reserve(t)
	id := send.Body.Attempts[0].CommandID
	cancel()
	begin := f.db.Begin()
	require.NoError(t, begin.Error)
	defer begin.Rollback()
	require.NoError(t, begin.Exec("SELECT 1 FROM commands WHERE id = ? FOR UPDATE", id).Error)
	var r dispatchReservation
	require.NoError(t, begin.Where("command_id = ?", id).Take(&r).Error)
	digest := testDigest(send)
	require.NoError(t, transitionAttempt(begin, r, h.InFlight, map[string]any{"send_hash": digest[:]}))
	done := f.stopBatch(id)
	waitForLockWaiters(t, sys, 1)
	require.NoError(t, begin.Commit().Error)
	f.notStopped(t, done)
	// Once CD has proof that nothing was sent, the command ends as cancelled.
	f.settle(t, send, h.DefinitiveNoSend, digest)
	assertStatus(t, f.API, f.ctx, "cancelled", CommandCancelled)
}

// The update's own snapshot can predate a reservation it waited for. Locking
// the command first makes the check read the attempt that reservation stored.
func TestCancelledBatchSeesTheReservationItWaitedFor(t *testing.T) {
	f, sys, cancel := batched(t, "dcdispatchcancelreserve")
	broker := f.reserve(t)
	a := broker.Body.Attempts[0]
	_, err := f.BeginSend(f.ctx, broker)
	require.NoError(t, err)
	f.settle(t, broker, h.ConfirmedHandoff, testDigest(broker))
	f.at(h.LPWAN, h.SiteLPWAN)
	f.request.Body.Binding.RequestID = uuid.NewString()
	f.request.Body.PreviousNonce = a.WinningNonce
	// The batch is called off after the reservation won, before it commits.
	var done chan batchStop
	var once atomic.Bool
	require.NoError(t, f.db.Callback().Update().After("gorm:update").Register("test:won", func(tx *gorm.DB) {
		if tx.Statement.Table == "commands" && once.CompareAndSwap(false, true) {
			cancel()
			done = f.stopBatch(a.CommandID)
			waitForLockWaiters(t, sys, 1)
		}
	}))
	f.reserve(t)
	f.notStopped(t, done)
}

// The index that allows one unresolved attempt per command is only as good as
// the states it covers.
func TestDispatchGatePostgresIndexPredicateInspected(t *testing.T) {
	_, sys, _ := pgDispatchFixture(t, "dcdispatchindex")
	tx := sys.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, inspectHandoffGuard(tx))
	require.NoError(t, tx.Exec(`DROP INDEX "command-delivery".dispatch_unresolved_command;
CREATE UNIQUE INDEX dispatch_unresolved_command ON "command-delivery".command_dispatch_reservations (tenant_id, command_id) WHERE state IN ('RESERVED','UNKNOWN')`).Error)
	require.ErrorContains(t, inspectHandoffGuard(tx), "unresolved dispatch index")
}

// A readiness read must not qualify a tenant whose gate is not at rest.
func TestDispatchGatePostgresBusyGateIsNotReady(t *testing.T) {
	f, _, requests := pgDispatchFixture(t, "dcdispatchready", "busy")
	scaleJournal(t, f.API)
	// Reads are throttled and bounded. A busy or late answer says nothing about the gate.
	read := func() (err error) {
		require.Eventually(t, func() bool {
			_, err = f.API.ControlReadiness(f.ctx, "acme")
			return !errors.Is(err, controljournal.ErrReadinessBusy) && !errors.Is(err, context.DeadlineExceeded)
		}, 30*time.Second, 50*time.Millisecond)
		return err
	}
	require.NoError(t, read())
	f.request = requests[0]
	send := f.reserve(t)
	require.ErrorIs(t, read(), errControlDeferred)
	f.settle(t, send, h.DefinitiveNoSend, h.Digest{})
	require.NoError(t, read(), "only the open attempt held readiness back")
}

// Readiness reports a damaged guard as a state beside the rest of the owner's
// evidence. The activation rig plants the same defect in a live instance.
func TestClaimsV20CDReadinessNamesTheGuard(t *testing.T) {
	api := newPostgresApiOn(t, "dcclaimsreadyguard")
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	ctx := core.WithTenant(t.Context(), "acme")
	var installed []string
	require.NoError(t, db.Raw(`SELECT tgname FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid
		WHERE c.relnamespace='"command-delivery"'::regnamespace AND NOT t.tgisinternal
		AND c.relname IN ('commands','command_batches','command_control_verdicts',
			'command_dispatch_gates','command_dispatch_reservations','control_handoff_receipts') ORDER BY 1`).Scan(&installed).Error)
	// The route inventory remains independent of the new statement guards.
	require.NoError(t, CheckControlWriterAdmission(db))
	want := append([]string(nil), commandGuardTriggers...)
	for range 6 {
		want = append(want, "dc_admit_control_writer")
	}
	require.ElementsMatch(t, installed, want)
	read := func() (controljournal.ReadinessEvidence, error) {
		// A new journal carries no spacing from the previous read.
		api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
		return api.ControlReadiness(ctx, "acme")
	}
	for _, tc := range []struct{ plant, restore, want string }{
		{"", "", controljournal.GuardArmed},
		{`ALTER TABLE "command-delivery".commands ENABLE TRIGGER dc_enforce_dispatch_control`,
			`ALTER TABLE "command-delivery".commands DISABLE TRIGGER dc_enforce_dispatch_control`, controljournal.GuardIncorrect},
		{`ALTER TRIGGER dc_require_control_enqueue ON "command-delivery".commands RENAME TO renamed`,
			`ALTER TRIGGER renamed ON "command-delivery".commands RENAME TO dc_require_control_enqueue`, controljournal.GuardMissing},
		{`ALTER TABLE "command-delivery".control_activation_releases ALTER COLUMN binding_hash DROP NOT NULL`,
			`ALTER TABLE "command-delivery".control_activation_releases ALTER COLUMN binding_hash SET NOT NULL`, controljournal.GuardIncorrect},
	} {
		if tc.plant != "" {
			require.NoError(t, db.Exec(tc.plant).Error)
		}
		got, err := read()
		if tc.restore != "" {
			require.NoError(t, db.Exec(tc.restore).Error)
		}
		require.NoError(t, err, tc.plant)
		require.Equal(t, tc.want, got.Guard, tc.plant)
		require.True(t, got.VerdictsCurrent, "the evidence read after the guard is kept")
	}

	// A statement that fails is still an error, never a damaged guard.
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	failed := tx.Exec("SELECT 1/0").Error
	require.Error(t, failed)
	state, err := controljournal.SuccessorGuardState(tx, controljournal.CommandDelivery, commandGuardTriggers, failed)
	require.ErrorIs(t, err, failed)
	require.Empty(t, state)
}

// skewDatabaseClock makes every unqualified clock_timestamp() of this process three seconds fast.
// A step that read the pod's clock instead would show it.
func skewDatabaseClock(t *testing.T, db *gorm.DB) {
	t.Helper()
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.Exec(`CREATE SCHEMA IF NOT EXISTS skew;
		CREATE OR REPLACE FUNCTION skew.clock_timestamp() RETURNS timestamptz LANGUAGE sql VOLATILE AS
		$fn$SELECT pg_catalog.clock_timestamp() + interval '3 seconds'$fn$;
		SET search_path = skew, "command-delivery", pg_catalog`).Error)
}

func TestClaimsV20CDApplyControlOperationPostgres(t *testing.T) {
	api := newPostgresApiOn(t, "dcclaimsserved")
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionDefer
	}
	ctx := core.WithTenant(t.Context(), "acme")
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Exec(`TRUNCATE command_dispatch_gates, command_dispatch_reservations, control_handoff_receipts, control_activation_identities,
		control_activation_releases, control_activation_stages, control_admission_policies, purged_tenants`).Error)
	skewDatabaseClock(t, db)
	const withoutGuard = `ALTER TABLE "command-delivery".commands DISABLE TRIGGER dc_enforce_dispatch_control_v2`
	now := time.Now().UTC().Truncate(time.Microsecond)
	// The tenant was purged according to the database but not yet according to this pod.
	purged := now.Add(-time.Hour)
	require.NoError(t, db.Exec("INSERT INTO purged_tenants VALUES ('acme', ?, ?, ?)", purged, purged, now.Add(time.Second)).Error)
	for _, target := range []control.Mode{control.ModeEnforce, control.ModeShadow} {
		op := commandOwnerFixture(target, now)
		op.Deadline = now.Add(2 * time.Hour)
		*op.ErasureEpoch = purged.UnixMicro()
		if target == control.ModeEnforce {
			o := ownerqual.New(t, op.Boot)
			api.PlacementMirror = o.Mirror
			floor, err := o.Probe(t, api, ctx, op.ActivationProof)
			require.NoError(t, err)
			require.Equal(t, purged.UnixMicro(), floor)
			require.NoError(t, db.Exec(withoutGuard).Error)
			_, err = o.Probe(t, api, ctx, op.ActivationProof)
			require.Error(t, err)
			require.NoError(t, db.Exec(`ALTER TABLE "command-delivery".commands ENABLE ALWAYS TRIGGER dc_enforce_dispatch_control_v2`).Error)
		}
		if target == control.ModeShadow {
			op.Epoch, op.Revision, op.RequestID = 19, 5, "return"
		}
		apply := func(kind controljournal.ReceiptKind) error {
			r := op
			r.Action = kind
			if kind == controljournal.ReceiptAck || kind == controljournal.ReceiptReleased {
				r.DeviceErasureEpoch = new(int64)
			}
			if kind == controljournal.ReceiptReleased {
				r.Release = commandReleaseFor(t, op.ActivationProof)
			}
			at, err := ownerqual.Apply(t, api, ctx, r)
			if err == nil {
				require.True(t, at.After(now.Add(2*time.Second)), "%s was dated by this pod: %s", kind, at)
			}
			return err
		}
		for _, kind := range []controljournal.ReceiptKind{controljournal.ReceiptStaged, controljournal.ReceiptWritersIdle, controljournal.ReceiptGrantsClear,
			controljournal.ReceiptAck, controljournal.ReceiptReleased} {
			// One second is still to come for this pod and over for the database.
			op.Deadline = now.Add(time.Second)
			require.ErrorIs(t, apply(kind), errControlDeferred, "%s %s after its deadline", target, kind)
			op.Deadline = now.Add(2 * time.Hour)
			for range 2 {
				require.NoError(t, apply(kind), "%s %s", target, kind)
			}
			require.NoError(t, db.Exec(withoutGuard).Error)
			require.Error(t, apply(kind), "%s %s without the dispatch guard", target, kind)
			require.NoError(t, db.Exec(`ALTER TABLE "command-delivery".commands ENABLE ALWAYS TRIGGER dc_enforce_dispatch_control_v2`).Error)
			if kind != controljournal.ReceiptGrantsClear {
				continue
			}
			// The guard goes after the check and before the read-back, whose rollback restores it.
			reads := 0
			query := api.RDB.Database.Callback().Query()
			require.NoError(t, query.Before("gorm:query").Register("test:guard_gone", func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*commandIdentity); ok {
					if reads++; reads == 2 {
						require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Exec(withoutGuard).Error)
					}
				}
			}))
			require.ErrorIs(t, apply(kind), errControlDeferred, "%s read back without the dispatch guard", target)
			require.Equal(t, 2, reads)
			require.NoError(t, query.Remove("test:guard_gone"))
			require.NoError(t, apply(kind))
		}
		active, err := api.commandActivation(api.RDB.DB(ctx))
		require.NoError(t, err)
		require.Equal(t, target == control.ModeEnforce, active.Verified)
	}
}

func TestClaimsV20CDRecoveryPostgres(t *testing.T) {
	api := newPostgresApiOn(t, "dcclaimsrecovery")
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionDefer
	}
	tenant := "acme"
	ctx := core.WithTenant(t.Context(), tenant)
	op := commandOwnerFixture(control.ModeEnforce, time.Now().UTC().Truncate(time.Microsecond))
	sys := core.WithSystemContext(ctx)
	db := api.RDB.DB(sys)
	require.NoError(t, db.Exec(`TRUNCATE command_dispatch_gates,command_dispatch_reservations,control_handoff_receipts,
 control_activation_identities,control_activation_releases,control_activation_stages,control_activation_undo,
 control_activation_aborts,control_delivery_holds,control_admission_policies,purged_tenants`).Error)

	owner := ownerqual.New(t, op.Boot)
	api.PlacementMirror = owner.Mirror
	_, probeErr := owner.Probe(t, api, ctx, op.ActivationProof)
	require.NoError(t, probeErr)
	blocker := db.Begin()
	require.NoError(t, blocker.Error)
	defer blocker.Rollback()
	require.NoError(t, blocker.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 20270405000106))", tenant).Error)
	probeErr = owner.WaitForExpiry(t, api, ctx, op.ActivationProof, func() { waitForLockWaiters(t, db, 1) }, func() error { return blocker.Rollback().Error })
	require.ErrorIs(t, probeErr, errControlDeferred)

	for range 2 {
		require.NoError(t, NewControlRecoverySchema().Migrate(db))
	}
	// A lost marker can be replayed, a changed catalog cannot.
	tx := db.Begin()
	require.NoError(t, tx.Exec(`ALTER TABLE "command-delivery".control_activation_undo ALTER COLUMN previous DROP NOT NULL`).Error)
	require.Error(t, CheckControlRecovery(tx))
	require.NoError(t, tx.Rollback().Error)
	for _, kind := range []controljournal.ReceiptKind{controljournal.ReceiptStaged, controljournal.ReceiptAck, controljournal.ReceiptReleased} {
		require.NoError(t, recoveryStep(t, api, ctx, op, kind))
	}
	op.Epoch++
	op.Revision++
	op.RequestID = "cancel"
	op.Target = control.ModeShadow
	require.NoError(t, recoveryStep(t, api, ctx, op, controljournal.ReceiptStaged))
	abort := abortRequest(t, op, "change")
	for range 2 {
		_, err := ownerqual.Apply(t, api, ctx, abort)
		require.NoError(t, err)
	}
	require.Error(t, recoveryStep(t, api, ctx, op, controljournal.ReceiptStaged))
	op.Epoch++
	op.RequestID = "hold"
	exerciseDeliveryHold(t, api, ctx, op)
	op.PlacementEpoch++
	op.Epoch += 2
	op.Revision += 2
	op.RequestID = "erased"
	require.NoError(t, recoveryStep(t, api, ctx, op, controljournal.ReceiptStaged))
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)

	now := time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(sys, db, plan, tenant, now, now, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(sys, db, plan, tenant, now, nil)
	require.NoError(t, err)
	require.NoError(t, tenantpurge.LiftFence(sys, db, plan, tenant, now, nil))
	for _, row := range []any{&controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}} {
		var n int64
		require.NoError(t, db.Model(row).Where("tenant_id = ?", tenant).Count(&n).Error)
		require.Zero(t, n)
	}
	_, err = ownerqual.Apply(t, api, ctx, abortRequest(t, op, "late"))
	require.Error(t, err)
	op.Incarnation++
	*op.ErasureEpoch = now.UnixMicro()
	require.NoError(t, recoveryStep(t, api, ctx, op, controljournal.ReceiptStaged))
	_, err = ownerqual.Apply(t, api, ctx, abortRequest(t, op, "new"))
	require.NoError(t, err)
}

// A send on the wire holds no owner fence. An owner step waits at most 500ms
// for the fence, so a device write that takes longer must not stand between
// it and a hold, ABORT, COMMIT or RELEASE. The attempt stays IN_FLIGHT until its
// holder settles it after the write, and that is what PREPARE and COMMIT wait for.
func TestDispatchGatePostgresSendHoldsNoOwnerFence(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcdispatchwire", "wire")
	f.request = requests[0]
	right, err := f.BeginSend(f.ctx, f.reserve(t))
	require.NoError(t, err)
	onWire, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- right.Consume(func(time.Time) error { close(onWire); <-release; return nil })
	}()
	select {
	case <-onWire:
	case err := <-done:
		t.Fatalf("the send never reached the wire: %v", err)
	}
	owner := sys.Begin()
	require.NoError(t, owner.Error)
	defer owner.Rollback()
	require.NoError(t, owner.Exec("SET LOCAL lock_timeout = '500ms'").Error)
	err = owner.Exec("SELECT pg_advisory_xact_lock(hashtextextended('acme', 20270405000106))").Error
	idle, idleErr := dispatchIdle(owner, "acme")
	close(release)
	require.NoError(t, err, "an owner step waited on a send on the wire")
	require.NoError(t, idleErr)
	require.False(t, idle, "the attempt on the wire still keeps the tenant from going idle")
	require.NoError(t, owner.Rollback().Error)
	require.NoError(t, <-done)
}

// A database whose default isolation is stricter than READ COMMITTED still
// reserves, delivers and settles on an enforcing tenant: every transaction
// that reads the activation under the owner fence opens at READ COMMITTED
// itself rather than inheriting the default, which would defer it forever.
func TestClaimsV20CDDeliveryAndSettlementUnderAStrictDefault(t *testing.T) {
	for _, level := range []string{"repeatable read", "serializable"} {
		t.Run(level, func(t *testing.T) {
			f, sys, requests := pgDispatchFixture(t, "dcdeliverystrict", "strict")
			f.request = requests[0]
			require.NoError(t, sys.Exec(`DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation = %L', current_database(), '`+level+`'); END $$`).Error)
			t.Cleanup(func() {
				_ = sys.WithContext(core.WithSystemContext(context.Background())).Exec(`DO $$ BEGIN EXECUTE format('ALTER DATABASE %I RESET default_transaction_isolation', current_database()); END $$`).Error
			})
			pool, err := sys.DB()
			require.NoError(t, err)
			pool.SetMaxIdleConns(0) // reconnect so the new default applies
			pool.SetMaxIdleConns(10)
			var got string
			require.NoError(t, sys.Raw("SHOW transaction_isolation").Scan(&got).Error)
			require.Equal(t, level, got)

			enforced, err := f.API.BrokerDispatchEnforced(f.ctx)
			require.NoError(t, err, "a read outside a transaction")
			require.True(t, enforced)
			send := f.reserve(t)
			right, err := f.BeginSend(f.ctx, send)
			require.NoError(t, err, "begin")
			wired := false
			require.NoError(t, right.Consume(func(time.Time) error { wired = true; return nil }), "delivery")
			require.True(t, wired)
			status, err := f.SettleDispatch(f.ctx, h.Envelope[h.Settlement]{Certificate: send.Certificate, Body: h.Settlement{
				Attempt: send.Body.Attempts[0], SendHash: testDigest(send), Outcome: h.ConfirmedHandoff, EvidenceHash: h.Digest{1}}})
			require.NoError(t, err, "settlement")
			require.Equal(t, h.HandedOff, status.Body.State)
		})
	}
}

// The policy read must see the state the owner fence admits. Under REPEATABLE
// READ the snapshot can predate a transition the fence waited for, so a reader
// inside a transaction its caller opened at any isolation but READ COMMITTED
// defers instead of trusting it.
func TestClaimsV20CDActivationReadNeedsReadCommitted(t *testing.T) {
	f, _, _ := pgDispatchFixture(t, "dcactivationisolation")
	for _, level := range []sql.IsolationLevel{sql.LevelReadCommitted, sql.LevelRepeatableRead, sql.LevelSerializable} {
		err := f.db.Transaction(func(tx *gorm.DB) error {
			_, err := f.API.commandActivation(tx)
			return err
		}, &sql.TxOptions{Isolation: level})
		if level == sql.LevelReadCommitted {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, errControlDeferred, level.String())
		}
	}
}

// Park the transactions at the same locks as an owner hold and a seal.
// Neither can release its lock until Consume has returned.
func TestClaimsV20CDConsumeStartBudgetPostgres(t *testing.T) {
	for _, step := range []string{"hold", "seal"} {
		t.Run(step, func(t *testing.T) {
			f, sys, requests := pgDispatchFixture(t, "dcdispatchbudget"+step, "budget")
			f.request = requests[0]
			send := f.reserve(t)
			send.ValidUntil = time.Now().Add(350 * time.Millisecond)
			right, err := f.BeginSend(f.ctx, send)
			require.NoError(t, err)
			blocker := sys.Begin()
			require.NoError(t, blocker.Error)
			defer blocker.Rollback()
			if step == "hold" {
				require.NoError(t, blocker.Exec("SELECT pg_advisory_xact_lock(hashtextextended('acme', 20270405000106))").Error)
			} else {
				require.NoError(t, blocker.Exec("SELECT pg_advisory_xact_lock_shared(hashtextextended('acme', 20270405000106))").Error)
				require.NoError(t, blocker.Exec("SELECT 1 FROM command_dispatch_gates WHERE tenant_id = 'acme' FOR UPDATE").Error)
			}
			done := make(chan error, 1)
			go func() {
				done <- right.Consume(func(time.Time) error { t.Error("blocked send reached wire"); return nil })
			}()
			waitForLockWaiters(t, sys, 1)
			select {
			case err := <-done:
				require.ErrorIs(t, err, errControlDeferred)
			case <-time.After(time.Second):
				t.Fatal("Consume waited beyond its start budget")
			}
			require.NoError(t, blocker.Rollback().Error)
			f.settle(t, send, h.DefinitiveNoSend, testDigest(send))
		})
	}
}
