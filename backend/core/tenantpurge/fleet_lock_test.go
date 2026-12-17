// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package tenantpurge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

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
	// SQLite has no row locks, so nothing here runs: the callback records each statement
	// and stops at the first DELETE. The PostgreSQL races exercise the actual locks.
	stop := errors.New("first delete")
	var got []string
	require.NoError(t, db.Callback().Raw().Replace("gorm:raw", func(tx *gorm.DB) {
		got = append(got, tx.Statement.SQL.String())
		require.Equal(t, []any{"acme"}, tx.Statement.Vars)
		if strings.HasPrefix(tx.Statement.SQL.String(), "DELETE") {
			tx.AddError(stop)
		}
	}))
	_, err := Sweep(context.Background(), db, plan, "acme", testEpoch, nil)
	require.ErrorIs(t, err, stop)
	require.Equal(t, []string{
		`SELECT id FROM "device-management"."fleet_operations" WHERE tenant_id = ? ORDER BY id FOR UPDATE`,
		`SELECT count(*) FROM (SELECT id FROM "device-management"."fleet_operation_lines" WHERE tenant_id = ? ORDER BY id FOR UPDATE) AS locked`,
		`DELETE FROM "device-management"."fleet_operation_lines" WHERE "tenant_id" = ?`,
	}, got)
}

func TestSweepRetriesOnlyAPlannerInTheWay(t *testing.T) {
	was, wait := fleetFenceAttempts, fleetFenceRetry
	fleetFenceAttempts, fleetFenceRetry = 3, time.Millisecond
	defer func() { fleetFenceAttempts, fleetFenceRetry = was, wait }()
	other := errors.New("other")
	for _, tc := range []struct {
		results []error
		want    error
	}{
		{[]error{nil}, nil},
		{[]error{errFleetPlannerBusy, nil}, nil},
		{[]error{errFleetPlannerBusy, other}, other},
		{[]error{errFleetPlannerBusy, errFleetPlannerBusy, errFleetPlannerBusy}, errFleetPlannerBusy},
	} {
		n := 0
		err := sweepRetrying(context.Background(), func() error { n++; return tc.results[n-1] })
		require.ErrorIs(t, err, tc.want)
		require.Equal(t, len(tc.results), n)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fleetFenceRetry = time.Hour
	require.ErrorIs(t, sweepRetrying(ctx, func() error { return errFleetPlannerBusy }), context.Canceled)
}
