// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"context"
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
