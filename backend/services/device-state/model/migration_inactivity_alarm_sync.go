// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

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

var inactivityAlarmSyncBackfill = `WITH batch AS (
    SELECT id FROM ` + inactivityAlarmSyncTable + `
    WHERE id > ? AND inactivity_alarm_time IS DISTINCT FROM inactivity_alarm_time_v2
    ORDER BY id LIMIT 1000 FOR UPDATE SKIP LOCKED
), repaired AS (
    UPDATE ` + inactivityAlarmSyncTable + ` SET inactivity_alarm_time_v2 = inactivity_alarm_time
    WHERE id IN (SELECT id FROM batch)
    RETURNING id
)
SELECT COALESCE(max(id), -1) FROM repaired`

var inactivityAlarmSyncPending = `SELECT EXISTS (
    SELECT 1 FROM ` + inactivityAlarmSyncTable + ` WHERE inactivity_alarm_time IS DISTINCT FROM inactivity_alarm_time_v2
)`

// NewInactivityAlarmTimeSyncSchema installs the mirror before reconciling existing rows.
// The trigger changes NEW in the writing transaction, so both releases see the
// same committed value. UPDATE detects changes on either side, including NULL clears.
// Replaying old-to-new reconciliation only touches rows that still differ.
//
// The backfill never waits on a row lock (SKIP LOCKED): waiting behind a v1.15 batch writer
// is the lock-order cycle documented at SweepInactive. A row a writer held is therefore
// left for the next pass, after a pause, up to inactivityAlarmSyncPasses times; a writer's
// locks last one batch, so a later pass finds the row free. The same pause covers the
// trigger install giving up on its lock_timeout behind a busy table. Only when the rows
// still differ after every pass does the migration fail, because a mismatch left behind is
// a wrong answer from the deprecated field, and the next attempt starts again from the top.
func NewInactivityAlarmTimeSyncSchema() *gormigrate.Migration {
	return newInactivityAlarmTimeSync(inactivityAlarmSyncPasses, inactivityAlarmSyncPause)
}

const (
	// inactivityAlarmSyncPasses and inactivityAlarmSyncPause bound the wait for rows a writer
	// holds to about a minute: well inside the migration Job's deadline, and many times the
	// one transaction a writer holds its locks for.
	inactivityAlarmSyncPasses = 12
	inactivityAlarmSyncPause  = 5 * time.Second
)

// lockNotAvailable is the SQLSTATE of a statement that gave up on its lock_timeout.
const lockNotAvailable = "55P03"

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
				if err != nil && !isLockNotAvailable(err) {
					return err
				}
				if done {
					return nil
				}
				last = err
			}
			if last != nil {
				return fmt.Errorf("inactivity alarm time reconciliation: no lock after %d passes: %w", passes, last)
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
		if err := tx.Exec(`SET LOCAL lock_timeout = '5s'`).Error; err != nil {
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
		if err := db.Raw(inactivityAlarmSyncBackfill, after).Row().Scan(&next); err != nil {
			return false, err
		}
		if next < 0 {
			break
		}
		after = next
	}
	// Count without SKIP LOCKED: a row left only because a writer held it still differs.
	var pending bool
	if err := db.Raw(inactivityAlarmSyncPending).Row().Scan(&pending); err != nil {
		return false, err
	}
	return !pending, nil
}

func isLockNotAvailable(err error) bool {
	var coded interface{ SQLState() string }
	return errors.As(err, &coded) && coded.SQLState() == lockNotAvailable
}
