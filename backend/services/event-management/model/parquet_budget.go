// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// Serialize grants across jobs until commit. Under READ COMMITTED the
// separate discovery statement sees the previous grant. Reject a frozen
// snapshot even if the lock was free by the time this transaction got here.
// SQLite fixtures serialize writes themselves.
func parquetSlot(tx *gorm.DB) (time.Time, bool, error) {
	if tx.Dialector.Name() == "postgres" {
		var acquired bool
		key := rdb.AdvisoryLockKey("event-management/parquet/slots")
		err := tx.Raw(`SELECT current_setting('transaction_isolation') = 'read committed'
			AND pg_try_advisory_xact_lock(?)`, key).Row().Scan(&acquired)
		if err != nil || !acquired {
			return time.Time{}, false, err
		}
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return time.Time{}, false, err
	}
	// Only Claim grants time. Transition and publication can only free
	// capacity. Discover at most two tenant IDs on this same connection.
	db := rdb.RdbManager{Database: tx}
	live, err := db.TenantsWithMatching(tx.Statement.Context, &ParquetRun{}, func(q *gorm.DB) *gorm.DB {
		return q.Where("state = ? AND lease_until > ?", ParquetRunActive, now.UTC()).Limit(2)
	})
	return now.UTC(), len(live) < 2, err
}
