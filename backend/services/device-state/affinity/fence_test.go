// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type postgresFenceTestDialect struct{ gorm.Dialector }

func (postgresFenceTestDialect) Name() string { return "postgres" }

func TestCheckStopsWhenPostgresRefusesTopLevelTransactionProbe(t *testing.T) {
	db := sqlitetest.OpenMemory(t, &gorm.Config{})
	db.Dialector = postgresFenceTestDialect{db.Dialector}
	rejection := &pgconn.PgError{Code: "25001"}
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:reject_subtransaction", func(tx *gorm.DB) {
		if tx.Statement.SQL.String() == "SET TRANSACTION NOT DEFERRABLE" {
			tx.AddError(rejection)
		}
	}))
	f, err := NewFence("inst")
	require.NoError(t, err)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	err = f.Check(tx, Lease{RoutingVersion: RoutingVersion, Bucket: 3})
	require.ErrorIs(t, err, ErrFenceHandle)
	require.ErrorIs(t, err, rejection)
}

func TestCheckLocksTheTransactionBeforeReadingTheLease(t *testing.T) {
	db := sqlitetest.OpenMemory(t, &gorm.Config{})
	db.Dialector = postgresFenceTestDialect{db.Dialector}
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:transaction_probe", func(tx *gorm.DB) {
		require.Equal(t, "SET TRANSACTION NOT DEFERRABLE", tx.Statement.SQL.String())
		tx.Statement.SQL.Reset()
		tx.Statement.SQL.WriteString("SELECT 1")
	}))
	// Stub PostgreSQL's responses. The successor commits just before the lock
	// statement, so reading before that statement would authorize the old writer.
	var tookLock bool
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:lock_then_lease", func(tx *gorm.DB) {
		var response string
		switch query := tx.Statement.SQL.String(); {
		case strings.HasPrefix(query, "SELECT pg_try_advisory_"):
			require.Equal(t, "SELECT pg_try_advisory_xact_lock(?)", query, "rollback must release the lock")
			require.True(t, inTransaction(tx))
			tookLock = true
			response = "SELECT TRUE"
		case query == "SELECT current_setting('transaction_isolation')":
			response = "SELECT 'read committed'"
		case strings.HasPrefix(query, "SELECT owner_id AS owner, generation,"):
			response = "SELECT 'pod-a' AS owner, 1 AS generation, TRUE AS live"
			if tookLock {
				response = "SELECT 'pod-b' AS owner, 2 AS generation, TRUE AS live"
			}
		default:
			t.Fatalf("unexpected fence query %q", query)
		}
		tx.Statement.SQL.Reset()
		tx.Statement.SQL.WriteString(response)
		tx.Statement.Vars = nil
	}))
	f, err := NewFence("inst")
	require.NoError(t, err)
	err = f.Mutate(t.Context(), db, Lease{RoutingVersion: RoutingVersion, Bucket: 1, Owner: "pod-a", Generation: 1},
		func(*gorm.DB) error { t.Error("the superseded writer was authorized"); return nil })
	require.ErrorIs(t, err, ErrStaleLease)
	require.True(t, tookLock)
}

// The fence has no answer without PostgreSQL's advisory locks and clock. On any other dialect
// every operation refuses rather than returning a lease or a pass that nothing enforces.
func TestFenceRefusesADatabaseItCannotFence(t *testing.T) {
	db := sqlitetest.OpenMemory(t, &gorm.Config{})
	f, err := NewFence("inst")
	require.NoError(t, err)
	ctx := context.Background()
	l := Lease{RoutingVersion: RoutingVersion, Bucket: 3, Owner: "a", Generation: 1}

	_, err = f.Claim(ctx, db, "a", RoutingVersion, 3, time.Second)
	require.ErrorContains(t, err, "needs PostgreSQL")
	_, err = f.Renew(ctx, db, l, time.Second)
	require.ErrorContains(t, err, "needs PostgreSQL")
	require.ErrorContains(t, f.Release(ctx, db, l), "needs PostgreSQL")
	called := false
	err = f.Mutate(ctx, db, l, func(*gorm.DB) error { called = true; return nil })
	require.ErrorContains(t, err, "needs PostgreSQL")
	require.False(t, called, "a refused fence must not run the mutation")
}

func TestFenceRefusesBadArguments(t *testing.T) {
	_, err := NewFence("")
	require.Error(t, err)
	require.Error(t, validBucket(RoutingVersion, -1))
	require.Error(t, validBucket(RoutingVersion, BucketCount))
	require.Error(t, validBucket(RoutingVersion+1, 0))
	require.NoError(t, validBucket(RoutingVersion, BucketCount-1))
	_, err = ttlMicros(time.Microsecond)
	require.Error(t, err)
}
