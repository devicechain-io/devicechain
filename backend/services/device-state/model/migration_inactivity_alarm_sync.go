// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewInactivityAlarmTimeSyncSchema())

// inactivityAlarmSyncState freezes the columns this migration reconciles.
type inactivityAlarmSyncState struct {
	ID                    int64
	InactivityAlarmTime   sql.NullTime
	InactivityAlarmTimeV2 sql.NullTime
}

func (inactivityAlarmSyncState) TableName() string { return `"device-state".device_states` }

var inactivityAlarmSyncTable = (inactivityAlarmSyncState{}).TableName()

const inactivityAlarmSyncFunction = `CREATE OR REPLACE FUNCTION "device-state".sync_inactivity_alarm_time() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.inactivity_alarm_time IS NULL THEN
            NEW.inactivity_alarm_time := NEW.inactivity_alarm_time_v2;
        ELSIF NEW.inactivity_alarm_time_v2 IS NULL THEN
            NEW.inactivity_alarm_time_v2 := NEW.inactivity_alarm_time;
        ELSIF NEW.inactivity_alarm_time IS DISTINCT FROM NEW.inactivity_alarm_time_v2 THEN
            RAISE EXCEPTION 'conflicting inactivity_alarm_time columns';
        END IF;
    ELSIF NEW.inactivity_alarm_time IS DISTINCT FROM OLD.inactivity_alarm_time THEN
        IF NEW.inactivity_alarm_time_v2 IS DISTINCT FROM OLD.inactivity_alarm_time_v2
            AND NEW.inactivity_alarm_time_v2 IS DISTINCT FROM NEW.inactivity_alarm_time THEN
            RAISE EXCEPTION 'conflicting inactivity_alarm_time columns';
        END IF;
        NEW.inactivity_alarm_time_v2 := NEW.inactivity_alarm_time;
    ELSIF NEW.inactivity_alarm_time_v2 IS DISTINCT FROM OLD.inactivity_alarm_time_v2 THEN
        NEW.inactivity_alarm_time := NEW.inactivity_alarm_time_v2;
    END IF;
    RETURN NEW;
END;
$$;`

var inactivityAlarmSyncTrigger = `CREATE OR REPLACE TRIGGER sync_inactivity_alarm_time BEFORE INSERT OR UPDATE OF inactivity_alarm_time, inactivity_alarm_time_v2
ON ` + inactivityAlarmSyncTable + ` FOR EACH ROW EXECUTE FUNCTION "device-state".sync_inactivity_alarm_time();`

// Page by the primary key to bound the scan without sorting the entire table for
// each batch. These candidates are only read; the next CTE takes the row locks.
var inactivityAlarmSyncCandidates = `SELECT id FROM ` + inactivityAlarmSyncTable + `
    WHERE id > ? AND inactivity_alarm_time IS DISTINCT FROM inactivity_alarm_time_v2
    ORDER BY id LIMIT 1000`

var inactivityAlarmSyncLockRows = `SELECT id FROM ` + inactivityAlarmSyncTable + `
    WHERE id IN (SELECT id FROM candidates)
      AND inactivity_alarm_time IS DISTINCT FROM inactivity_alarm_time_v2
    ORDER BY tenant_id COLLATE "C", device_token COLLATE "C", id FOR UPDATE SKIP LOCKED`

var inactivityAlarmSyncBackfill = `WITH candidates AS MATERIALIZED (
    ` + inactivityAlarmSyncCandidates + `
), batch AS (
    ` + inactivityAlarmSyncLockRows + `
), repaired AS (
    UPDATE ` + inactivityAlarmSyncTable + ` SET inactivity_alarm_time_v2 = inactivity_alarm_time
    WHERE id IN (SELECT id FROM batch)
)
SELECT COALESCE(max(id), -1) FROM candidates`

var inactivityAlarmSyncPending = `SELECT EXISTS (
    SELECT 1 FROM ` + inactivityAlarmSyncTable + ` WHERE inactivity_alarm_time IS DISTINCT FROM inactivity_alarm_time_v2
)`

// NewInactivityAlarmTimeSyncSchema installs the mirror before reconciling existing rows.
// The trigger changes NEW in the writing transaction, so both releases see the
// same committed value. UPDATE detects changes on either side, including NULL clears.
// Replaying old-to-new reconciliation only touches rows that still differ.
//
// SKIP LOCKED can still wait when PostgreSQL follows an updated row version (see
// SweepInactive). Each batch locks in the v1.15 writers' bytewise order and sets a
// lock timeout. Skipped rows, lock timeouts and deadlocks are retried on later passes.
// If the passes run out, the migration fails and can be replayed from the top.
func NewInactivityAlarmTimeSyncSchema() *gormigrate.Migration {
	return newInactivityAlarmTimeSync(inactivityAlarmSyncPasses, inactivityAlarmSyncPause)
}

const (
	// Allow up to 12 passes, with at most 55 seconds of pauses within the Job deadline.
	inactivityAlarmSyncPasses      = 12
	inactivityAlarmSyncPause       = 5 * time.Second
	inactivityAlarmSyncLockTimeout = `SET LOCAL lock_timeout = '5s'`
)

func newInactivityAlarmTimeSync(passes int, pause time.Duration) *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261210120000",
		Migrate: func(db *gorm.DB) error {
			ctx := db.Statement.Context
			if ctx == nil {
				ctx = context.Background()
			}
			var last error
			installed := false
			for pass := 0; pass < passes; pass++ {
				if pass > 0 {
					timer := time.NewTimer(pause)
					select {
					case <-ctx.Done():
						timer.Stop()
						return errors.Join(ctx.Err(), last)
					case <-timer.C:
					}
				}
				done, err := inactivityAlarmSyncPass(db, &installed)
				if err != nil && !isInactivityAlarmSyncLockConflict(err) {
					return err
				}
				if done {
					return nil
				}
				last = err
			}
			if last != nil {
				return fmt.Errorf("inactivity alarm time reconciliation: lock contention after %d passes: %w", passes, last)
			}
			return fmt.Errorf("inactivity alarm time reconciliation is incomplete after %d passes: "+
				"rows were held by writers throughout", passes)
		},
	}
}

// inactivityAlarmSyncPass installs the mirror unless an earlier pass did, reconciles every row
// it can lock, and reports whether no row still differs. The install is not repeated: each
// attempt queues for a table lock that new writers then queue behind.
func inactivityAlarmSyncPass(db *gorm.DB, installed *bool) (bool, error) {
	if *installed {
		return inactivityAlarmSyncBackfillPass(db)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(inactivityAlarmSyncLockTimeout).Error; err != nil {
			return err
		}
		if err := tx.Exec(inactivityAlarmSyncFunction).Error; err != nil {
			return err
		}
		return tx.Exec(inactivityAlarmSyncTrigger).Error
	}); err != nil {
		return false, err
	}
	*installed = true
	return inactivityAlarmSyncBackfillPass(db)
}

func inactivityAlarmSyncBackfillPass(db *gorm.DB) (bool, error) {
	for after := int64(-1); ; {
		var next int64
		var pending bool
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(inactivityAlarmSyncLockTimeout).Error; err != nil {
				return err
			}
			if err := tx.Raw(inactivityAlarmSyncBackfill, after).Row().Scan(&next); err != nil {
				return err
			}
			if next >= 0 {
				return nil
			}
			// Check across all pages, including rows a writer held when we passed them.
			return tx.Raw(inactivityAlarmSyncPending).Row().Scan(&pending)
		}); err != nil {
			return false, err
		}
		if next < 0 {
			return !pending, nil
		}
		after = next
	}
}

func isInactivityAlarmSyncLockConflict(err error) bool {
	// This migration retries lock waits and deadlocks only. Serialization
	// failures still stop the migration so it can be replayed from the top.
	return rdb.IsLockNotAvailable(err) || rdb.IsDeadlock(err)
}
