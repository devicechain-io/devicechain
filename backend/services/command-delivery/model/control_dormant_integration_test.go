// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claims_dormant

// The PostgreSQL tests whose subject is the switched-off build.
package model

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestClaimsV20CDBrokerDormantPostgres(t *testing.T) {
	require.False(t, control.Enforced)
	api := newPostgresApiOn(t, "dcbrokerdormant")
	ctx, cancel := context.WithTimeout(core.WithSystemContext(t.Context()), 4*time.Second)
	defer cancel()
	db := api.RDB.Database.WithContext(ctx)
	maintenance := db.Begin()
	defer maintenance.Rollback()
	require.NoError(t, maintenance.Exec("LOCK TABLE command_shadow_brokers IN ACCESS EXCLUSIVE MODE").Error)
	t.Setenv("DC_OWNER_POD_NAME", "")
	ms := &core.Microservice{StartTime: time.Now()}
	p := cj.NewOwner(ms, cj.CommandDelivery)
	var sql []string
	api.RDB.Database.Logger = sqlRecorder{captured: &sql}
	logs := brokerLogs.Capture(t)
	log.Warn().Msg("broker sink attached")
	before := logs.String()
	require.Contains(t, before, "broker sink attached")
	require.NoError(t, api.RegisterShadowBoot(ctx, ms, p))
	require.Equal(t, p.KeyID(), api.shadow.boot.BootID)
	require.NoError(t, api.StopShadowSends(ctx))
	require.Len(t, sql, 2)
	require.Contains(t, sql[0], `INSERT INTO "command_shadow_boots"`)
	require.Contains(t, sql[1], `DELETE FROM "command_shadow_boots"`)
	require.Equal(t, before, logs.String())
	// Projected SHADOW also keeps the publisher-only transaction.
	row := shadowBoot{ShadowBoot: cj.ShadowBoot{BootID: p.KeyID(), PodUID: "pod"}, NodeName: "node", ProcessKeyID: p.KeyID(), StartedAt: ms.StartTime}
	pin := cj.PublisherIdentity{NodeUID: "node", ContainerID: "cd", ContainerStartedAt: ms.StartTime, ProcessStartedAt: ms.StartTime}
	require.NoError(t, insertShadowBoot(api.RDB.Database.WithContext(ctx), row, pin))
	require.NoError(t, deleteShadowBoot(api.RDB.Database.WithContext(ctx), row.BootID))
	require.Len(t, sql, 5)
	require.Contains(t, sql[3], `INSERT INTO "command_shadow_publishers"`)
	require.Equal(t, before, logs.String())
}

// Compare a normal tick with main's SHADOW scan and expiry directly.
// A previous-release writer wins while the first observation is in flight.
func TestPostgresVerdictCampaignDormant(t *testing.T) {
	replicas, db := verdictReplicas(t, "dcverdictdormant")
	cmd := scaleCommands(t, replicas[0], "acme", 1, CommandQueued)[0]
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, db.Exec("INSERT INTO command_control_floors VALUES ('acme',0,0,'PRESENT',7,4,0,?,?)", now, now).Error)
	ctx := core.WithTenant(t.Context(), "acme")
	peer := replicas[1].RDB.DB(ctx)
	type observation struct {
		sql, logs []string
		trace     shadowTrace
	}
	run := func(tick bool) observation {
		t.Helper()
		require.NoError(t, peer.Exec("DELETE FROM command_control_verdicts WHERE tenant_id='acme'").Error)
		require.NoError(t, peer.Exec("UPDATE commands SET status='QUEUED', dispatch_nonce=NULL WHERE id=?", cmd.ID).Error)
		api := NewApi(replicas[0].RDB)
		require.False(t, api.checksControl())
		var got observation
		recorder := &verdictTrace{sqlRecorder: sqlRecorder{captured: &got.sql}}
		old := api.RDB.Database.Logger
		api.RDB.Database.Logger = recorder
		defer func() { api.RDB.Database.Logger = old }()
		scaleJournal(t, api)
		api.dispatchNow = func() time.Time { return now }
		api.ControlEvidence = shadowReader{api.ControlEvidence, &got.trace, now, func() {
			if len(got.trace.requests) == 1 {
				res := peer.Exec("UPDATE commands SET status='SENT', dispatch_nonce='v118' WHERE id=? AND status='QUEUED'", cmd.ID)
				require.NoError(t, res.Error)
				require.EqualValues(t, 1, res.RowsAffected)
			}
		}}
		var scan dispatchScan
		for range 2 {
			if tick {
				api.syncDispatchEvidence(t.Context(), 0, &scan)
			} else {
				api.syncShadowVerdicts(t.Context(), 0, &scan, allActive, now)
				api.expireDispatchVerdicts(t.Context(), 0, now)
			}
		}
		require.NoError(t, api.ControlJournal.Close(t.Context()))
		got.logs = recorder.logs
		require.NotEmpty(t, got.sql)
		require.Len(t, got.trace.requests, 2)
		require.NoError(t, peer.Find(&got.trace.verdicts).Error)
		require.Len(t, got.trace.verdicts, 1)
		require.Equal(t, "v118", got.trace.verdicts[0].DispatchNonce.String)
		require.Equal(t, control.OutcomeAdmitted, got.trace.verdicts[0].Decision.Result)
		return got
	}
	require.Equal(t, run(false), run(true))
}

func TestFinishOwnDormantPG(t *testing.T) { checkFinishOwn(t) }

func TestPostgresDispatchGuardShadowRollAndReplay(t *testing.T) {
	api := postgresApiThrough(t, "dcdispatchguardroll", bridgeMigrations(t))
	// This schema stops before the dispatch attempt table, which every claim now reads.
	require.NoError(t, api.RDB.Database.AutoMigrate(&CommandDispatchAttempt{}))
	ctx := context.Background()
	sys := core.WithSystemContext(ctx)
	db := api.RDB.DB(sys)
	// This binary's legacy confirm reads its route record, which its own migrations create
	// before it serves. The fixture stops the chain earlier for the guard, so install it here.
	require.NoError(t, NewControlRouteExclusionSchema().Migrate(db))
	tenant := core.WithTenant(ctx, "held")
	old := pgCommand(t, api, tenant, "legacy", "pump", CommandQueued, time.Time{}, time.Time{}, "")
	var legacyEvidence *string
	require.NoError(t, db.Raw(`SELECT control_would_refuse FROM "command-delivery".commands WHERE id = ?`, old.ID).Row().Scan(&legacyEvidence))
	require.Nil(t, legacyEvidence)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		// Restore the previous release's trigger surface and install the new guard
		// over the old row. The transaction rolls back if any rehearsal step fails.
		require.NoError(t, tx.Exec(`DROP TRIGGER dc_enforce_dispatch_control ON "command-delivery".commands`).Error)
		require.NoError(t, tx.Exec(`ALTER TABLE "command-delivery".control_admission_policies DROP COLUMN activation_epoch`).Error)
		require.NoError(t, tx.Exec(`ALTER TABLE "command-delivery".command_control_verdicts DROP COLUMN activation_epoch, DROP COLUMN policy_revision`).Error)
		require.NoError(t, tx.Exec(`INSERT INTO "command-delivery".command_control_floors
(tenant_id, placement_epoch, incarnation, presence, generation, coverage_epoch, source_epoch, observed_at, synced_at)
VALUES ('held', 1, 1, 'PRESENT', 2, 1, 1, now(), now()) ON CONFLICT DO NOTHING`).Error)
		// An advanced floor represents the hold placed by device-management mid-roll.
		require.NoError(t, tx.Exec(`UPDATE "command-delivery".command_control_floors SET generation = 3 WHERE tenant_id = 'held'`).Error)
		require.NoError(t, NewDispatchGuardSchema().Migrate(tx))
		require.NoError(t, NewDispatchGuardSchema().Migrate(tx))
		require.NoError(t, NewDispatchCoverageSchema().Migrate(tx))
		require.NoError(t, NewDispatchCoverageSchema().Migrate(tx))
		require.NoError(t, NewDispatchWriterSchema().Migrate(tx))
		return NewDispatchWriterSchema().Migrate(tx)
	}))
	state, err := dispatchGuardV118().Inspect(db)
	require.NoError(t, err)
	require.Equal(t, controljournal.GuardDormant, state)

	// Replay coverage and writer through the real chain, without an outer
	// transaction, as an upgrade from v1.16 runs them. An overlapping v1.16
	// pod compares the legacy guard verbatim on its own connection, so probe
	// it from another connection straight after the coverage DDL too.
	legacyProbe := func() {
		t.Helper()
		requireLegacyGuardCatalog(t, db)
		dormant, err := legacyDispatchGuardDormant(db)
		require.NoError(t, err)
		require.True(t, dormant, "a v1.16 readiness probe would see a changed guard")
	}
	legacyProbe()
	const probeHook = "test:legacy-probe"
	probed := false
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register(probeHook, func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), dispatchCoverageSource) {
			probed = true
			legacyProbe()
		}
	}))
	require.NoError(t, db.Exec(`DELETE FROM "command-delivery".command_delivery_migrations WHERE id IN ?`,
		[]string{NewDispatchCoverageSchema().ID, NewDispatchWriterSchema().ID}).Error)
	require.NoError(t, gormigrate.New(db, rdb.MigrationOptions("command-delivery"), Migrations[:bridgeMigrations(t)]).Migrate())
	require.NoError(t, db.Callback().Raw().Remove(probeHook))
	require.True(t, probed)
	legacyProbe()
	state, err = dispatchGuardV118().Inspect(db)
	require.NoError(t, err)
	require.Equal(t, controljournal.GuardDormant, state)
	// A busy legacy writer must never leave half an arm or a waiting DDL
	// request that blocks other tenants. Retry after that transaction ends.
	busy := db.Begin()
	require.NoError(t, busy.Error)
	defer busy.Rollback()
	require.NoError(t, busy.Exec(`LOCK TABLE "command-delivery".command_control_verdicts IN ROW EXCLUSIVE MODE`).Error)
	start := time.Now()
	require.ErrorContains(t, NewDispatchGuardArmSchema().Migrate(db), "command_control_verdicts")
	require.Less(t, time.Since(start), 2*time.Second)
	state, err = dispatchGuardV118().Inspect(db)
	require.NoError(t, err)
	require.Equal(t, controljournal.GuardDormant, state)
	require.NoError(t, busy.Rollback().Error)
	// Use one physical connection across the arm, as a pod with a
	// cached whole-row policy query does. A lost migration marker replays.
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		const warmed = `SELECT * FROM "command-delivery".control_admission_policies LIMIT 1`
		for range 2 {
			rows, err := conn.Raw(warmed).Rows()
			require.NoError(t, err)
			require.NoError(t, rows.Close())
			require.NoError(t, NewDispatchGuardArmSchema().Migrate(conn))
			assertDispatchGuardCatalog(t, conn)
		}
		return nil
	}))
	var staged int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "command-delivery".control_activation_stages`).Scan(&staged).Error)
	require.Zero(t, staged)
	assertDispatchGuardCatalog(t, db)
	require.NoError(t, db.Exec(`INSERT INTO "command-delivery".control_admission_policies
(tenant_id, requested, effective, revision) VALUES ('held', 'INHERIT', 'SHADOW', 1)
ON CONFLICT (tenant_id) DO NOTHING`).Error)
	modern := pgCommand(t, api, tenant, "v112", "pump", CommandQueued, time.Time{}, time.Time{}, "")
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	// An old worker can insert and upsert while another connection owns
	// the per-device lock. Even an exclusive policy lock cannot stall verdicts.
	lock := db.Begin()
	require.NoError(t, lock.Error)
	defer lock.Rollback()
	require.NoError(t, lock.Exec(`LOCK TABLE "command-delivery".control_admission_policies IN ACCESS EXCLUSIVE MODE`).Error)
	require.NoError(t, lock.Exec("SELECT pg_advisory_xact_lock(hashtext('held'), hashtext('pump'))").Error)
	bounded, cancel := context.WithTimeout(tenant, 2*time.Second)
	defer cancel()
	for range 2 {
		out := db.WithContext(bounded).Exec(`INSERT INTO "command-delivery".command_control_verdicts
(tenant_id, placement_epoch, incarnation, command_id, token, created_at, status, dispatch_nonce,
 device, point, generation, coverage_epoch, source_epoch, read_at, refresh_after, decision)
SELECT tenant_id, 1, 1, id, token, created_at, status, dispatch_nonce, device_token, name,
 3, 1, 1, now(), now() + interval '1 minute', '{}'
FROM "command-delivery".commands WHERE id = ?
ON CONFLICT (tenant_id, placement_epoch, incarnation, command_id) DO UPDATE SET read_at = excluded.read_at`, old.ID)
		require.NoError(t, out.Error)
		require.EqualValues(t, 1, out.RowsAffected)
	}
	require.NoError(t, lock.Rollback().Error)
	deviceLock := db.Begin()
	require.NoError(t, deviceLock.Error)
	defer deviceLock.Rollback()
	require.NoError(t, deviceLock.Exec("SELECT pg_advisory_xact_lock(hashtext('held'), hashtext('pump'))").Error)
	oldWorker := func(status, nonce string) {
		t.Helper()
		out := db.WithContext(bounded).Exec(`UPDATE "command-delivery".commands SET status = ?, dispatch_nonce = ? WHERE tenant_id = 'held' AND id = ?`, status, nonce, old.ID)
		require.NoError(t, out.Error)
		require.EqualValues(t, 1, out.RowsAffected)
	}
	oldWorker("SENT", "legacy-mixed")
	nonce, won, err := api.MarkSent(bounded, modern.ID)
	require.NoError(t, err)
	require.True(t, won)
	rotated, won, err := api.ConfirmDispatch(bounded, modern.Token, nonce)
	require.NoError(t, err)
	require.True(t, won)
	require.NotEqual(t, nonce, rotated)
	oldWorker("SENT", "legacy-rotation")
	require.NoError(t, deviceLock.Rollback().Error)
	reconnect := pgCommand(t, api, tenant, "reconnect", "offline", CommandParked, time.Time{}, time.Time{}, "")
	_, won, err = api.MarkSentByToken(tenant, reconnect.Token)
	require.NoError(t, err)
	require.True(t, won)
	api.PullChannels = pullResolver{pull: map[string]bool{"d": true}}
	enqueuePull(t, api, tenant, "pull", nil, nil)
	pulled, err := api.PullCommands(tenant, "d", 1)
	require.NoError(t, err)
	require.Len(t, pulled, 1)
	require.NoError(t, api.ControlJournal.Close(ctx))
	require.False(t, control.Enforced)
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(sys, db, plan, "held", time.Now().UTC(), nil)
	require.NoError(t, err)
	var left int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "command-delivery".commands WHERE tenant_id = 'held'`).Scan(&left).Error)
	require.Zero(t, left)
	assertDispatchGuardCatalog(t, db)
}

func TestPostgresGrantDrainWaitsForLegacyClaim(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchdrainguard")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db := api.RDB.DB(core.WithSystemContext(ctx))
	tenant := core.WithTenant(ctx, "drain")
	cmd := pgCommand(t, api, tenant, "legacy", "pump", CommandQueued, time.Time{}, time.Time{}, "")
	stage := &controljournal.ActivationStage{TenantId: "drain", PreparedEpoch: 17, PreparedRevision: 3}
	stamp := control.PolicyStamp{Tenant: "drain", Epoch: 17, Revision: 3}
	setGuard := func(target, mode string) {
		t.Helper()
		require.NoError(t, db.Exec(`ALTER TABLE "command-delivery".`+target+mode).Error)
	}
	guards := []string{"commands", "command_control_verdicts"}
	names := []string{"dc_enforce_dispatch_control_v2", "dc_lock_dispatch_coverage"}
	require.NoError(t, inspectHandoffGuard(db))
	legacy := db.Begin()
	require.NoError(t, legacy.Error)
	defer legacy.Rollback()
	out := legacy.Exec(`UPDATE "command-delivery".commands SET status = 'SENT', dispatch_nonce = 'before' WHERE id = ?`, cmd.ID)
	require.NoError(t, out.Error)
	require.EqualValues(t, 1, out.RowsAffected)
	require.NoError(t, api.RDB.DB(tenant).Create(stage).Error)
	defer api.RDB.DB(tenant).Delete(stage)
	require.NoError(t, db.Exec(`INSERT INTO "command-delivery".control_activation_identities
		VALUES ('drain',1,0,0,0,17,3,'request','ENFORCE',sha256('binding'),'PREPARED',now(),NULL,NULL)`).Error)
	defer db.Exec(`DELETE FROM "command-delivery".control_activation_identities WHERE tenant_id = 'drain'`)

	type result struct {
		clear bool
		err   error
	}
	done := make(chan result, 1)
	go func() {
		_, clear, err := api.CommandGrantsClear(tenant, stamp)
		done <- result{clear, err}
	}()
	// Observe the actual wait from the blocking connection, without relying
	// on a sleep to decide whether the other connection has reached the lock.
	require.Eventually(t, func() bool {
		var waiting bool
		err := legacy.Raw(`SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_locks
WHERE relation = '"command-delivery".commands'::regclass AND mode = 'ShareLock'
  AND NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting).Error
		return err == nil && waiting
	}, 3*time.Second, 10*time.Millisecond)
	require.NoError(t, legacy.Commit().Error)
	got := <-done
	require.NoError(t, got.err)
	require.False(t, got.clear)
	_, parked, err := api.ParkClaim(tenant, cmd.Token, "before")
	require.NoError(t, err)
	require.True(t, parked)
	_, clear, err := api.CommandGrantsClear(tenant, stamp)
	require.NoError(t, err)
	require.True(t, clear)
	for i, table := range guards {
		setGuard(table, " DISABLE TRIGGER "+names[i])
		_, clear, err := api.CommandGrantsClear(tenant, stamp)
		require.ErrorIs(t, err, errControlDeferred)
		require.False(t, clear)
		setGuard(table, " ENABLE ALWAYS TRIGGER "+names[i])
	}
	// An enabled v1.16 guard is drift too, even with both writer triggers armed.
	setGuard("commands", " ENABLE ALWAYS TRIGGER dc_enforce_dispatch_control")
	_, clear, err = api.CommandGrantsClear(tenant, stamp)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, clear)
	setGuard("commands", " DISABLE TRIGGER dc_enforce_dispatch_control")
}

func TestDirectUnitOffLockedTablePostgres(t *testing.T) {
	// The statements of a build with the checks off; TestShadowSendCostPostgres pins the others.
	require.False(t, control.Enforced)
	api := newPostgresApi(t)
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "off"), 5*time.Second)
	defer cancel()
	api.EnqueueValidator = &stubValidator{incarnation: 4}
	lock := api.RDB.DB(core.WithSystemContext(ctx)).Begin()
	defer lock.Rollback()
	require.NoError(t, lock.Exec(`LOCK TABLE "command-delivery".unit_admission_gates, "command-delivery".command_units IN ACCESS EXCLUSIVE MODE`).Error)
	record := &unitSQL{Interface: api.RDB.Database.Logger}
	api.RDB.Database.Logger = record
	ctx = context.WithValue(ctx, unitSQLKey{}, record)
	req := &CommandCreateRequest{Token: "new", DeviceToken: "dev", Name: "reset"}
	c, err := api.CreateCommand(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 5, len(record.queries))
	replay, err := api.CreateCommand(ctx, req)
	require.NoError(t, err)
	require.Equal(t, c.ID, replay.ID)
	// Captured from origin/main 0ca270971 with the same request and validator.
	want, err := os.ReadFile("testdata/direct-enqueue.sql")
	require.NoError(t, err)
	// The file starts with the license header, written as SQL comments.
	text := strings.ReplaceAll(string(want), "\r\n", "\n")
	for strings.HasPrefix(text, "--") {
		_, text, _ = strings.Cut(text, "\n")
	}
	require.Equal(t, text, strings.Join(record.queries, "\n")+"\n")

	record.queries = nil
	api.BatchValidator = &countingValidator{}
	batch, err := api.CreateCommandBatch(ctx, batchRequest("off-batch", deviceTokens(1000)))
	require.NoError(t, err)
	require.Equal(t, 1000, batch.Accepted)
	require.Equal(t, 11, len(record.queries))
	t.Log("replacement off: 5 direct statements and 11 batch statements")
}
