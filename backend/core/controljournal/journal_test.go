// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func journalDB(t *testing.T) *rdb.RdbManager {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&Policy{}, &Row{}, &ActivationStage{}))
	return &rdb.RdbManager{Database: db}
}

type evidenceShardResolver struct{}

func (evidenceShardResolver) ShardGroup(string) (int, error) { return 1, nil }

func TestJournalUsesTenantShard(t *testing.T) {
	home, shard := journalDB(t), journalDB(t)
	require.NoError(t, rdb.RegisterTenantScoping(home.Database))
	require.NoError(t, shard.Database.AutoMigrate(&rdb.PurgedTenant{}))
	require.NoError(t, home.EnableSharding(evidenceShardResolver{}, map[int]*gorm.DB{1: shard.Database}))
	j := New(nil, home, StageCommandEnqueue, nil)
	require.True(t, j.Try(Row{TenantId: "remote", Stage: StageCommandEnqueue, EffectID: "before-move",
		Placement: rdb.EvidencePlacement{Group: 0, Known: true}}))
	require.True(t, j.Try(Row{TenantId: "remote", Stage: StageCommandEnqueue, EffectID: "remote-command"}))
	require.NoError(t, j.Close(context.Background()))
	ctx := core.WithTenant(context.Background(), "remote")
	var rows []Row
	require.NoError(t, home.DB(ctx).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "remote-command", rows[0].EffectID)
	var count int64
	require.NoError(t, home.Database.WithContext(core.WithSystemContext(ctx)).Model(&Row{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestParkedExpansionDoesNotStarveBoundaryReceipts(t *testing.T) {
	db := journalDB(t)
	j := New(nil, db, StageCommandEnqueue, nil)
	parked, resume := make(chan struct{}), make(chan struct{})
	defer func() {
		close(resume)
		require.NoError(t, j.Close(context.Background()))
	}()
	require.True(t, j.TryWork(StageCommandEnqueue, 1000, func(_ context.Context, emit func(Row)) {
		close(parked)
		<-resume
	}))
	<-parked
	require.True(t, j.TryWork(StageCommandDispatch, 1, func(_ context.Context, emit func(Row)) {
		emit(Row{TenantId: "second", Stage: StageCommandDispatch, EffectID: "boundary"})
	}))
	require.Eventually(t, func() bool {
		var count int64
		return db.Database.Model(&Row{}).Where("effect_id = ?", "boundary").Count(&count).Error == nil && count == 1
	}, time.Second, 10*time.Millisecond)
}

func TestJournalKeepsTimeoutAndBaselineOutcome(t *testing.T) {
	db := journalDB(t)
	journal := &Journal{db: db}
	row := Row{TenantId: "a", Stage: StageCommandEnqueue, EffectID: "cmd-a", Point: "dim",
		Decision: ClaimReadFailure(context.DeadlineExceeded), Baseline: BaselineCommitted}
	journal.persist(context.Background(), row.TenantId, []Row{row})
	// Retrying the same append after losing its acknowledgement must not change the record.
	row.Decision = control.DecisionFromVerdict(control.Verdict{Outcome: control.OutcomeAdmitted})
	journal.persist(context.Background(), row.TenantId, []Row{row})
	var rows []Row
	require.NoError(t, db.Database.Find(&rows).Error)
	require.Len(t, rows, 1)
	got := rows[0]
	require.Equal(t, control.OutcomeUnknown, got.Decision.Result)
	require.Equal(t, control.ReasonTimeout, got.Decision.Reason)
	require.Empty(t, got.Decision.ClaimToken)
	require.Nil(t, got.Decision.Generation)
	require.Equal(t, control.ModeShadow, got.Mode)
	require.Equal(t, control.ActionContinue, got.Action)
	require.Equal(t, BaselineCommitted, got.Baseline)
	require.Equal(t, control.UnknownDecision(control.ReasonClaimStoreUnavailable), ClaimReadFailure(errors.New("offline")))
}

func TestJournalKeepsDecisionPolicyAcrossFlush(t *testing.T) {
	db := journalDB(t)
	j := &Journal{db: db, queue: make(chan Row, 3)}
	raw := control.Decision{Result: control.OutcomeWouldRefuse, Reason: control.ReasonControlHold, ClaimToken: "hold"}
	active := control.Activation{PolicyStamp: control.PolicyStamp{Tenant: "a", Revision: 7}, Mode: control.ModeShadow, Verified: true}
	row := Row{TenantId: "a", Stage: StageCommandDispatch, EffectID: "captured", Decision: raw}
	require.Equal(t, control.ActionContinue, j.BoundaryFor(&row, active, active.PolicyStamp))
	require.True(t, j.Try(row))
	row.EffectID = "inherited"
	active.Revision = 0
	j.BoundaryFor(&row, active, active.PolicyStamp)
	require.True(t, j.Try(row))
	require.True(t, j.Try(Row{TenantId: "a", Stage: row.Stage, EffectID: "legacy", Decision: raw}))

	// The projection advances while these receipts wait in the same batch.
	require.NoError(t, db.Database.Create(&Policy{TenantId: "a", Revision: 9,
		Requested: control.ModeInherit, Effective: control.ModeShadow}).Error)
	j.persist(t.Context(), "a", []Row{<-j.queue, <-j.queue, <-j.queue})
	for _, tc := range []struct {
		id       string
		revision int64
		source   string
	}{{"captured", 7, "DECISION"}, {"inherited", 0, "DECISION"}, {"legacy", 9, "FLUSH"}} {
		var got Row
		require.NoError(t, db.Database.Where("effect_id = ?", tc.id).Take(&got).Error)
		require.Equal(t, tc.revision, got.PolicyRevision, tc.id)
		require.Equal(t, tc.source, got.PolicyRevisionSource, tc.id)
		require.Equal(t, raw, got.Decision)
		require.Equal(t, control.ActionContinue, got.Action)
		require.Equal(t, control.ModeShadow, got.Mode)
	}
}

func TestFlushKeepsTheResolvedModeAndAction(t *testing.T) {
	db := journalDB(t)
	j := &Journal{db: db, queue: make(chan Row, 1)}
	require.NoError(t, db.Database.Create(&Policy{TenantId: "a", Revision: 9,
		Requested: control.ModeInherit, Effective: control.ModeShadow}).Error)
	j.persist(t.Context(), "a", []Row{{TenantId: "a", Stage: StageCommandDispatch, EffectID: "deferred",
		Mode: control.ModeEnforce, Action: control.ActionDefer, Decision: control.UnknownDecision(control.ReasonTimeout)}})
	var got Row
	require.NoError(t, db.Database.Where("effect_id = ?", "deferred").Take(&got).Error)
	require.Equal(t, control.ModeEnforce, got.Mode)
	require.Equal(t, control.ActionDefer, got.Action)
	require.EqualValues(t, 9, got.PolicyRevision)
	require.Equal(t, "FLUSH", got.PolicyRevisionSource)
}

func TestBoundaryOnlyAttributesVerifiedTenantPolicy(t *testing.T) {
	var j *Journal
	row := Row{TenantId: "a", Decision: control.UnknownDecision(control.ReasonTimeout)}
	active := control.Activation{PolicyStamp: control.PolicyStamp{Tenant: "a", Epoch: 2, Revision: 7},
		Mode: control.ModeEnforce, Verified: true}
	for _, stage := range []Stage{StageCommandEnqueue, StageCommandDispatch, StageCampaignFiring, StageAttributeObservation} {
		row.Stage = stage
		require.Equal(t, control.ActionContinue, j.Boundary(stage, row.Decision))
		// The switched-off build holds the same policy in SHADOW.
		mode, action := control.ModeShadow, control.ActionContinue
		if control.Enforced {
			mode, action = control.ModeEnforce, control.ActionDefer
		}
		require.Equal(t, action, j.BoundaryFor(&row, active, active.PolicyStamp))
		require.Equal(t, mode, row.Mode)
		require.Equal(t, "DECISION", row.PolicyRevisionSource)
		require.Equal(t, active.Revision, row.PolicyRevision)
	}
	for _, invalid := range []control.Activation{
		{PolicyStamp: active.PolicyStamp, Mode: control.ModeEnforce},
		{PolicyStamp: control.PolicyStamp{Tenant: "b", Revision: 9}, Mode: control.ModeShadow, Verified: true},
		{PolicyStamp: control.PolicyStamp{Tenant: "a", Revision: -1}, Mode: control.ModeShadow, Verified: true},
		{PolicyStamp: control.PolicyStamp{Tenant: "a", Revision: 9}, Mode: control.ModeEnforce, Verified: true},
	} {
		j.BoundaryFor(&row, invalid, invalid.PolicyStamp)
		require.Empty(t, row.PolicyRevisionSource)
		require.Zero(t, row.PolicyRevision)
	}
}

// The boundary hands the gate the row's capture instant, so evidence is judged at the effect and
// not at whatever later moment the row is resolved; an uncaptured row is being decided now.
func TestBoundaryForwardsTheEffectInstantToTheGate(t *testing.T) {
	var seen []time.Time
	resolveActionAt = func(active control.Activation, evidence control.PolicyStamp, raw control.Decision,
		at time.Time) control.Resolution {
		seen = append(seen, at)
		return control.ResolveActionAt(active, evidence, raw, at)
	}
	t.Cleanup(func() { resolveActionAt = control.ResolveActionAt })
	var j *Journal
	captured := time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)
	row := Row{TenantId: "a", Stage: StageCommandEnqueue, CapturedAt: captured,
		Decision: control.UnknownDecision(control.ReasonTimeout)}
	j.BoundaryFor(&row, control.Activation{}, control.PolicyStamp{})
	require.Equal(t, []time.Time{captured}, seen)
	row.CapturedAt = time.Time{}
	before := time.Now()
	j.BoundaryFor(&row, control.Activation{}, control.PolicyStamp{})
	after := time.Now()
	require.Len(t, seen, 2)
	require.False(t, seen[1].Before(before) || seen[1].After(after), "an uncaptured row is decided now: %v", seen[1])
}

func TestPolicyReadsAreTenantSpecificAndFailToShadow(t *testing.T) {
	db := journalDB(t)
	for _, p := range []Policy{
		{TenantId: "a", Requested: control.ModeShadow, Effective: control.ModeShadow, Revision: 3},
		{TenantId: "b", Requested: control.Mode("ENFORCE"), Effective: control.Mode("ENFORCE"), Revision: 8},
		{TenantId: "blank", Revision: 1},
	} {
		require.NoError(t, db.Database.Create(&p).Error)
	}
	for _, tc := range []struct {
		tenant string
		rev    int64
		fails  bool
	}{{"a", 3, false}, {"b", 0, true}, {"blank", 0, true}, {"absent", 0, false}} {
		mode, revision, err := readPolicy(core.WithTenant(context.Background(), tc.tenant), db)
		require.Equal(t, control.ModeShadow, mode, tc.tenant)
		require.Equal(t, tc.rev, revision, tc.tenant)
		require.Equal(t, tc.fails, err != nil, tc.tenant)
	}
	require.NoError(t, db.Database.Migrator().DropTable(&Policy{}))
	mode, _, err := readPolicy(core.WithTenant(context.Background(), "a"), db)
	require.Error(t, err)
	require.Equal(t, control.ModeShadow, mode)
}

// A delayed observation of a promoted SHADOW return can see UM's COMMIT
// before the owner. Installing it would make ACK reject its own revision.
func TestPolicyRefreshDefersToActivationStage(t *testing.T) {
	db := journalDB(t)
	ctx := core.WithTenant(t.Context(), "a")
	stage := ActivationStage{TenantId: "a", PreparedEpoch: 2, PreparedRevision: 7}
	j := &Journal{db: db, source: func(context.Context, string) (Policy, error) {
		return Policy{TenantId: "a", Requested: control.ModeShadow, Effective: control.ModeShadow, Revision: 7}, nil
	}}
	require.NoError(t, db.Database.Create(&stage).Error)
	require.NoError(t, j.refreshPolicy(ctx, "a"))
	var count int64
	require.NoError(t, db.Database.Model(&Policy{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Database.Delete(&stage).Error)
	require.NoError(t, j.refreshPolicy(ctx, "a"))
	_, rev, err := readPolicy(ctx, db)
	require.NoError(t, err)
	require.EqualValues(t, 7, rev)
}

func TestJournalMaterializesCurrentPolicyWithoutDowngrading(t *testing.T) {
	db := journalDB(t)
	ctx := core.WithTenant(context.Background(), "a")
	source := func(context.Context, string) (Policy, error) {
		return Policy{TenantId: "a", Requested: control.ModeShadow, Effective: control.ModeShadow, Revision: 7}, nil
	}
	j := &Journal{db: db, source: source}
	require.NoError(t, j.refreshPolicy(ctx, "a"))
	mode, revision, err := readPolicy(ctx, db)
	require.NoError(t, err)
	require.Equal(t, control.ModeShadow, mode)
	require.Equal(t, int64(7), revision)
	j.source = func(context.Context, string) (Policy, error) {
		return Policy{TenantId: "a", Requested: control.ModeInherit, Effective: control.ModeShadow, Revision: 6}, nil
	}
	require.NoError(t, db.Database.Model(&Policy{}).Where("tenant_id = ?", "a").Update("synced_at", time.Time{}).Error)
	require.NoError(t, j.refreshPolicy(ctx, "a"))
	_, revision, err = readPolicy(ctx, db)
	require.NoError(t, err)
	require.Equal(t, int64(7), revision)
}

func TestAuditQueueSaturationAndRetryAreBounded(t *testing.T) {
	queue := make(chan Row, 1)
	done := make(chan struct{})
	close(done)
	journal := &Journal{queue: queue, done: done}
	row := Row{TenantId: "a", Stage: StageCommandEnqueue, EffectID: "first"}
	require.True(t, journal.Try(row))
	row.EffectID = "second"
	require.False(t, journal.Try(row))
	require.Equal(t, "first", (<-queue).EffectID)

	attempts := 0
	err := retryAppend(context.Background(), dbTimeout, func(context.Context) error {
		attempts++
		return errors.New("offline")
	})
	require.Error(t, err)
	require.Equal(t, 2, attempts)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, journal.Close(ctx))
	require.False(t, journal.Try(row))
}

type postgresLockFixture struct{ gorm.Dialector }

func (postgresLockFixture) Name() string { return "postgres" }

// contendCapacityLock runs real transactions on the single SQLite connection, substituting the
// PostgreSQL advisory-lock query (and the purge fence's table lock): busy decides, per tenant and per attempt for that tenant,
// whether the lock is contended. Each contended attempt is signalled on the returned channel and
// counted in attempts.
func contendCapacityLock(t *testing.T, db *rdb.RdbManager, busy func(tenant string, attempt int) bool) (<-chan string, map[string]int) {
	t.Helper()
	db.Database.Dialector = postgresLockFixture{db.Database.Dialector}
	contended := make(chan string, 1024)
	attempts := map[string]int{}
	require.NoError(t, db.Database.Callback().Row().Before("gorm:row").Register("test:capacity_lock", func(tx *gorm.DB) {
		if !strings.HasPrefix(tx.Statement.SQL.String(), "SELECT pg_try_advisory_xact_lock(") {
			return
		}
		tenant, _ := tx.Statement.Vars[0].(string)
		attempts[tenant]++
		tx.Statement.SQL.Reset()
		tx.Statement.Vars = nil
		if busy(tenant, attempts[tenant]) {
			tx.Statement.SQL.WriteString("SELECT FALSE")
			contended <- tenant
			return
		}
		tx.Statement.SQL.WriteString("SELECT TRUE")
	}))
	// A journal over a live manager also fences captures against purges with a PostgreSQL table
	// lock; SQLite's single connection already serializes it.
	require.NoError(t, db.Database.Callback().Raw().Before("gorm:raw").Register("test:purge_fence", func(tx *gorm.DB) {
		if strings.HasPrefix(tx.Statement.SQL.String(), "LOCK TABLE purged_tenants") {
			tx.Statement.SQL.Reset()
			tx.Statement.SQL.WriteString("SELECT 1")
		}
	}))
	return contended, attempts
}

func TestJournalRetriesContendedCapacityLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := journalDB(t)
		pool, err := db.Database.DB()
		require.NoError(t, err)
		contended, attempts := contendCapacityLock(t, db, func(_ string, attempt int) bool { return attempt <= 2 })
		journal := &Journal{db: db, maxRows: 1}
		row := Row{TenantId: "a", Stage: StageCommandDispatch, EffectID: "command/nonce"}
		done := make(chan struct{})
		go func() {
			journal.settle(t.Context(), journal.persistTurn(t.Context(), []Row{row}))
			close(done)
		}()
		for range 2 {
			select {
			case <-contended:
			case <-done:
				t.Fatal("journal stopped before the lock could be acquired")
			}
			synctest.Wait()
			require.Zero(t, pool.Stats().InUse, "capacity contention must roll back before waiting")
		}
		<-done
		var receipt Row
		require.NoError(t, db.Database.Take(&receipt).Error)
		require.Equal(t, row.EffectID, receipt.EffectID)
		require.Equal(t, 3, attempts["a"])
	})
}

// A contended tenant's first attempt does not hold up the other groups of its batch: each is
// written once before any retry, and the contended group is handed back to be retried.
func TestJournalContendedTenantDoesNotDelayItsBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := journalDB(t)
		_, attempts := contendCapacityLock(t, db, func(tenant string, _ int) bool { return tenant == "a" })
		journal := &Journal{db: db, maxRows: 10}
		started := time.Now()
		// "a" sorts first, so it is the group that would hold the batch if retried in place.
		pending := journal.persistTurn(t.Context(), []Row{
			{TenantId: "a", Stage: StageCommandDispatch, EffectID: "a/nonce"},
			{TenantId: "b", Stage: StageCommandDispatch, EffectID: "b/nonce"},
		})
		require.Zero(t, time.Since(started), "no group waited for another")
		var receipts []Row
		require.NoError(t, db.Database.Find(&receipts).Error)
		require.Len(t, receipts, 1)
		require.Equal(t, "b/nonce", receipts[0].EffectID)
		require.Len(t, pending, 1)
		require.Equal(t, "a", pending[0].tenant)
		require.Equal(t, started.Add(dbTimeout), pending[0].deadline)
		require.Equal(t, map[string]int{"a": 1, "b": 1}, attempts)
	})
}

// A tenant whose first attempt is slow spends its own budget, not the next tenant's: each group
// of a batch is given a budget of its own.
func TestJournalSlowTenantDoesNotSpendTheNextTenantsBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := journalDB(t)
		require.NoError(t, db.Database.Callback().Query().Before("gorm:query").Register("test:slow_policy", func(tx *gorm.DB) {
			tenant, _ := core.TenantFromContext(tx.Statement.Context)
			if _, policy := tx.Statement.Dest.(*Policy); policy && tenant == "a" {
				time.Sleep(2 * dbTimeout) // more than the whole of a budget
			}
		}))
		journal := &Journal{db: db, maxRows: 10}
		started := time.Now()
		pending := journal.persistTurn(t.Context(), []Row{
			{TenantId: "a", Stage: StageCommandDispatch, EffectID: "a/nonce"},
			{TenantId: "b", Stage: StageCommandDispatch, EffectID: "b/nonce"},
		})
		require.GreaterOrEqual(t, time.Since(started), 2*dbTimeout, "the slow tenant overran its budget")
		require.Empty(t, pending)
		var receipts []Row
		require.NoError(t, db.Database.Find(&receipts).Error)
		require.Len(t, receipts, 1, "the next tenant is written in a budget of its own")
		require.Equal(t, "b/nonce", receipts[0].EffectID)
	})
}

// A tenant whose capacity lock stays contended does not hold the writer: a later receipt for
// another tenant is written while the contended one waits for its retry, and the contended
// tenant keeps being retried until its own deadline.
func TestJournalContendedTenantDoesNotHoldUpOtherTenants(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := journalDB(t)
		require.NoError(t, db.Database.AutoMigrate(&rdb.PurgedTenant{}))
		j := New(nil, db, StageCommandDispatch, nil)
		// Cache the SQLite store before the fixture renames the dialect.
		require.NotNil(t, j.EvidenceDB(core.WithTenant(t.Context(), "a")))
		contended, attempts := contendCapacityLock(t, db, func(tenant string, _ int) bool { return tenant == "a" })
		started := time.Now()
		require.True(t, j.Try(Row{TenantId: "a", Stage: StageCommandDispatch, EffectID: "a/nonce"}))
		select {
		case tenant := <-contended:
			require.Equal(t, "a", tenant)
		case <-time.After(dbTimeout):
			t.Fatal("the contended tenant's append never reached the capacity lock")
		}
		synctest.Wait()
		require.True(t, j.Try(Row{TenantId: "b", Stage: StageCommandDispatch, EffectID: "b/nonce"}))
		// Read while the writer is idle: no transaction is open, and no time has passed.
		synctest.Wait()
		require.Zero(t, time.Since(started), "the other tenant did not wait for the contended one")
		var receipts []Row
		require.NoError(t, db.Database.Find(&receipts).Error)
		require.Len(t, receipts, 1, "the other tenant is written while the contended one waits")
		require.Equal(t, "b/nonce", receipts[0].EffectID)
		require.NoError(t, j.Close(context.Background()))
		require.Equal(t, dbTimeout, time.Since(started), "the contended tenant is retried until its own deadline")
		require.Greater(t, attempts["a"], 2, "the contended tenant is retried, not given up on")
		require.Equal(t, 1, attempts["b"])
	})
}

func TestJournalRetriesWhileDispatchQueueStaysBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := journalDB(t)
		db.Database.Logger = db.Database.Logger.LogMode(logger.Silent)
		require.NoError(t, db.Database.AutoMigrate(&rdb.PurgedTenant{}))
		j := New(nil, db, StageCommandDispatch, nil)
		defer func() { require.NoError(t, j.Close(context.Background())) }()
		require.NotNil(t, j.EvidenceDB(core.WithTenant(t.Context(), "contended")))

		started := time.Now()
		deadline := started.Add(dbTimeout)
		contended, _ := contendCapacityLock(t, db, func(tenant string, _ int) bool {
			if tenant == "traffic" {
				time.Sleep(2 * retryDelay)
				return false
			}
			return time.Now().Before(started.Add(dbTimeout / 4))
		})
		target := Row{TenantId: "contended", Stage: StageCommandDispatch, EffectID: "released-lock"}
		require.True(t, j.Try(target))
		select {
		case tenant := <-contended:
			require.Equal(t, target.TenantId, tenant)
		case <-time.After(dbTimeout):
			t.Fatal("the first attempt never reached the capacity lock")
		}

		// Every dispatch batch takes long enough for this backlog to stay ready past
		// the retry deadline, even if the writer gives every turn to dispatch.
		const traffic = writeBatch * (int(dbTimeout/(2*retryDelay)) + 2)
		require.True(t, j.TryWork(StageCommandDispatch, traffic, func(_ context.Context, emit func(Row)) {
			for range traffic {
				emit(Row{TenantId: "traffic", Stage: StageCommandDispatch, EffectID: "busy"})
			}
		}))
		time.Sleep(dbTimeout / 2)
		require.Positive(t, len(j.dispatchRows), "dispatch should still be backlogged")
		ctx, cancel := context.WithDeadline(t.Context(), deadline)
		defer cancel()
		var receipt Row
		require.NoError(t, db.Database.WithContext(ctx).Where("effect_id = ?", target.EffectID).Take(&receipt).Error,
			"the released lock's receipt must be visible while dispatch is backlogged")
		require.True(t, time.Now().Before(deadline), "the receipt must be written before its retry deadline")
	})
}

func TestJournalRetriesWhileAllInputQueuesAreIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := journalDB(t)
		require.NoError(t, db.Database.AutoMigrate(&rdb.PurgedTenant{}))
		j := New(nil, db, StageCommandDispatch, nil)
		defer func() { require.NoError(t, j.Close(context.Background())) }()
		require.NotNil(t, j.EvidenceDB(core.WithTenant(t.Context(), "idle")))

		var locked atomic.Bool
		locked.Store(true)
		contended, _ := contendCapacityLock(t, db, func(string, int) bool { return locked.Load() })
		require.True(t, j.Try(Row{TenantId: "idle", Stage: StageCommandDispatch, EffectID: "pending"}))
		require.Equal(t, "idle", <-contended)
		locked.Store(false)

		// All inputs remain open and idle. Only the retry timer can wake the
		// writer before the assertion. Allow for retry jitter.
		time.Sleep(2 * retryDelay)
		synctest.Wait()
		var receipt Row
		require.NoError(t, db.Database.Take(&receipt).Error, "retry must persist before Close")
		require.Equal(t, "pending", receipt.EffectID)
	})
}

func TestJournalCountsEveryOverflowGroupInOneDispatchTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := journalDB(t)
		db.Database.Logger = db.Database.Logger.LogMode(logger.Silent)
		require.NoError(t, db.Database.AutoMigrate(&rdb.PurgedTenant{}))
		j := New(nil, db, StageCommandDispatch, nil)
		defer func() { require.NoError(t, j.Close(context.Background())) }()
		require.NotNil(t, j.EvidenceDB(core.WithTenant(t.Context(), "0")))
		j.metrics = &metrics{
			dropped: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_dropped"}, []string{"stage", "reason"}),
		}

		const limit = 64
		lastTenant := strconv.Itoa(limit - 1)
		lastStarted := make(chan struct{})
		resume := make(chan struct{})
		resumeWriter := sync.OnceFunc(func() { close(resume) })
		defer resumeWriter()
		var locked atomic.Bool
		locked.Store(true)
		_, attempts := contendCapacityLock(t, db, func(tenant string, attempt int) bool {
			if tenant == lastTenant && attempt == 1 {
				close(lastStarted)
				<-resume
			}
			return locked.Load()
		})

		for i := range limit {
			require.True(t, j.Try(Row{TenantId: strconv.Itoa(i), Stage: StageCommandDispatch, EffectID: "retained"}))
			synctest.Wait()
		}
		select {
		case <-lastStarted:
		default:
			t.Fatal("the final retained group never reached its first append")
		}
		// The writer is held on group 64 while the dispatch worker buffers
		// both overflowing groups for the same subsequent write turn.
		require.True(t, j.TryWork(StageCommandDispatch, 2, func(_ context.Context, emit func(Row)) {
			emit(Row{TenantId: "overflow-a", Stage: StageCommandDispatch, EffectID: "overflow"})
			emit(Row{TenantId: "overflow-b", Stage: StageCommandDispatch, EffectID: "overflow"})
		}))
		synctest.Wait()
		require.Len(t, j.dispatchRows, 2)
		resumeWriter()
		synctest.Wait()
		dropped := testutil.ToFloat64(j.metrics.dropped.WithLabelValues(string(StageCommandDispatch), "queue_full"))
		locked.Store(false)
		require.NoError(t, j.Close(context.Background()))
		require.EqualValues(t, 2, dropped)

		var tenants []string
		require.NoError(t, db.Database.Model(&Row{}).Pluck("tenant_id", &tenants).Error)
		want := make([]string, limit)
		for i := range want {
			want[i] = strconv.Itoa(i)
		}
		require.ElementsMatch(t, want, tenants)
		require.Equal(t, 1, attempts["overflow-a"])
		require.Equal(t, 1, attempts["overflow-b"])
	})
}

func TestJournalBoundsPendingGroupsAndCountsLostRows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := journalDB(t)
		db.Database.Logger = db.Database.Logger.LogMode(logger.Silent)
		require.NoError(t, db.Database.AutoMigrate(&rdb.PurgedTenant{}))
		j := New(nil, db, StageCommandEnqueue, nil)
		defer func() { require.NoError(t, j.Close(context.Background())) }()
		require.NotNil(t, j.EvidenceDB(core.WithTenant(t.Context(), "0")))
		j.metrics = &metrics{
			dropped: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_dropped"}, []string{"stage", "reason"}),
		}
		release := time.Now().Add(2 * retryDelay)
		contendCapacityLock(t, db, func(string, int) bool {
			return time.Now().Before(release)
		})

		// Expansion emits one group per tenant. Each overflow row must be counted
		// under its own stage, even when its group has mixed stages.
		const limit = queueSize / writeBatch
		require.True(t, j.TryWork(StageCommandEnqueue, 2*(limit+1), func(_ context.Context, emit func(Row)) {
			for i := range limit + 1 {
				tenant := strconv.Itoa(i)
				emit(Row{TenantId: tenant, Stage: StageCommandEnqueue, EffectID: "enqueue"})
				emit(Row{TenantId: tenant, Stage: StageCommandDispatch, EffectID: "dispatch"})
			}
		}))
		require.NoError(t, j.Close(context.Background()))
		var stored int64
		require.NoError(t, db.Database.Model(&Row{}).Count(&stored).Error)
		require.EqualValues(t, 2*limit, stored, "only the retained groups should be written when the locks clear")
		require.NoError(t, db.Database.Model(&Row{}).Where("tenant_id = ?", strconv.Itoa(limit)).Count(&stored).Error)
		require.Zero(t, stored, "overflow should drop the new group")
		for _, stage := range []Stage{StageCommandEnqueue, StageCommandDispatch} {
			require.EqualValues(t, 1, testutil.ToFloat64(j.metrics.dropped.WithLabelValues(string(stage), "queue_full")))
		}
	})
}

func TestJournalCapacityRetryStopsAtDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := journalDB(t)
		started := time.Now()
		finalAttempts := 0
		_, attempts := contendCapacityLock(t, db, func(string, int) bool {
			if !time.Now().Before(started.Add(dbTimeout)) {
				finalAttempts++
			}
			return true
		})
		journal := &Journal{db: db, maxRows: 1}
		journal.settle(t.Context(), journal.persistTurn(t.Context(),
			[]Row{{TenantId: "a", Stage: StageCommandDispatch, EffectID: "command/nonce"}}))
		require.Equal(t, dbTimeout, time.Since(started), "the retry is bounded by the group's own deadline")
		require.Greater(t, attempts["a"], 2)
		require.Equal(t, 1, finalAttempts)
	})
}

func TestJournalRetriesCapacityAtDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := journalDB(t)
		started := time.Now()
		deadline := started.Add(dbTimeout)
		_, attempts := contendCapacityLock(t, db, func(string, int) bool {
			return time.Now().Before(deadline.Add(-time.Millisecond))
		})
		var writeDeadline time.Time
		require.NoError(t, db.Database.Callback().Create().Before("gorm:create").Register("test:final_write_deadline", func(tx *gorm.DB) {
			writeDeadline, _ = tx.Statement.Context.Deadline()
		}))
		j := &Journal{db: db, maxRows: 1}
		row := Row{TenantId: "a", Stage: StageCommandDispatch, EffectID: "command/nonce"}
		pending := j.persistTurn(t.Context(), []Row{row})
		// The lock clears after this poll, with less than one minimum retry interval left.
		time.Sleep(dbTimeout - retryDelay/4)
		pending = j.retryPending(t.Context(), pending)
		require.Len(t, pending, 1)
		j.settle(t.Context(), pending)

		var receipt Row
		require.NoError(t, db.Database.Take(&receipt).Error)
		require.Equal(t, row.EffectID, receipt.EffectID)
		require.Equal(t, 3, attempts[row.TenantId])
		require.Equal(t, deadline, time.Now())
		require.True(t, writeDeadline.After(deadline) && !writeDeadline.After(deadline.Add(retryDelay)),
			"the final write has at most one retry interval to complete, got deadline %s", writeDeadline)
	})
}

func TestDelayedReceiptCannotCrossCompletedPurge(t *testing.T) {
	db := journalDB(t)
	require.NoError(t, db.Database.AutoMigrate(&rdb.PurgedTenant{}))
	j := &Journal{db: db, queue: make(chan Row, 2)}
	require.True(t, j.Try(Row{TenantId: "reused", Stage: StageCommandEnqueue, EffectID: "before-purge"}))
	old := <-j.queue
	time.Sleep(time.Millisecond)
	now := time.Now().UTC()
	require.NoError(t, db.Database.Create(&rdb.PurgedTenant{Token: "reused", Epoch: now, PlantedAt: now, CompletedAt: &now}).Error)
	time.Sleep(time.Millisecond)
	require.True(t, j.Try(Row{TenantId: "reused", Stage: StageCommandEnqueue, EffectID: "after-purge"}))
	j.persist(context.Background(), "reused", []Row{old, <-j.queue})
	var rows []Row
	require.NoError(t, db.Database.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "after-purge", rows[0].EffectID)
}

func TestRetentionUsesInsertionTimeAndCapsDurableRows(t *testing.T) {
	db := journalDB(t)
	old := Row{TenantId: "retention", Stage: StageCommandEnqueue, EffectID: "expired"}
	require.NoError(t, db.Database.Create(&old).Error)
	require.NoError(t, db.Database.Exec("UPDATE control_admission_journal SET inserted_at = ?", time.Now().Add(-8*24*time.Hour)).Error)
	j := &Journal{db: db, maxRows: 1, queue: make(chan Row, 2)}
	require.True(t, j.Try(Row{TenantId: old.TenantId, Stage: old.Stage, EffectID: "new"}))
	require.True(t, j.Try(Row{TenantId: old.TenantId, Stage: old.Stage, EffectID: "over-cap"}))
	j.persist(context.Background(), old.TenantId, []Row{<-j.queue, <-j.queue})
	var rows []Row
	require.NoError(t, db.Database.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "new", rows[0].EffectID)
}

func TestRetentionCapacityCountsOnlyNewKeys(t *testing.T) {
	for _, tc := range []struct {
		name string
		seed bool
	}{
		{"stored duplicate", true},
		{"duplicate in batch", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := journalDB(t)
			require.NoError(t, rdb.RegisterTenantScoping(db.Database))
			j := &Journal{db: db, maxRows: 2, metrics: &metrics{
				dropped: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_dropped"}, []string{"stage", "reason"}),
			}}
			ctx := core.WithTenant(t.Context(), "a")
			first := Row{TenantId: "a", Stage: StageCommandEnqueue, EffectID: "command", Point: "first", Baseline: "original"}
			if tc.seed {
				require.NoError(t, db.DB(ctx).Create(&first).Error)
			}
			duplicate, winner, excess := first, first, first
			duplicate.Baseline = "replay"
			winner.Point, excess.Point = "winner", "excess"
			batch := []Row{duplicate, winner}
			var dropped float64
			if !tc.seed {
				batch = []Row{first, duplicate, winner, excess}
				dropped = 1
			}
			require.NoError(t, j.append(ctx, first.TenantId, batch))

			var rows []Row
			require.NoError(t, db.DB(ctx).Order("point").Find(&rows).Error)
			require.Len(t, rows, 2)
			require.Equal(t, first.Point, rows[0].Point)
			require.Equal(t, first.Baseline, rows[0].Baseline)
			require.Equal(t, winner.Point, rows[1].Point)
			require.Equal(t, dropped, testutil.ToFloat64(j.metrics.dropped.WithLabelValues(string(first.Stage), "retention_limit")))
		})
	}
}

func TestRetentionCapacityKeepsDistinctAttemptsAtTheSamePoint(t *testing.T) {
	db := journalDB(t)
	require.NoError(t, rdb.RegisterTenantScoping(db.Database))
	j := &Journal{db: db, maxRows: 2}
	ctx := core.WithTenant(t.Context(), "a")
	first := Row{TenantId: "a", Stage: StageCommandEnqueue, EffectID: "command", Point: "handoff", Baseline: "original"}
	require.NoError(t, db.DB(ctx).Create(&first).Error)
	replay, second := first, first
	replay.Baseline = "replay"
	second.Attempt = 1
	require.NoError(t, j.append(ctx, first.TenantId, []Row{replay, second}))

	var rows []Row
	require.NoError(t, db.DB(ctx).Order("attempt").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.Equal(t, int64(0), rows[0].Attempt)
	require.Equal(t, first.Baseline, rows[0].Baseline)
	require.Equal(t, int64(1), rows[1].Attempt)
}

func TestRetentionCapacityAndAppendPruneAreTenantLocal(t *testing.T) {
	for _, test := range []string{"capacity", "prune"} {
		t.Run(test, func(t *testing.T) {
			db := journalDB(t)
			require.NoError(t, rdb.RegisterTenantScoping(db.Database))
			j := &Journal{db: db, maxRows: 2, metrics: &metrics{
				dropped: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_dropped"}, []string{"stage", "reason"}),
			}}
			a := core.WithTenant(context.Background(), "A")
			b := core.WithTenant(context.Background(), "B")
			appendRows := func(ctx context.Context, tenant string, stage Stage, ids ...string) {
				t.Helper()
				var rows []Row
				for _, id := range ids {
					rows = append(rows, Row{TenantId: tenant, Stage: stage, EffectID: id})
				}
				require.NoError(t, j.append(ctx, tenant, rows))
			}
			effects := func(ctx context.Context) []string {
				t.Helper()
				var ids []string
				require.NoError(t, db.DB(ctx).Model(&Row{}).Order("effect_id").Pluck("effect_id", &ids).Error)
				return ids
			}
			if test == "prune" {
				old := time.Now().Add(-8 * 24 * time.Hour)
				for _, tenant := range []string{"A", "B"} {
					require.NoError(t, db.DB(core.WithTenant(context.Background(), tenant)).
						Create(&Row{TenantId: tenant, Stage: StageCommandEnqueue, EffectID: "old", InsertedAt: &old}).Error)
				}
			}
			appendRows(a, "A", StageCommandEnqueue, "a1", "a2", "a3")
			require.Equal(t, []string{"a1", "a2"}, effects(a))
			require.Equal(t, float64(1), testutil.ToFloat64(j.metrics.dropped.WithLabelValues(string(StageCommandEnqueue), "retention_limit")))
			if test == "prune" {
				require.Equal(t, []string{"old"}, effects(b), "A's append prunes only A")
				return
			}
			appendRows(b, "B", StageCommandDispatch, "b1")
			require.Equal(t, []string{"b1"}, effects(b), "B retains capacity even after A fills its own")
			require.Zero(t, testutil.ToFloat64(j.metrics.dropped.WithLabelValues(string(StageCommandDispatch), "retention_limit")))
		})
	}
}

func TestJournalUsesSeparateBoundedPostgresPool(t *testing.T) {
	db, err := gorm.Open(postgres.Open("host=localhost user=postgres dbname=shadow_fixture"), &gorm.Config{DisableAutomaticPing: true})
	require.NoError(t, err)
	live, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = live.Close() })
	live.SetMaxOpenConns(1)
	j := New(nil, &rdb.RdbManager{Database: db}, StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = j.Close(context.Background()) })
	db = j.EvidenceDB(core.WithTenant(context.Background(), "tenant"))
	require.NotNil(t, db)
	audit, err := db.DB()
	require.NoError(t, err)
	require.NotSame(t, live, audit)
	require.Equal(t, 1, audit.Stats().MaxOpenConnections)
}

func TestCaptureChecksIncarnationAndExpiryIndependently(t *testing.T) {
	db := journalDB(t)
	require.NoError(t, db.Database.AutoMigrate(&rdb.PurgedTenant{}))
	now := time.Now().UTC()
	cut := now.Add(-time.Minute).Truncate(time.Microsecond)
	require.NoError(t, db.Database.Create(&rdb.PurgedTenant{Token: "a", Epoch: cut, PlantedAt: cut, CompletedAt: &cut}).Error)
	j := &Journal{db: db, queue: make(chan Row, 3)}
	base := Row{TenantId: "a", Stage: StageCommandEnqueue, CapturedAt: now}
	row := base
	row.EffectID, row.Incarnation = "old-incarnation", rdb.TenantIncarnation{Known: true}
	require.True(t, j.Try(row), "the timestamp deliberately looks newer than the purge")
	row.EffectID, row.Incarnation.Epoch = "new-incarnation", cut
	require.True(t, j.Try(row))
	row.EffectID, row.CapturedAt = "expired", now.Add(-2*receiptLifetime)
	require.True(t, j.Try(row))
	j.persist(context.Background(), "a", []Row{<-j.queue, <-j.queue, <-j.queue})
	var rows []Row
	require.NoError(t, db.Database.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "new-incarnation", rows[0].EffectID)
}

func TestPolicyLookupIsIndependentAndBacksOff(t *testing.T) {
	db := journalDB(t)
	started := make(chan string, 4)
	block := make(chan struct{})
	j := New(nil, db, StageCommandEnqueue, func(ctx context.Context, tenant string) (Policy, error) {
		started <- tenant
		if tenant == "slow" {
			select {
			case <-block:
			case <-ctx.Done():
			}
			return Policy{}, errors.New("unavailable")
		}
		return Policy{TenantId: tenant, Requested: control.ModeShadow, Effective: control.ModeShadow, Revision: 1}, nil
	})
	t.Cleanup(func() { _ = j.Close(context.Background()) })
	defer close(block)
	require.True(t, j.Try(Row{TenantId: "slow", EffectID: "one"}))
	select {
	case tenant := <-started:
		require.Equal(t, "slow", tenant)
	case <-time.After(3 * time.Second):
		t.Fatal("slow lookup did not start")
	}
	require.True(t, j.Try(Row{TenantId: "slow", EffectID: "two"}))
	require.True(t, j.Try(Row{TenantId: "fast", EffectID: "three"}))
	select {
	case tenant := <-started:
		require.Equal(t, "fast", tenant)
	case <-time.After(700 * time.Millisecond):
		t.Fatal("another tenant's policy lookup waited behind the slow tenant")
	}
}

func TestBoundaryCountsEnforcementWithNoAuditStore(t *testing.T) {
	vec := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "unexpected_fixture_total"}, []string{"stage"})
	j := &Journal{metrics: &metrics{unexpected: vec}}
	j.RecordBoundaryAction(StageCommandDispatch, control.Action("REFUSE"))
	j.RecordBoundaryAction(StageCommandDispatch, control.ActionContinue)
	require.Equal(t, float64(1), testutil.ToFloat64(vec.WithLabelValues(string(StageCommandDispatch))))
}

// Evidence is judged against the row it would decide. The activation passed beside it can be
// for another tenant and still be verified, so the gate must never see that tenant's stamp for
// this tenant's row: a gate that opened would let one tenant's enforcement decide another's.
func TestBoundaryDiscardsEvidenceFromAnotherTenant(t *testing.T) {
	var seen []control.PolicyStamp
	resolveActionAt = func(active control.Activation, evidence control.PolicyStamp, raw control.Decision,
		at time.Time) control.Resolution {
		seen = append(seen, evidence)
		return control.ResolveActionAt(active, evidence, raw, at)
	}
	t.Cleanup(func() { resolveActionAt = control.ResolveActionAt })
	var j *Journal
	stamp := func(tenant string) control.PolicyStamp {
		return control.PolicyStamp{Tenant: tenant, Epoch: 2, Revision: 7}
	}
	activeFor := func(tenant string) control.Activation {
		return control.Activation{PolicyStamp: stamp(tenant), Mode: control.ModeEnforce, Verified: true}
	}
	row := Row{TenantId: "a", Stage: StageCommandEnqueue, Decision: control.UnknownDecision(control.ReasonTimeout)}

	j.BoundaryFor(&row, activeFor("b"), stamp("b"))
	require.Equal(t, []control.PolicyStamp{{}}, seen, "another tenant's evidence must reach the gate empty")
	require.Empty(t, row.PolicyRevisionSource, "and must not be attributed to this row")

	// Counterweight: the guard drops only a mismatch.
	j.BoundaryFor(&row, activeFor("a"), stamp("a"))
	require.Equal(t, stamp("a"), seen[1])
}

func TestWithCaptureRejectsTenantMismatch(t *testing.T) {
	db := journalDB(t)
	require.NoError(t, db.Database.AutoMigrate(&rdb.PurgedTenant{}))
	cut := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, db.Database.Create(&rdb.PurgedTenant{Token: "a", Epoch: cut, PlantedAt: cut, CompletedAt: &cut}).Error)
	require.NoError(t, rdb.RegisterTenantScoping(db.Database))
	j := &Journal{live: db, stores: make(map[int]*gorm.DB)}
	ctx := core.WithTenant(t.Context(), "a")
	placement := db.EvidencePlacementOf(ctx)
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		tenant string
		want   error
	}{
		{"mismatch", ctx, "b", rdb.ErrTenantMismatch},
		{"missing", t.Context(), "a", core.ErrNoTenant},
		{"system", core.WithSystemContext(ctx), "a", core.ErrNoTenant},
		{"matching", ctx, "a", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			err := j.WithCapture(tc.ctx, tc.tenant, placement, func(_ *gorm.DB, accepts func(time.Time, rdb.TenantIncarnation) bool) error {
				called = true
				if tc.want != nil {
					t.Errorf("unexpected callback, pre-purge capture accepted = %v", accepts(cut.Add(-time.Second), rdb.TenantIncarnation{}))
					return nil
				}
				require.False(t, accepts(cut.Add(-time.Second), rdb.TenantIncarnation{}))
				require.True(t, accepts(cut.Add(time.Second), rdb.TenantIncarnation{}))
				return nil
			})
			require.ErrorIs(t, err, tc.want)
			require.Equal(t, tc.want == nil, called)
		})
	}
}

func TestDispatchCommandLocatorsLegacyReceiptCorrelation(t *testing.T) {
	db := journalDB(t)
	require.NoError(t, db.Database.Exec(`CREATE TABLE commands (
		id INTEGER PRIMARY KEY, tenant_id VARCHAR(128), token TEXT, status TEXT, control_kind TEXT, deleted_at DATETIME
	)`).Error)
	require.NoError(t, db.Database.Exec(`INSERT INTO commands (id, tenant_id, token, status) VALUES
		(1, 'a', 'tenant', 'SUCCESSFUL'), (2, 'a', 'effect', 'SUCCESSFUL'),
		(3, 'a', 'attempt', 'SUCCESSFUL'), (4, 'a', 'stage', 'SUCCESSFUL'),
		(5, 'a', 'exact', 'SUCCESSFUL'), (6, 'a', 'active', 'QUEUED')`).Error)
	require.NoError(t, rdb.RegisterTenantScoping(db.Database))
	// Each of the first four receipts differs from its command on just one key.
	for _, row := range []Row{
		{TenantId: "b", EffectID: "tenant", Attempt: 1, Stage: StageCommandEnqueue},
		{TenantId: "a", EffectID: "other", Attempt: 2, Stage: StageCommandEnqueue},
		{TenantId: "a", EffectID: "attempt", Attempt: 30, Stage: StageCommandEnqueue},
		{TenantId: "a", EffectID: "stage", Attempt: 4, Stage: StageCommandDispatch},
		{TenantId: "a", EffectID: "exact", Attempt: 5, Stage: StageCommandEnqueue},
		{TenantId: "a", EffectID: "active", Attempt: 6, Stage: StageCommandEnqueue},
	} {
		require.NoError(t, db.DB(core.WithTenant(t.Context(), row.TenantId)).Create(&row).Error)
	}
	j := &Journal{live: db, stores: make(map[int]*gorm.DB)}
	upper, err := j.DispatchCommandUpperID(t.Context(), 0)
	require.NoError(t, err)
	require.Equal(t, uint(6), upper)
	require.NoError(t, db.Database.Exec("INSERT INTO commands (id, tenant_id, status) VALUES (7, 'b', 'QUEUED')").Error)
	got, err := j.DispatchCommandLocators(t.Context(), 0, 0, upper, 10, []string{"QUEUED"})
	require.NoError(t, err)
	require.Equal(t, []DispatchCommandLocator{
		{TenantId: "a", ID: 1}, {TenantId: "a", ID: 2}, {TenantId: "a", ID: 3},
		{TenantId: "a", ID: 4}, {TenantId: "a", ID: 6},
	}, got)
}
