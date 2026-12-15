// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package actiongate

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestExecutionErrors(t *testing.T) {
	for _, err := range []error{context.Canceled, context.DeadlineExceeded, &pgconn.PgError{Code: "08006"},
		&pgconn.PgError{Code: "57014"}, &pgconn.PgError{Code: "40P01"}} {
		require.False(t, ConnectionLost(err))
		require.Equal(t, err, ExecutionLockError(err))
	}
	require.True(t, ConnectionLost(fmt.Errorf("commit: %w", pgconn.ErrConnClosed)))
	locked := fmt.Errorf("lock: %w", &pgconn.PgError{Code: "55P03"})
	require.ErrorIs(t, ExecutionLockError(locked), ErrConcurrentApproval)
	require.True(t, IsCode(ErrConcurrentApproval, CodeConcurrentApproval))
}

type executionPostgres struct{ gorm.Dialector }

func (executionPostgres) Name() string { return "postgres" }

func TestSetExecutionTimeouts(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{DryRun: true})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { pool.Close() })
	var statements []string
	var values []any
	var failAt int
	failure := errors.New("SET failed")
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("capture", func(tx *gorm.DB) {
		statements = append(statements, tx.Statement.SQL.String())
		values = append(values, tx.Statement.Vars...)
		if len(statements) == failAt {
			tx.AddError(failure)
		}
	}))
	require.NoError(t, SetExecutionTimeouts(db, time.Second, time.Second))
	require.Empty(t, statements)

	db.Dialector = executionPostgres{db.Dialector}
	require.Error(t, SetExecutionTimeouts(db, time.Microsecond, time.Second))
	require.Error(t, SetExecutionTimeouts(db, time.Second, 0))
	require.Empty(t, statements)
	for failAt = 0; failAt <= 2; failAt++ {
		statements = nil
		values = nil
		err := SetExecutionTimeouts(db, 75*time.Millisecond, 2*time.Second)
		if failAt == 0 {
			require.NoError(t, err)
			require.Equal(t, []string{"SELECT set_config('lock_timeout', ?, true)", "SELECT set_config('statement_timeout', ?, true)"}, statements)
			require.Equal(t, []any{"75ms", "2000ms"}, values)
		} else {
			require.ErrorIs(t, err, failure)
			require.Len(t, statements, failAt)
		}
	}
}
