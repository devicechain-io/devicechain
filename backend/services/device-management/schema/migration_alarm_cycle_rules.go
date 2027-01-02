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

var _ = MigrationChain.Register(NewAlarmCycleRulesSchema())

// Only the composite key is needed to create the reference to the existing parent.
type ruleCycleKey struct {
	TenantId string `gorm:"primaryKey;size:128"`
	CycleID  string `gorm:"primaryKey;type:uuid"`
}

func (ruleCycleKey) TableName() string { return "alarm_cycles" }

// Deletion policy: cycle expiry and detached alarm cleanup cascade. Tenant
// purge can also delete these rows directly. Rule edits and deletes do neither.
type alarmCycleRule struct {
	TenantId       string       `gorm:"primaryKey;size:128;not null"`
	CycleID        string       `gorm:"primaryKey;type:uuid;not null"`
	RuleID         string       `gorm:"primaryKey;type:text;not null"`
	Role           string       `gorm:"type:text;not null;check:ck_alarm_cycle_rule_role,role IN ('RAISED','JOINED','HELD')"`
	ProfileVersion string       `gorm:"type:text;not null;default:''"`
	RecordedAt     time.Time    `gorm:"not null;default:(clock_timestamp())"`
	Cycle          ruleCycleKey `gorm:"belongsTo:Cycle;foreignKey:TenantId,CycleID;references:TenantId,CycleID;constraint:fk_alarm_cycle_rule_cycle,OnDelete:CASCADE"`
}

// NewAlarmCycleRulesSchema commits the child, FK and update guard together.
// The parent is the only live table needed before capture starts.
func NewAlarmCycleRulesSchema() *gormigrate.Migration {
	return &gormigrate.Migration{ID: "20270715000201", Migrate: func(db *gorm.DB) error {
		row := &alarmCycleRule{}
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
			return tx.Exec(`CREATE TRIGGER immutable_alarm_cycle_rule
				BEFORE UPDATE ON "device-management".alarm_cycle_rules
				FOR EACH ROW EXECUTE FUNCTION "device-management".reject_alarm_history_update()`).Error
		})
	}}
}
