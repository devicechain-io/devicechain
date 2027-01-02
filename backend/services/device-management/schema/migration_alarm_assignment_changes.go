// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewAlarmAssignmentChangesSchema())

// Frozen FK target. CreateTable only creates the child. Never AutoMigrate
// this partial snapshot over the live alarm history.
type assignmentCycleKey struct {
	TenantId string `gorm:"primaryKey;size:128"`
	CycleID  string `gorm:"primaryKey;type:uuid"`
}

func (assignmentCycleKey) TableName() string { return "alarm_cycles" }

// Deletion policy: history lasts until cycle expiry or direct tenant purge.
// Membership IDs are historical facts. Disabling or deleting a member does
// not release an assignment. A NULL new owner records an explicit release.
type alarmAssignmentChange struct {
	TenantId             string `gorm:"primaryKey;size:128;not null"`
	CycleID              string `gorm:"primaryKey;type:uuid;not null"`
	Revision             int64  `gorm:"primaryKey;not null;check:ck_alarm_assignment_revision,revision > 0"`
	ActorMembershipID    int64  `gorm:"not null"`
	PreviousMembershipID *int64
	NewMembershipID      *int64
	ChangedAt            time.Time          `gorm:"not null"`
	Cycle                assignmentCycleKey `gorm:"belongsTo:Cycle;foreignKey:TenantId,CycleID;references:TenantId,CycleID;constraint:fk_alarm_assignment_cycle,OnDelete:CASCADE"`
}

// NewAlarmAssignmentChangesSchema installs the table, composite FK and
// update guard in one commit. A restart sees all three or none of them.
func NewAlarmAssignmentChangesSchema() *gormigrate.Migration {
	return &gormigrate.Migration{ID: "20270702000001", Migrate: func(db *gorm.DB) error {
		row := &alarmAssignmentChange{}
		if db.Migrator().HasTable(row) {
			return nil
		}
		if db.Dialector.Name() != "postgres" {
			return db.Migrator().CreateTable(row)
		}
		ctx, cancel := context.WithTimeout(db.Statement.Context, alarmCycleLockBudget)
		defer cancel()
		return rdb.AlterBusyTable(ctx, db, `"device-management".alarm_cycles`, func(tx *gorm.DB) error {
			if err := tx.Migrator().CreateTable(row); err != nil {
				return err
			}
			return tx.Exec(`CREATE TRIGGER immutable_alarm_assignment_change
				BEFORE UPDATE ON "device-management".alarm_assignment_changes
				FOR EACH ROW EXECUTE FUNCTION "device-management".reject_alarm_history_update()`).Error
		})
	}}
}
