// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlActivationSchema())

// One immutable receipt per tenant, epoch and barrier or acknowledging store.
// The highest epoch is the only resumable one. No rows are seeded.
type controlActivationEventSnapshot struct {
	TenantId    string    `gorm:"primaryKey;size:128"`
	Epoch       int64     `gorm:"primaryKey;autoIncrement:false;check:control_epoch_positive,epoch > 0"`
	Step        string    `gorm:"primaryKey;type:text;check:control_step_known,step IN ('PREPARE','QUIESCE','COMMIT','device-management','command-delivery')"`
	Incarnation uint      `gorm:"not null;check:control_incarnation_positive,incarnation > 0"`
	Revision    int64     `gorm:"not null;check:control_revision_positive,revision > 0"`
	Actor       string    `gorm:"size:256;not null"`
	Reason      string    `gorm:"size:1024;not null"`
	CreatedAt   time.Time `gorm:"not null"`
}

func (controlActivationEventSnapshot) TableName() string { return "iam_control_activation_events" }

func NewControlActivationSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270219000001",
		Migrate: func(tx *gorm.DB) error {
			m := tx.Migrator()
			if m.HasTable(&controlActivationEventSnapshot{}) {
				return nil
			}
			return m.CreateTable(&controlActivationEventSnapshot{})
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("control activation history survives binary rollback")
		},
	}
}
