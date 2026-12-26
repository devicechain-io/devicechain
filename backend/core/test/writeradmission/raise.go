// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration || claimsfixture

package writeradmission

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const raiseWait = 30 * time.Second

// Raise runs a change that lifts a writer floor, for a test that expects it to be admitted. The
// first raise locks every guarded table without waiting, so any session on one of them for an
// instant, autovacuum included, refuses it with lock_not_available. As WriterFloor.Raise does, it
// is retried, and only for that error. db may be a transaction: each attempt is then a savepoint.
func Raise(t testing.TB, db *gorm.DB, change func(*gorm.DB) error) {
	t.Helper()
	deadline := time.Now().Add(raiseWait)
	for {
		err := db.Transaction(change)
		if !rdb.IsLockNotAvailable(err) {
			require.NoError(t, err)
			return
		}
		if time.Now().After(deadline) {
			var holders string
			require.NoError(t, db.Raw(`SELECT coalesce(string_agg(format('%s on %s by pid %s (%s)',
  l.mode, l.relation::regclass, l.pid, a.backend_type), '; '), 'nobody now')
 FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
 WHERE l.granted AND l.pid <> pg_backend_pid() AND a.datname = current_database()
  AND l.relation IN (SELECT tgrelid FROM pg_trigger WHERE tgname = 'dc_admit_control_writer')
  AND l.mode NOT IN ('AccessShareLock', 'RowShareLock', 'ShareLock')`).Row().Scan(&holders))
			require.NoError(t, err, "the writer floor raise was still refused after %s; guarded tables held: %s", raiseWait, holders)
		}
		time.Sleep(200 * time.Millisecond)
	}
}
