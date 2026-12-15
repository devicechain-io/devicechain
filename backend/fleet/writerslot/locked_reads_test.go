// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package writerslot

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Script the rows seen by the manager without a server. The fleetpg tests exercise
// the actual lock wait, schema constraints and transaction effects.
type slotDB struct {
	driver.Connector
	driver.Conn
	query func(string) driver.Rows
}

func (d *slotDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *slotDB) Close() error                                 { return nil }
func (d *slotDB) Begin() (driver.Tx, error)                    { return d, nil }
func (d *slotDB) Commit() error                                { return nil }
func (d *slotDB) Rollback() error                              { return nil }
func (d *slotDB) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return driver.RowsAffected(1), nil
}
func (d *slotDB) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	if rows := d.query(q); rows != nil {
		return rows, nil
	}
	return nil, fmt.Errorf("unexpected query %s", q)
}

type slotResult struct {
	columns []string
	values  []driver.Value
}

func (r *slotResult) Columns() []string { return r.columns }
func (r *slotResult) Close() error      { return nil }
func (r *slotResult) Next(dest []driver.Value) error {
	if r.values == nil {
		return io.EOF
	}
	copy(dest, r.values)
	r.values = nil
	return nil
}

func slotTestDB(t *testing.T, query func(string) driver.Rows) *gorm.DB {
	t.Helper()
	conn := sql.OpenDB(&slotDB{query: query})
	t.Cleanup(func() { conn.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{})
	require.NoError(t, err)
	return db
}

// The fleetpg replay test exercises settlement. Also guard the conflict clause
// emitted for an observer listing without error details in the untagged suite.
func TestObserverReplayKeepsStoredErrorCode(t *testing.T) {
	db := slotTestDB(t, nil).Session(&gorm.Session{DryRun: true, Initialized: true})
	err := recordOperationTx(db, "cluster", CloudOperation{Name: "op", Status: OpDone, Source: SourceObserverList})
	require.NoError(t, err)
	require.Contains(t, db.Statement.SQL.String(), "error_code = COALESCE(EXCLUDED.error_code, cloud_operations.error_code)")
}

func TestAcquireFreshnessAtAdmission(t *testing.T) {
	listed := time.Unix(100, 0)
	for _, delay := range []time.Duration{0, time.Second, 2 * time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			now := listed
			db := slotTestDB(t, func(q string) driver.Rows {
				switch {
				case strings.Contains(q, "FROM manager_lease"):
					return &slotResult{[]string{"holder_id", "lease_epoch", "live"}, []driver.Value{"manager", int64(1), true}}
				case strings.Contains(q, "FROM writer_slots"):
					return &slotResult{[]string{"state"}, []driver.Value{StateFree}}
				case strings.Contains(q, "FROM cluster_observations"):
					if strings.Contains(q, "AS fresh") {
						return &slotResult{[]string{"present", "complete", "fresh"}, []driver.Value{true, true, now.Before(listed.Add(time.Second))}}
					}
					return &slotResult{[]string{"complete", "listed_at"}, []driver.Value{true, listed}}
				case strings.Contains(q, "FROM cloud_identities"):
					now = now.Add(delay) // time spent waiting for the identity row
					return &slotResult{[]string{"management_mode", "lifecycle"}, []driver.Value{Managed, LifecycleActive}}
				case strings.Contains(q, "FROM cloud_operations"):
					if !strings.Contains(q, "clock_timestamp()") {
						return &slotResult{[]string{"count"}, []driver.Value{int64(0)}}
					}
					return &slotResult{[]string{"unsettled", "checked_at"}, []driver.Value{int64(0), now}}
				}
				return nil
			})
			m := &Manager{db: db, holderID: "manager", cfg: Config{ObservationFreshness: time.Second}}
			m.epoch.Store(1)
			run, err := m.Acquire(t.Context(), RunSpec{ClusterUID: "cluster", RunUID: "run", RequestID: "request",
				Kind: KindChange, CredentialMode: ModeKindJWKS, CloudIdentityRole: "apply", CloudPrincipal: "apply@example",
				KsaTokenTTL: time.Hour, StsTokenTTL: time.Hour, AccessTokenTTL: time.Hour})
			if delay < time.Second {
				require.NoError(t, err)
				require.NotNil(t, run)
			} else {
				require.ErrorIs(t, err, ErrNotAdmitted)
				require.Nil(t, run)
			}
		})
	}
}

func TestLockSlotQuarantineMetadata(t *testing.T) {
	for _, tc := range []struct{ reason, containment, unknown string }{
		{QuarantineNoProof, "IDENTITY_DISABLED", ""},
		{"FUTURE", "IDENTITY_DISABLED", "quarantine_reason"},
		{QuarantineNoProof, "FUTURE", "containment"},
	} {
		t.Run(tc.reason+"/"+tc.containment, func(t *testing.T) {
			db := slotTestDB(t, func(string) driver.Rows {
				return &slotResult{[]string{"state", "quarantine_reason", "containment"}, []driver.Value{StateQuarantined, tc.reason, tc.containment}}
			})
			slot, err := lockSlot(db, "cluster")
			if tc.unknown == "" {
				require.NoError(t, err)
				require.NotNil(t, slot)
			} else {
				require.ErrorIs(t, err, ErrUnknownValue)
				require.ErrorContains(t, err, tc.unknown)
				require.Nil(t, slot)
			}
		})
	}
}
