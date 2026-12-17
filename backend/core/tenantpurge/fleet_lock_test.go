// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package tenantpurge

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSweepLocksFleetHeadersBeforeDeletes(t *testing.T) {
	db := sqliteDB(t)
	const schema = "device-management"
	plan := planOf(t, []column{
		col(schema, "fleet_operations", "tenant_id", "character varying"),
		col(schema, "fleet_operation_lines", "tenant_id", "character varying"),
		col(schema, "fleet_operation_stripes", "tenant_id", "character varying"),
	}, nil)
	// Stop at the first statement. The PostgreSQL race exercises the actual lock.
	stop := errors.New("lock unavailable")
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:first-lock", func(tx *gorm.DB) {
		require.Equal(t, `SELECT id FROM "device-management"."fleet_operations" WHERE tenant_id = ? ORDER BY id FOR UPDATE`, tx.Statement.SQL.String())
		require.Equal(t, []any{"acme"}, tx.Statement.Vars)
		tx.AddError(stop)
	}))
	_, err := Sweep(context.Background(), db, plan, "acme", testEpoch, nil)
	require.ErrorIs(t, err, stop)
}
