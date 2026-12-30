// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

type outcomePermitColumns struct {
	PermitId       *int64
	StartedBy      *string `gorm:"size:320"`
	StartedSession *string `gorm:"size:128"`
	StartedAt      *time.Time
	LeaseUntil     *time.Time
	ClosedAt       *time.Time
	StopCode       *string `gorm:"size:64"`
}

func (outcomePermitColumns) TableName() string { return "outcome_offers" }

type reservationColumn struct {
	ConfigKey *string `gorm:"size:128"`
}

func (reservationColumn) TableName() string { return "intent_permit_devices" }

type fixedReservationSource struct {
	ID       int64
	TenantId string
	Spec     string
}

func (fixedReservationSource) TableName() string { return "intent_permits" }

var OutcomePermitsSchema = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270615000006",
	Migrate: func(db *gorm.DB) error {
		for _, row := range []interface{ TableName() string }{outcomePermitColumns{}, reservationColumn{}} {
			add := func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(row); err != nil || row != (reservationColumn{}) {
					return err
				}
				// Old pods write this table, so its index is built under the same bounded lock.
				return tx.Exec("CREATE UNIQUE INDEX IF NOT EXISTS uix_intent_reservation ON intent_permit_devices (tenant_id, incarnation, config_key)").Error
			}
			if db.Dialector.Name() == "postgres" {
				if err := rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive, []string{writerSchema + row.TableName()}, add); err != nil {
					return err
				}
			} else if err := add(db); err != nil {
				return err
			}
		}
		if err := db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS uix_outcome_permit_open ON outcome_offers (tenant_id, token) WHERE permit_id IS NOT NULL AND closed_at IS NULL").Error; err != nil {
			return err
		}
		// A conflict, missing permit or unreadable spec leaves NULL, as do old
		// inserts after this pass. Only outcome starts require a complete set.
		var batch []fixedReservationSource
		return db.Where("closed_at IS NULL").FindInBatches(&batch, 100, func(tx *gorm.DB, _ int) error {
			for _, p := range batch {
				s, err := intent.Parse([]byte(p.Spec))
				if err != nil {
					continue
				}
				key := s.Point.ConfigKey
				err = tx.Exec(`UPDATE intent_permit_devices SET config_key = ?
					WHERE tenant_id = ? AND permit_id = ? AND config_key IS NULL AND incarnation = device_id
					AND NOT EXISTS (SELECT 1 FROM intent_permit_devices d WHERE d.tenant_id = ?
						AND d.incarnation = intent_permit_devices.incarnation AND d.config_key = ?)`,
					key, p.TenantId, p.ID, p.TenantId, key).Error
				if err != nil && !rdb.IsUniqueViolation(err) {
					return err
				}
			}
			return nil
		}).Error
	},
})
