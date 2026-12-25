// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql/driver"
	"errors"
	"hash/fnv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	gosqlite "github.com/glebarez/go-sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Only the dialect name is changed: SQLite still executes the batch. The raw
// callback records the Postgres admission protocol, not actual lock contention.
type admissionDialect struct{ gorm.Dialector }

func (admissionDialect) Name() string { return "postgres" }

// A claim under this dialect reads PostgreSQL's clock, so SQLite needs one too, in the text
// form the driver stores times in.
func init() {
	// An enforcing build also bounds its wait for the route fence with these.
	gosqlite.MustRegisterScalarFunction("current_setting", 1,
		func(*gosqlite.FunctionContext, []driver.Value) (driver.Value, error) { return "0", nil })
	gosqlite.MustRegisterScalarFunction("clock_timestamp", 0,
		func(*gosqlite.FunctionContext, []driver.Value) (driver.Value, error) {
			return time.Now().Format("2006-01-02 15:04:05.999999999-07:00"), nil
		})
}

func TestBatchAdmissionLocksBeforeCountingAndFailsClosed(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "acquired", true: "lock-error"}[fail], func(t *testing.T) {
			api := newBatchTestApi(t)
			db := api.RDB.Database
			db.Dialector = admissionDialect{db.Dialector}
			// SQLite has no row locks or isolation levels, and an enforcing admission reads its
			// activation asking for both.
			require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:no-row-locks", func(tx *gorm.DB) {
				if sql := tx.Statement.SQL.String(); strings.HasPrefix(sql, "WITH policy AS MATERIALIZED") {
					tx.Statement.SQL.Reset()
					_, _ = strings.NewReplacer(" FOR SHARE", "", "current_setting('transaction_isolation')", "'read committed'").
						WriteString(&tx.Statement.SQL, sql)
				}
			}))
			ctx := machineryCtx(core.WithTenant(context.Background(), "acme"))
			sentinel := errors.New("admission lock unavailable")
			locked, counted := false, false
			require.NoError(t, db.Callback().Raw().Replace("gorm:raw", func(tx *gorm.DB) {
				if control.Enforced && tx.Statement.SQL.String() != "SELECT pg_advisory_xact_lock(?)" {
					return // the route fence's own statements
				}
				require.Equal(t, "SELECT pg_advisory_xact_lock(?)", tx.Statement.SQL.String())
				hash := fnv.New64a()
				_, _ = hash.Write([]byte("command-batch:acme"))
				require.Equal(t, []any{int64(hash.Sum64())}, tx.Statement.Vars)
				locked = true
				if fail {
					tx.AddError(sentinel)
				}
			}))
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:admission-order", func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*int64); ok {
					require.True(t, locked, "headroom was counted without the tenant admission lock")
					counted = true
				}
			}))
			batch, err := api.CreateCommandBatch(ctx, batchRequest("locked-batch", deviceTokens(2)))
			require.True(t, locked, "batch bypassed admission locking")
			if fail {
				require.ErrorIs(t, err, sentinel)
				require.Nil(t, batch)
				require.False(t, counted, "a failed lock must stop admission before counting")
				require.Empty(t, commandsOf(t, api, ctx, "locked-batch"))
				var rows []CommandBatch
				require.NoError(t, api.RDB.DB(ctx).Find(&rows).Error)
				require.Empty(t, rows)
			} else {
				require.NoError(t, err)
				require.True(t, counted)
				require.Equal(t, 2, batch.Accepted)
			}
		})
	}
}
