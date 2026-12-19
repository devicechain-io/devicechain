// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package schema

import (
	"fmt"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/devicechain-io/dc-microservice/rdb"
)

func promotionPG(t *testing.T) (*gorm.DB, *gorm.DB) {
	t.Helper()
	host, port := "127.0.0.1", 5432
	if h := os.Getenv("DC_IT_PGHOST"); h != "" {
		host = h
	}
	if p := os.Getenv("DC_IT_PGPORT"); p != "" {
		n, err := strconv.Atoi(p)
		require.NoError(t, err)
		port = n
	}
	open := func(database string) *gorm.DB {
		dsn := fmt.Sprintf("host=%s port=%d user=postgres password=postgres dbname=%s sslmode=disable connect_timeout=10", host, port, database)
		db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
		require.NoError(t, err)
		sqldb, err := db.DB()
		require.NoError(t, err)
		sqldb.SetMaxOpenConns(4)
		t.Cleanup(func() { _ = sqldb.Close() })
		return db
	}
	name := fmt.Sprintf("it_promo_%d", time.Now().UnixNano())
	admin := open("postgres")
	require.NoError(t, admin.Exec(`CREATE DATABASE `+name).Error)
	t.Cleanup(func() { _ = admin.Exec(`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`).Error })
	return open(name), open(name)
}

func promotionDDLPresent(t *testing.T, db *gorm.DB) (columns, triggers int64) {
	t.Helper()
	require.NoError(t, db.Raw(`SELECT count(*) FROM information_schema.columns WHERE
		(table_name = 'intents' AND column_name = 'draft_authors') OR (table_name = 'intent_versions' AND column_name = 'authors')`).Scan(&columns).Error)
	require.NoError(t, db.Raw(`SELECT count(*) FROM pg_trigger WHERE tgname = 'intent_draft_authors' AND NOT tgisinternal`).Scan(&triggers).Error)
	return columns, triggers
}

// A table lock held by live traffic must end this migration's DDL in a bounded lock timeout
// and a retry, never a queue behind which every reader and writer of the table waits. After
// the lock is released a replay finishes, and a second replay changes nothing.
func TestPromotionMigrationBoundsItsLockWaitsAndReplaysOnPostgres(t *testing.T) {
	db, holder := promotionPG(t)
	last := Migrations[len(Migrations)-1]
	require.Equal(t, NewIntentPromotionSchema().ID, last.ID)
	require.NoError(t, gormigrate.New(db, &gormigrate.Options{UseTransaction: false}, Migrations[:len(Migrations)-1]).Migrate())

	oldLock, oldAttempts := promotionLockTimeout, promotionDDLAttempts
	t.Cleanup(func() { promotionLockTimeout, promotionDDLAttempts = oldLock, oldAttempts })
	promotionLockTimeout, promotionDDLAttempts = "100ms", 2

	// Hold a lock that conflicts with ALTER TABLE (a long reader's) in an open transaction.
	tx := holder.Begin()
	require.NoError(t, tx.Error)
	require.NoError(t, tx.Exec(`LOCK TABLE intents IN ACCESS SHARE MODE`).Error)
	released := false
	var once sync.Once
	release := func() { once.Do(func() { released = true; _ = tx.Rollback().Error }) }
	t.Cleanup(release)

	started := time.Now()
	done := make(chan error, 1)
	go func() { done <- NewIntentPromotionSchema().Migrate(db) }()
	var err error
	select {
	case err = <-done:
	case <-time.After(8 * time.Second):
		release()
		<-done
		t.Fatal("the DDL waited on the held lock instead of timing out")
	}
	require.Error(t, err)
	require.True(t, rdb.IsLockNotAvailable(err), "want a lock timeout, got %v", err)
	require.Less(t, time.Since(started), 5*time.Second, "the DDL waited instead of timing out")
	// While the DDL waited, a reader of the table was never queued behind it.
	var n int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM intents`).Scan(&n).Error)
	columns, triggers := promotionDDLPresent(t, db)
	require.EqualValues(t, 0, columns)
	require.EqualValues(t, 0, triggers)

	// The lock is released while a retry is pending: the migration completes by itself.
	promotionDDLAttempts = 20
	go func() { time.Sleep(600 * time.Millisecond); release() }()
	require.NoError(t, NewIntentPromotionSchema().Migrate(db))
	require.True(t, released)
	columns, triggers = promotionDDLPresent(t, db)
	require.EqualValues(t, 2, columns)
	require.EqualValues(t, 1, triggers)

	// Replay after an interruption at any step is a no-op.
	require.NoError(t, NewIntentPromotionSchema().Migrate(db))
	columns, triggers = promotionDDLPresent(t, db)
	require.EqualValues(t, 2, columns)
	require.EqualValues(t, 1, triggers)
}
