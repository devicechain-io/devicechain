// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-ai-inference/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func allowanceDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := sqlitetest.OpenMemory(t, &gorm.Config{})
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	return db
}

// replica is one process over the shared database. A new one is a restart.
func replica(db *gorm.DB) *Api { return NewApi(&rdb.RdbManager{Database: db}, nil) }

func at(when string) func(*gorm.DB) (time.Time, error) {
	return func(*gorm.DB) (time.Time, error) { return time.Parse(time.RFC3339, when) }
}

func turnsOn(t *testing.T, db *gorm.DB, tenant, day string) int {
	t.Helper()
	var row AssistantDailyTurns
	err := db.WithContext(core.WithTenant(context.Background(), tenant)).Where("day = ?", day).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0
	}
	require.NoError(t, err)
	return row.Turns
}

// checkAllowance is run on SQLite here and on PostgreSQL by the integration test.
func checkAllowance(t *testing.T, db *gorm.DB) {
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, schema.NewAssistantDailyTurnsMigration().Migrate(db.WithContext(core.WithSystemContext(context.Background()))))
	acme := core.WithTenant(context.Background(), "acme")
	const lateEvening, midnight, today, tomorrow = "2026-11-01T23:59:59.999Z", "2026-11-02T00:00:00Z", "2026-11-01", "2026-11-02"

	// race lets two replicas ask n times together, half of them just after midnight when both
	// is set, and returns how many were let through.
	race := func(n int, both bool) int {
		replicas := []*Api{replica(db), replica(db)}
		var admitted atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				when := lateEvening
				if both && i%4 < 2 {
					when = midnight
				}
				<-start
				ok, err := replicas[i%2].reserveAssistantTurn(acme, at(when))
				if err != nil {
					t.Errorf("reserve: %v", err)
				} else if ok {
					admitted.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()
		return int(admitted.Load())
	}

	require.Equal(t, 40, race(40, false))
	require.Equal(t, 60, race(90, false), "two replicas share one allowance")
	require.Equal(t, AssistantTurnsPerDay, turnsOn(t, db, "acme", today))

	// A restart, and the migration replayed by it, give nothing back.
	require.NoError(t, schema.NewAssistantDailyTurnsMigration().Migrate(db.WithContext(core.WithSystemContext(context.Background()))))
	ok, err := replica(db).reserveAssistantTurn(acme, at(lateEvening))
	require.NoError(t, err)
	require.False(t, ok, "a restarted replica gave out a new allowance")

	// Another tenant has its own.
	ok, err = replica(db).reserveAssistantTurn(core.WithTenant(context.Background(), "other"), at(lateEvening))
	require.NoError(t, err)
	require.True(t, ok)

	// At midnight UTC only the new day has turns. Late requests of the old day still have none.
	require.Equal(t, 40, race(80, true))
	require.Equal(t, AssistantTurnsPerDay, turnsOn(t, db, "acme", today))
	require.Equal(t, 40, turnsOn(t, db, "acme", tomorrow))
	// The day is UTC's, whatever zone the database answers in.
	ok, err = replica(db).reserveAssistantTurn(acme, at("2026-11-01T20:00:00-05:00"))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 41, turnsOn(t, db, "acme", tomorrow))

	// The hourly sweep deletes a count once it is 35 days old. Nobody asks again: "other" has been
	// idle since its one question.
	require.NoError(t, schema.NewAssistantTurnRecordsMigration().Migrate(db.WithContext(core.WithSystemContext(context.Background()))))
	require.NoError(t, replica(db).pruneAssistantTurns(context.Background(), at("2026-12-05T23:59:59Z")))
	require.Equal(t, AssistantTurnsPerDay, turnsOn(t, db, "acme", today), "34 days old is kept")
	require.Equal(t, 1, turnsOn(t, db, "other", today), "34 days old is kept")
	require.NoError(t, replica(db).pruneAssistantTurns(context.Background(), at("2026-12-06T00:00:00Z")))
	require.Zero(t, turnsOn(t, db, "acme", today), "35 days old is deleted")
	require.Zero(t, turnsOn(t, db, "other", today), "an idle tenant's count is deleted")
	require.Equal(t, 41, turnsOn(t, db, "acme", tomorrow))
}

func TestAssistantAllowanceIsHardAcrossReplicasRestartAndMidnight(t *testing.T) {
	checkAllowance(t, allowanceDB(t))
}

// Two replicas that reach the last turn at the same instant share it. If either decided on a
// count it had read, both would read 99 here before either wrote.
func TestTheLastAssistantTurnIsSpentOnce(t *testing.T) {
	db := allowanceDB(t)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, schema.NewAssistantDailyTurnsMigration().Migrate(db.WithContext(core.WithSystemContext(context.Background()))))
	acme := core.WithTenant(context.Background(), "acme")
	require.NoError(t, db.WithContext(acme).Create(&AssistantDailyTurns{TenantId: "acme", Day: "2026-11-01", Turns: AssistantTurnsPerDay - 1}).Error)
	var reads atomic.Int32
	bothRead := make(chan struct{})
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("hold_first_two_reads", func(*gorm.DB) {
		n := reads.Add(1)
		if n == 2 {
			close(bothRead)
		}
		if n <= 2 {
			<-bothRead
		}
	}))
	results := make(chan bool, 2)
	for range 2 {
		go func() {
			ok, _ := replica(db).reserveAssistantTurn(acme, at("2026-11-01T12:00:00Z"))
			results <- ok
		}()
	}
	require.NotEqual(t, <-results, <-results, "exactly one replica gets the last turn")
}

// No count, no question: every way the store can fail refuses.
func TestAssistantAllowanceRefusesWhenItCannotCount(t *testing.T) {
	open := func(t *testing.T) (*gorm.DB, context.Context) {
		db := allowanceDB(t)
		require.NoError(t, rdb.RegisterTenantScoping(db))
		require.NoError(t, schema.NewAssistantDailyTurnsMigration().Migrate(db.WithContext(core.WithSystemContext(context.Background()))))
		return db, core.WithTenant(context.Background(), "acme")
	}
	refused := func(t *testing.T, ok bool, err error) {
		t.Helper()
		require.Error(t, err)
		require.False(t, ok)
	}
	t.Run("clock", func(t *testing.T) {
		db, ctx := open(t)
		ok, err := replica(db).reserveAssistantTurn(ctx, func(*gorm.DB) (time.Time, error) { return time.Now(), errors.New("no clock") })
		refused(t, ok, err)
	})
	t.Run("write", func(t *testing.T) {
		db, ctx := open(t)
		require.NoError(t, db.Callback().Create().Before("gorm:create").Register("fail", func(tx *gorm.DB) { _ = tx.AddError(errors.New("no store")) }))
		ok, err := replica(db).ReserveAssistantTurn(ctx)
		refused(t, ok, err)
	})
	t.Run("no table", func(t *testing.T) {
		db, ctx := open(t)
		require.NoError(t, db.Migrator().DropTable(&AssistantDailyTurns{}))
		ok, err := replica(db).ReserveAssistantTurn(ctx)
		refused(t, ok, err)
	})
	t.Run("no tenant", func(t *testing.T) {
		db, _ := open(t)
		ok, err := replica(db).ReserveAssistantTurn(context.Background())
		refused(t, ok, err)
	})
	t.Run("only the deletion of old days fails", func(t *testing.T) {
		db, ctx := open(t)
		require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register("fail", func(tx *gorm.DB) { _ = tx.AddError(errors.New("no delete")) }))
		ok, err := replica(db).ReserveAssistantTurn(ctx)
		require.NoError(t, err)
		require.True(t, ok)
	})
}
