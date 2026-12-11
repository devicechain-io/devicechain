// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(newInactivityAlarmTriggerGuards())

// These definitions snapshot the table, columns and function installed by 20261210120000.
// An ordinary heartbeat supplies NULL in both columns. Single-column inserts still
// mirror their timestamp, and conflicting non-NULL inputs still reach the function.
const inactivityAlarmInsertTrigger = `CREATE OR REPLACE TRIGGER sync_inactivity_alarm_time_insert
BEFORE INSERT ON "device-state".device_states FOR EACH ROW
WHEN (NEW.inactivity_alarm_time IS DISTINCT FROM NEW.inactivity_alarm_time_v2)
EXECUTE FUNCTION "device-state".sync_inactivity_alarm_time();`

// Either version may set or clear its own column, so compare each column to its own
// previous value. A folded upsert assigning the same timestamp skips the function.
const inactivityAlarmUpdateTrigger = `CREATE OR REPLACE TRIGGER sync_inactivity_alarm_time
BEFORE UPDATE OF inactivity_alarm_time, inactivity_alarm_time_v2 ON "device-state".device_states FOR EACH ROW
WHEN (NEW.inactivity_alarm_time IS DISTINCT FROM OLD.inactivity_alarm_time
    OR NEW.inactivity_alarm_time_v2 IS DISTINCT FROM OLD.inactivity_alarm_time_v2)
EXECUTE FUNCTION "device-state".sync_inactivity_alarm_time();`

func newInactivityAlarmTriggerGuards() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261210130000",
		Migrate: func(db *gorm.DB) error {
			// Replace the combined trigger in place to keep the table lock at
			// SHARE ROW EXCLUSIVE. Install both arms in one transaction so a
			// failed installation leaves the old bridge active for both writers.
			return db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec(`SET LOCAL lock_timeout = '5s'`).Error; err != nil {
					return err
				}
				if err := tx.Exec(inactivityAlarmUpdateTrigger).Error; err != nil {
					return err
				}
				return tx.Exec(inactivityAlarmInsertTrigger).Error
			})
		},
	}
}
