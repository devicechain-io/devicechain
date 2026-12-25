// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-microservice/test/handoffqual"
	"github.com/devicechain-io/dc-microservice/unitswap"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestDirectUnitMigrationPostgres(t *testing.T) {
	instance := fmt.Sprintf("dcunitwarm%d", time.Now().UnixNano())
	migration := NewCommandUnitSchema()
	n := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == migration.ID })
	require.Positive(t, n)
	api := reopenPostgresApi(t, instance, n)
	// This schema stops before the dispatch attempt table, which every claim now reads.
	require.NoError(t, api.RDB.Database.AutoMigrate(&CommandDispatchAttempt{}))
	ctx := core.WithTenant(t.Context(), "old")
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	pid := func() int {
		var id int
		require.NoError(t, api.RDB.DB(ctx).Raw("SELECT pg_backend_pid()").Scan(&id).Error)
		return id
	}
	warm := pid()
	req := &CommandCreateRequest{Token: "prior", DeviceToken: "dev", Name: "reset"}
	original, err := api.CreateCommand(ctx, req)
	require.NoError(t, err)
	// Warm the token probe, candidate scan and post-claim reload on this backend.
	pull := func() uint {
		rows, err := api.PullCommands(ctx, "dev", 1)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, 1, rows[0].Attempt)
		return rows[0].Command.ID
	}
	// The first handout stands in for v1.18's, on a schema without the unit tables. A
	// build that enforces claims reads them on every claim, and never serves before they
	// exist, so there the stand-in is the previous release's two statements.
	if control.Enforced {
		var head []*Command
		require.NoError(t, api.RDB.DB(ctx).Where("device_token = ? AND status = ?", "dev", "QUEUED").
			Order("id").Limit(1).Find(&head).Error)
		require.Len(t, head, 1)
		claimed := api.RDB.DB(ctx).Model(&Command{}).Where("id = ? AND status = ?", head[0].ID, "QUEUED").
			Updates(map[string]any{"status": "SENT", "delivery_attempts": 1, "sent_time": time.Now(),
				"dispatch_nonce": "previous-release"})
		require.NoError(t, claimed.Error)
		require.EqualValues(t, 1, claimed.RowsAffected)
		require.Equal(t, original.ID, head[0].ID)
	} else {
		require.Equal(t, original.ID, pull())
	}
	// v1.18 reloads the claimed row. A claim that checks controls does not, so warm it here.
	_, err = api.loadCommand(ctx, original.ID)
	require.NoError(t, err)
	next, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "next", DeviceToken: "dev", Name: "reset"})
	require.NoError(t, err)
	var warmed int
	require.NoError(t, api.RDB.DB(ctx).Raw(`SELECT count(*) FROM pg_prepared_statements
 WHERE statement LIKE 'SELECT * FROM "command-delivery"."commands" WHERE%'`).Scan(&warmed).Error)
	require.GreaterOrEqual(t, warmed, 3, "token probe, pull scan and reload must be cached")
	sys := reopenPostgresApi(t, instance, n).RDB.DB(core.WithSystemContext(ctx))
	reader := sys.Begin()
	defer reader.Rollback()
	writer := sys.Begin()
	defer writer.Rollback()
	require.NoError(t, reader.Exec(`SELECT * FROM "command-delivery".commands`).Error)
	result := writer.Exec(`UPDATE "command-delivery".commands SET name=name WHERE id=?`, original.ID)
	require.NoError(t, result.Error)
	require.EqualValues(t, 1, result.RowsAffected)
	// Keep both transactions open across first install and replay.
	for range 2 {
		require.NoError(t, migration.Migrate(sys))
	}
	replay, err := api.CreateCommand(ctx, req)
	require.NoError(t, err)
	require.Equal(t, original.ID, replay.ID)
	require.Equal(t, next.ID, pull())
	_, err = api.CreateCommand(ctx, &CommandCreateRequest{Token: "after", DeviceToken: "dev", Name: "reset"})
	require.NoError(t, err)
	require.Equal(t, warm, pid())
	var count int64
	require.NoError(t, api.RDB.DB(ctx).Model(&CommandUnit{}).Count(&count).Error)
	require.Zero(t, count)
	// IF NOT EXISTS alone would silently adopt a different schema.
	require.NoError(t, sys.Exec(`ALTER TABLE "command-delivery".command_units DROP COLUMN closing_operation`).Error)
	require.ErrorContains(t, migration.Migrate(sys), "unexpected command recovery catalog for command_units")
}

// Capture before GORM interpolates timestamps and other bound values.
type unitSQLKey struct{}

type unitSQL struct {
	logger.Interface
	queries []string
}

// GORM runs Raw().Scan under its own recorder, which skips ParamsFilter. Without
// this such a statement would not be counted.
func (l *unitSQL) Trace(ctx context.Context, _ time.Time, fc func() (string, int64), _ error) {
	seen := len(l.queries)
	if sql, _ := fc(); ctx.Value(unitSQLKey{}) == l && len(l.queries) == seen {
		l.queries = append(l.queries, sql)
	}
}

func (l *unitSQL) ParamsFilter(ctx context.Context, sql string, _ ...any) (string, []any) {
	if ctx.Value(unitSQLKey{}) == l {
		l.queries = append(l.queries, sql)
	}
	return sql, nil
}

func TestDirectUnitOffLockedTablePostgres(t *testing.T) {
	if control.Enforced {
		t.Skip("pins the statements of a build with the checks off; TestShadowSendCostPostgres pins the others")
	}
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

func TestDirectUnitStaleScopedPostgres(t *testing.T) {
	api := newPostgresApiOn(t, "dcunitscope")
	tenant := fmt.Sprintf("direct%d", time.Now().UnixNano())
	ctx := core.WithTenant(t.Context(), tenant)
	anchors := []string{"customer:mine"}
	member := auth.WithClaims(ctx, &auth.Claims{Tenant: tenant, ScopeAnchors: anchors})
	b := unitswap.Binding{Tenant: tenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: 4, Next: 7, Operation: uuid.NewString()}
	owner := unitswap.Owner{Store: api.RDB, CloseWork: func(*gorm.DB, unitswap.Binding) error { return nil }}
	v := resolvedTarget{ResolvedUnit: unitswap.ResolvedUnit{Tenant: tenant, DeviceID: 4, Anchors: anchors}}
	// Close after the verifier captured the original unit but before admission.
	v.beforeReturn = func() {
		_, err := owner.Close(ctx, b)
		require.NoError(t, err)
	}
	api.Replacement = v
	req := &CommandCreateRequest{Token: "direct", DeviceToken: "dev", Name: "reset"}
	_, err := api.CreateCommand(member, req)
	require.ErrorIs(t, err, unitswap.ErrBlocked)
	_, err = owner.Release(ctx, b, 7)
	require.NoError(t, err)
	v.beforeReturn = nil
	api.Replacement = v
	_, err = api.CreateCommand(member, req)
	require.ErrorIs(t, err, unitswap.ErrBlocked)
	v.Generation = 7
	api.Replacement = v
	_, err = api.CreateCommand(member, req)
	require.NoError(t, err)
	row := commandRow(t, api, ctx, req.Token)
	require.EqualValues(t, anchors, row.ScopeAnchors)
	var binding CommandUnit
	require.NoError(t, api.RDB.DB(member).Where("command_id = ?", row.ID).Take(&binding).Error)
	require.True(t, binding.UnitGeneration.Valid)
	require.EqualValues(t, 7, binding.UnitGeneration.Int64)
	other := core.WithTenant(t.Context(), "other")
	var count int64
	require.NoError(t, api.RDB.DB(other).Model(&CommandUnit{}).Where("command_id = ?", row.ID).Count(&count).Error)
	require.Zero(t, count)
	// A real purge of a second tenant must leave this binding alone.
	system := core.WithSystemContext(ctx)
	sys := api.RDB.DB(system)
	peer := fmt.Sprintf("peer%d", row.ID)
	v.Tenant = peer
	v.Generation = 0
	api.Replacement = v
	_, err = api.CreateCommand(core.WithTenant(t.Context(), peer), req)
	require.NoError(t, err)
	require.NoError(t, sys.Model(&CommandUnit{}).Where("tenant_id = ?", peer).Count(&count).Error)
	require.EqualValues(t, 1, count)
	plan, err := tenantpurge.Classify(system, sys)
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(system, sys, plan, peer, now, now, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(system, sys, plan, peer, now, nil)
	require.NoError(t, err)
	require.NoError(t, sys.Model(&CommandUnit{}).Where("tenant_id = ?", peer).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, api.RDB.DB(ctx).Model(&CommandUnit{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Delete(row).Error)
	require.NoError(t, api.RDB.DB(ctx).Model(&CommandUnit{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestUnitAdmissionPostgres(t *testing.T) {
	mgr := newPostgresApi(t).RDB
	tenant := fmt.Sprintf("units%d", time.Now().UnixNano())
	ctx := core.WithTenant(t.Context(), tenant)
	sys := mgr.Database.WithContext(core.WithSystemContext(ctx))
	for range 2 {
		require.NoError(t, NewUnitAdmissionSchema().Migrate(sys))
	}
	b := unitswap.Binding{Tenant: tenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: 4, Next: 7, Operation: uuid.NewString()}
	owner := NewApi(mgr).ReplacementCommandOwner()
	db := mgr.DB(ctx)
	tx := db.Begin()
	defer tx.Rollback()
	require.NoError(t, unitswap.Admit(tx, 4, 0))
	// Even the first INSERT must wait for work admitted by this transaction.
	done := make(chan error, 1)
	go func() { _, err := owner.Close(ctx, b); done <- err }()
	require.Eventually(t, func() bool {
		var blocked bool
		return tx.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pg_backend_pid() = ANY(pg_blocking_pids(pid)))").Scan(&blocked).Error == nil && blocked
	}, 10*time.Second, 20*time.Millisecond)
	require.NoError(t, tx.Commit().Error)
	require.NoError(t, <-done)
	admit := func(g uint) error { return db.Transaction(func(tx *gorm.DB) error { return unitswap.Admit(tx, 4, g) }) }
	require.ErrorIs(t, admit(0), unitswap.ErrBlocked)
	ack, err := owner.Release(ctx, b, 7)
	require.NoError(t, err)
	require.Equal(t, unitswap.NewReceipt(b, unitswap.Commands, 7), ack)
	require.ErrorIs(t, admit(0), unitswap.ErrBlocked)
	require.NoError(t, admit(7))
}

type batchUnitTargets struct{ resolvedTarget }

func (v batchUnitTargets) ValidateUnitEnqueueBatch(_ context.Context, tokens []string, _ string, _ []byte) ([]BatchDeviceRefusal, map[string]unitswap.ResolvedUnit, error) {
	units := make(map[string]unitswap.ResolvedUnit, len(tokens))
	for i, token := range tokens {
		unit := v.ResolvedUnit
		switch token {
		case "low":
			unit.DeviceID = 4
		case "high":
			unit.DeviceID = 7
		case "middle":
			unit.DeviceID = 6
		default:
			unit.DeviceID = uint(len(tokens) - i)
		}
		units[token] = unit
	}
	if v.beforeReturn != nil {
		v.beforeReturn()
	}
	return nil, units, nil
}

func TestBatchUnitLocksInDeviceOrderPostgres(t *testing.T) {
	api := newPostgresApiOn(t, "dcunitbatch")
	tenant := fmt.Sprintf("batch%d", time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), tenant), 8*time.Second)
	defer cancel()
	v := batchUnitTargets{resolvedTarget{ResolvedUnit: unitswap.ResolvedUnit{Tenant: tenant}}}
	api.Replacement = v

	// A replacement commits after preparation captured generation zero.
	b := unitswap.Binding{Tenant: tenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: 4, Next: 9, Operation: uuid.NewString()}
	owner := unitswap.Owner{Store: api.RDB, CloseWork: func(*gorm.DB, unitswap.Binding) error { return nil }}
	v.beforeReturn = func() {
		_, err := owner.Close(ctx, b)
		require.NoError(t, err)
		_, err = owner.Release(ctx, b, 9)
		require.NoError(t, err)
	}
	api.Replacement = v
	_, err := api.CreateCommandBatch(ctx, batchRequest("forward", []string{"low", "high"}))
	require.ErrorIs(t, err, unitswap.ErrBlocked)

	// Use another tenant with two original units. The batch lock serializes
	// the two writers, so observe actual gate order as well as both commits.
	tenant += "race"
	ctx = core.WithTenant(ctx, tenant)
	api.Replacement = batchUnitTargets{resolvedTarget{ResolvedUnit: unitswap.ResolvedUnit{Tenant: tenant}}}
	db := api.RDB.DB(ctx)
	var mu sync.Mutex
	var order []uint
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:unit-lock-order", func(tx *gorm.DB) {
		if gates, ok := tx.Statement.Dest.(*[]unitswap.Gate); ok && tx.Error == nil {
			mu.Lock()
			for _, gate := range *gates {
				order = append(order, gate.DeviceID)
			}
			mu.Unlock()
		}
	}))
	start, done := make(chan struct{}), make(chan error, 2)
	for token, devices := range map[string][]string{"forward": {"low", "high"}, "reverse": {"high", "low"}} {
		go func() {
			<-start
			_, err := api.CreateCommandBatch(ctx, batchRequest(token, devices))
			done <- err
		}()
	}
	close(start)
	require.NoError(t, <-done)
	require.NoError(t, <-done)
	require.Equal(t, []uint{4, 7, 4, 7}, order)
	// The gates are locked in device order, but each batch writes its commands in the order its
	// caller named them: sorting the targets in place instead of a copy would show here.
	for token, want := range map[string][]string{"forward": {"low", "high"}, "reverse": {"high", "low"}} {
		var written []string
		require.NoError(t, db.Model(&Command{}).Joins("JOIN command_batches ON command_batches.id = commands.batch_id").
			Where("command_batches.token = ?", token).Order("commands.id").Pluck("commands.device_token", &written).Error)
		require.Equal(t, want, written, "batch %s wrote its commands out of its caller's order", token)
	}
	var bindings int64
	require.NoError(t, db.Model(&CommandUnit{}).Where("unit_generation = 0").Count(&bindings).Error)
	require.EqualValues(t, 4, bindings)
}

func TestBatchUnitRacePostgres(t *testing.T) {
	for _, size := range []int{1000, MaxBatchDeviceTokens} {
		t.Run(fmt.Sprint(size), func(t *testing.T) { testBatchUnitRacePostgres(t, size, false) })
		t.Run(fmt.Sprint(size, " with claims"), func(t *testing.T) { testBatchUnitRacePostgres(t, size, true) })
	}
}

func testBatchUnitRacePostgres(t *testing.T, size int, claims bool) {
	api := newPostgresApiOn(t, "dcunitrace")
	tenant := fmt.Sprintf("race%d", time.Now().UnixNano())
	if claims || control.Enforced {
		shadowClaims(t, api, tenant)
	}
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), tenant), 15*time.Second)
	defer cancel()
	db := api.RDB.DB(ctx)
	record := &unitSQL{Interface: api.RDB.Database.Logger}
	api.RDB.Database.Logger = record
	pause := handoffqual.ArmCheckpoint(handoffqual.BeforeSettlement)
	var ownerPID int
	owner := unitswap.Owner{Store: api.RDB, CloseWork: func(tx *gorm.DB, _ unitswap.Binding) error {
		if err := tx.Raw("SELECT pg_backend_pid()").Scan(&ownerPID).Error; err != nil {
			return err
		}
		return pause.Hit(ctx, handoffqual.Mark{Point: handoffqual.BeforeSettlement})
	}}
	binding := unitswap.Binding{Tenant: tenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: 1, Next: 7, Operation: uuid.NewString()}
	closed := make(chan error, 1)
	checked := make(chan struct{})
	start := make(chan struct{})
	api.Replacement = batchUnitTargets{resolvedTarget{
		ResolvedUnit: unitswap.ResolvedUnit{Tenant: tenant},
		beforeReturn: func() {
			close(checked)
			select {
			case <-ctx.Done():
			case <-start:
			}
		},
	}}
	batchDone := make(chan error, 1)
	go func() {
		_, err := api.CreateCommandBatch(context.WithValue(ctx, unitSQLKey{}, record), batchRequest("racing", deviceTokens(size)))
		batchDone <- err
	}()
	select {
	case <-checked:
	case <-ctx.Done():
		t.Fatal("batch did not capture its units")
	}
	go func() { _, err := owner.Close(ctx, binding); closed <- err }()
	// A Close that refuses never reaches the checkpoint; fail on its error, not on the deadline.
	paused := make(chan error, 1)
	go func() { paused <- pause.Wait(ctx) }()
	select {
	case err := <-paused:
		require.NoError(t, err)
	case err := <-closed:
		require.NoError(t, err, "close ended before the checkpoint")
		t.Fatal("close finished before the checkpoint")
	}
	close(start)
	require.Eventually(t, func() bool {
		var blocked bool
		return db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", ownerPID).
			Scan(&blocked).Error == nil && blocked
	}, 5*time.Second, 20*time.Millisecond, "enqueue must wait on the replacement gate")
	require.NoError(t, pause.Release())
	require.NoError(t, <-closed)
	err := <-batchDone
	for _, model := range []any{&Command{}, &CommandUnit{}, &CommandBatch{}} {
		var count int64
		require.NoError(t, db.Model(model).Count(&count).Error)
		require.Zero(t, count, "%T persisted during a refused batch", model)
	}
	require.ErrorIs(t, err, unitswap.ErrBlocked)
	var refusal *EnqueueRejected
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, RejectDeviceReplaced, refusal.Code)
	gateQueries := 0
	for _, sql := range record.queries {
		if strings.Contains(sql, "unit_admission_gates") {
			gateQueries++
		}
	}
	require.Equal(t, 2, gateQueries)
	require.True(t, slices.ContainsFunc(record.queries, func(sql string) bool {
		return strings.Contains(sql, "ORDER BY device_id FOR UPDATE")
	}), "gate rows must be locked in device ID order")
	require.LessOrEqual(t, len(record.queries), 11)
	t.Logf("%d targets: %d gate statements, %d foreground statements", size, gateQueries, len(record.queries))
}

func TestBatchUnitPartialReplayPostgres(t *testing.T) {
	api := newPostgresApiOn(t, "dcunitreplay")
	tenant := fmt.Sprintf("replay%d", time.Now().UnixNano())
	ctx := core.WithTenant(t.Context(), tenant)
	v := batchUnitTargets{resolvedTarget{ResolvedUnit: unitswap.ResolvedUnit{Tenant: tenant}}}
	api.Replacement = v
	owner := unitswap.Owner{Store: api.RDB, CloseWork: func(*gorm.DB, unitswap.Binding) error { return nil }}
	binding := unitswap.Binding{Tenant: tenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: 4, Next: 9, Operation: uuid.NewString()}
	_, err := owner.Close(ctx, binding)
	require.NoError(t, err)
	_, err = owner.Release(ctx, binding, 9)
	require.NoError(t, err)

	req := batchRequest("partial", []string{"high", "low", "middle"})
	req.AllowPartial = true
	queries := api.RDB.Database.Callback().Query()
	readFailure := errors.New("failed to read unit gates")
	require.NoError(t, queries.After("gorm:query").Register("test:unit-read-failure", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]unitswap.Gate); ok {
			_ = tx.AddError(readFailure)
		}
	}))
	deferred, err := api.CreateCommandBatch(ctx, req)
	require.ErrorIs(t, err, readFailure)
	require.Nil(t, deferred)
	require.NoError(t, queries.Remove("test:unit-read-failure"))

	batch, err := api.CreateCommandBatch(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 2, batch.Accepted)
	require.NotNil(t, batch.Refusals)
	require.JSONEq(t, `[{"deviceToken":"low","code":"DEVICE_REPLACED","reason":"the checked physical unit is no longer admitting commands"}]`, string(*batch.Refusals))
	rows := commandsOf(t, api, ctx, batch.Token)
	require.Len(t, rows, 2)
	require.Equal(t, "high", rows[0].DeviceToken)
	require.Equal(t, "middle", rows[1].DeviceToken)
	require.EqualValues(t, 7, rows[0].DeviceIncarnation.Int64)
	var unit CommandUnit
	require.NoError(t, api.RDB.DB(ctx).Where("command_id = ?", rows[0].ID).Take(&unit).Error)
	require.True(t, unit.UnitGeneration.Valid)
	require.Zero(t, unit.UnitGeneration.Int64)

	v.beforeReturn = func() { t.Error("committed replay called the unit verifier") }
	api.Replacement = v
	replay, err := api.CreateCommandBatch(ctx, batchRequest(req.Token, []string{"low"}))
	require.NoError(t, err)
	require.Equal(t, batch.ID, replay.ID)
	require.Equal(t, batch.Accepted, replay.Accepted)
	require.Equal(t, rows, commandsOf(t, api, ctx, replay.Token))
}

func TestReplacementClosurePostgres(t *testing.T) {
	const instance = "dcreplaceclosure"
	const restartReceipt = "DC_TEST_COMMAND_CLOSURE_RECEIPT"
	if encoded := os.Getenv(restartReceipt); encoded != "" {
		t.Run("restart", func(t *testing.T) {
			var receipt unitswap.Receipt
			require.NoError(t, json.Unmarshal([]byte(encoded), &receipt))
			restarted := reopenPostgresApi(t, instance, len(Migrations))
			var writes int64
			count := func(tx *gorm.DB) { writes += tx.RowsAffected }
			require.NoError(t, restarted.RDB.Database.Callback().Update().After("gorm:update").
				Register("test:count-replayed-updates", count))
			require.NoError(t, restarted.RDB.Database.Callback().Create().After("gorm:create").
				Register("test:count-replayed-inserts", count))
			ctx := core.WithTenant(t.Context(), receipt.Tenant)
			again, err := restarted.ReplacementCommandOwner().Close(ctx, receipt.Binding)
			require.NoError(t, err)
			require.Equal(t, receipt, again)
			require.Zero(t, writes)
		})
		return
	}
	api := reopenPostgresApi(t, instance, len(Migrations))
	ctx := core.WithTenant(t.Context(), fmt.Sprintf("closure%d", time.Now().UnixNano()))
	tenant, _ := core.TenantFromContext(ctx)
	b := unitswap.Binding{Tenant: tenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: 42, Next: 7, Operation: uuid.NewString()}
	v := resolvedTarget{ResolvedUnit: unitswap.ResolvedUnit{Tenant: b.Tenant, DeviceID: b.DeviceID}}
	api.Replacement = v
	create := func(token string) *Command {
		row, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: token, DeviceToken: "dev", Name: "reset"})
		require.NoError(t, err)
		return row
	}
	inflight, requeued, waiting := create("inflight"), create("requeued"), create("waiting")
	pullCtx := WithPullUnit(ctx, v.ResolvedUnit)
	pulled, err := api.PullCommands(pullCtx, "dev", 1)
	require.NoError(t, err)
	require.Len(t, pulled, 1)
	require.Equal(t, inflight.ID, pulled[0].Command.ID)
	nonce := pulled[0].Command.DispatchNonce.String
	ok, err := api.AcknowledgeDelivery(pullCtx, inflight.Token, "dev")
	require.NoError(t, err)
	require.True(t, ok)
	retryNonce, claimed, err := api.MarkSent(ctx, requeued.ID)
	require.NoError(t, err)
	require.True(t, claimed)
	status, retired, err := api.ReleaseClaim(ctx, requeued.ID, retryNonce)
	require.NoError(t, err)
	require.True(t, retired)
	require.Equal(t, CommandQueued, status)
	finished := create("finished")
	finishedNonce, claimed, err := api.MarkSent(ctx, finished.ID)
	require.NoError(t, err)
	require.True(t, claimed)
	finished, err = api.MarkResponse(ctx, finished.Token, "dev", finishedNonce, true, ReachAnswered, nil, nil)
	require.NoError(t, err)
	parked := create("parked")
	parkedNonce, claimed, err := api.MarkSent(ctx, parked.ID)
	require.NoError(t, err)
	require.True(t, claimed)
	status, retired, err = api.ParkClaim(ctx, parked.Token, parkedNonce)
	require.NoError(t, err)
	require.True(t, retired)
	require.Equal(t, CommandParked, status)
	// Legacy command with a pinned device ID and no unit companion.
	legacy := pgCommand(t, api, ctx, "legacy", "dev", CommandHeld, time.Time{}, time.Time{}, "")
	require.NoError(t, api.RDB.DB(ctx).Model(legacy).Update("device_incarnation", b.DeviceID).Error)
	other := pgCommand(t, api, ctx, "other", "dev", CommandQueued, time.Time{}, time.Time{}, "")
	require.NoError(t, api.RDB.DB(ctx).Model(other).Update("device_incarnation", b.DeviceID+1).Error)

	owner := api.ReplacementCommandOwner()
	receipt, err := owner.Close(ctx, b)
	require.NoError(t, err)

	t.Run("different outcomes", func(t *testing.T) {
		for _, want := range []struct {
			token   string
			outcome CommandOutcome
		}{
			{waiting.Token, OutcomeNotDelivered}, {legacy.Token, OutcomeNotDelivered},
			{inflight.Token, OutcomeUnknown}, {requeued.Token, OutcomeUnknown}, {parked.Token, OutcomeUnknown},
		} {
			row := commandRow(t, api, ctx, want.token)
			require.Equal(t, CommandFailed.String(), row.Status)
			require.Equal(t, want.outcome.String(), row.Outcome.String)
			var unit CommandUnit
			require.NoError(t, api.RDB.DB(ctx).Where("command_id = ?", row.ID).Take(&unit).Error)
			require.Equal(t, b.Operation, unit.ClosingOperation.String)
			require.Equal(t, string(RejectDeviceReplaced), unit.ClosureReason.String)
			require.Equal(t, row.ID != legacy.ID, unit.UnitGeneration.Valid)
		}
		require.Equal(t, finished, commandRow(t, api, ctx, finished.Token))
		assertStatus(t, api, ctx, other.Token, CommandQueued)
	})
	t.Run("late answer", func(t *testing.T) {
		before := commandRow(t, api, ctx, inflight.Token)
		payload := "late"
		_, err := api.MarkResponse(ctx, inflight.Token, "dev", nonce, true, ReachAnswered, &payload, nil)
		require.ErrorIs(t, err, ErrCommandNotAnswerable)
		_, err = api.RecordPulledResponse(pullCtx, inflight.Token, "dev", true, &payload, nil)
		require.ErrorIs(t, err, unitswap.ErrBlocked)
		ok, err := api.AcknowledgeDelivery(pullCtx, inflight.Token, "dev")
		require.ErrorIs(t, err, unitswap.ErrBlocked)
		require.False(t, ok)
		require.True(t, before.DeliveredTime.Valid)
		require.False(t, before.RespondedTime.Valid)
		require.Equal(t, before, commandRow(t, api, ctx, inflight.Token))
		_, err = api.MarkResponse(ctx, finished.Token, "dev", finishedNonce, false, ReachAnswered, nil, nil)
		require.ErrorIs(t, err, ErrCommandNotAnswerable)
		require.Equal(t, finished, commandRow(t, api, ctx, finished.Token))
	})
	t.Run("restart", func(t *testing.T) {
		before := commandRow(t, api, ctx, waiting.Token)
		encoded, err := json.Marshal(receipt)
		require.NoError(t, err)
		cmd := dctest.Subprocess(t.Context(), t)
		cmd.Env = append(os.Environ(), restartReceipt+"="+string(encoded))
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		require.Equal(t, before, commandRow(t, api, ctx, waiting.Token))
	})
	t.Run("parked after release", func(t *testing.T) {
		before := commandRow(t, api, ctx, parked.Token)
		_, err := owner.Release(ctx, b, b.Next)
		require.NoError(t, err)
		_, err = api.MarkResponse(ctx, parked.Token, "dev", parkedNonce, true, ReachAnswered, nil, nil)
		require.ErrorIs(t, err, ErrCommandNotAnswerable)
		v.Generation = b.Next
		api.Replacement = v
		fresh := create("fresh")
		rows, err := api.PullCommands(WithPullUnit(ctx, v.ResolvedUnit), "dev", 10)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, fresh.ID, rows[0].Command.ID)
		require.Equal(t, before, commandRow(t, api, ctx, parked.Token))
	})
}
