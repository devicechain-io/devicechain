// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestClaimsV20CDExactCatalogAndLegacyCompanion(t *testing.T) {
	api := postgresApiThrough(t, fmt.Sprintf("dcclaimscatalog%d", time.Now().UnixNano()), bridgeMigrations(t))
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	// Pin the old prepared statements across the installer's commits.
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec(`PREPARE old_policy AS SELECT * FROM "command-delivery".control_admission_policies;
		PREPARE old_claim AS UPDATE "command-delivery".commands SET status='SENT',dispatch_nonce='old'
		WHERE tenant_id='active' AND token='old';
		EXECUTE old_policy; EXECUTE old_claim`).Error)
		for range 2 {
			require.NoError(t, NewCommandOwnerV20().Migrate(conn))
		}
		require.NoError(t, inspectCommandGuard(conn, bridgeGuard))
		bad := conn.Begin()
		defer bad.Rollback()
		const dormant = `CREATE OR REPLACE FUNCTION "command-delivery".dc_require_dispatch_control_v2()
		RETURNS trigger LANGUAGE plpgsql AS $body$` + dispatchWriterSource + `$body$`
		require.NoError(t, bad.Exec(dormant).Error)
		require.ErrorContains(t, NewCommandGuardV20().Migrate(bad), "predecessor")
		require.NoError(t, bad.Rollback().Error)
		for range 2 {
			require.NoError(t, NewCommandGuardV20().Migrate(conn))
			require.NoError(t, conn.Exec("EXECUTE old_policy").Error)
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
			tx := conn.Begin()
			defer tx.Rollback()
			require.NoError(t, tx.Exec(drift).Error)
			require.Error(t, NewCommandGuardV20().Migrate(tx), drift)
			require.NoError(t, tx.Rollback().Error)
		}
		for range 2 {
			require.NoError(t, NewDispatchGateSchema().Migrate(conn))
			require.NoError(t, NewShadowHandoffsSchema().Migrate(conn))
		}
		tx := conn.Begin()
		defer tx.Rollback()
		require.NoError(t, tx.SavePoint("handoff").Error)
		require.NoError(t, tx.Exec(`ALTER TABLE "command-delivery".command_dispatch_reservations DISABLE TRIGGER dc_protect_attempt`).Error)
		require.Error(t, NewDispatchGateSchema().Migrate(tx))
		require.Error(t, NewCommandGuardV20().Migrate(tx))
		require.NoError(t, tx.RollbackTo("handoff").Error)
		require.NoError(t, tx.Exec(`INSERT INTO "command-delivery".commands (tenant_id,token,device_token,name,status)
		VALUES ('active','old','device','a','QUEUED');
		INSERT INTO "command-delivery".control_activation_stages VALUES ('active',17,3)`).Error)
		blocked := tx.Exec("EXECUTE old_claim")
		require.NoError(t, blocked.Error)
		require.Zero(t, blocked.RowsAffected)
		return nil
	}))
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
	// A build with enforcement off makes the previous release's calls and reaches the
	// guard. An enforcing build refuses the staged tenant itself.
	refusal := "command enqueue requires admission"
	if control.Enforced {
		refusal = errControlDeferred.Error()
	}
	_, err = create("new")
	require.ErrorContains(t, err, refusal)
	_, err = api.CreateCommandBatch(ctx, batchRequest("second", []string{"pump"}))
	require.ErrorContains(t, err, refusal)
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
	releaseForTest(t, f.API, 17, 3)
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
		closeJournalAtCleanup(t, api.ControlJournal)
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
		refused := api.CheckRelease(ctx)
		if tc.restore != "" {
			require.NoError(t, db.Exec(tc.restore).Error)
		}
		require.NoError(t, err, tc.plant)
		require.Equal(t, tc.want, got.Guard, tc.plant)
		if tc.want == controljournal.GuardArmed {
			require.ErrorContains(t, refused, "not excluded: ", "an armed guard goes on to the routes")
		} else {
			require.ErrorContains(t, refused, "guard "+tc.want, tc.plant)
		}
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
