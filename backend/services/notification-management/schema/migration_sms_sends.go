// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewSMSSendsSchema())

// NewSMSSendsSchema adds what sending alarms as text messages needs (Preview, dormant).
//
//   - uix_sms_sends_step makes one step of one alarm one text through one channel, however many
//     replicas or redeliveries try it. The step is stored as the numbers that identify it.
//   - sms_daily is what a tenant has used of its limit on one UTC day, written YYYY-MM-DD.
//
// Neither holds a phone number. Both carry tenant_id, so the catalog-driven purge erases them with
// the tenant. Every statement is IF NOT EXISTS: migrations replay from the top after a failure.
func NewSMSSendsSchema() *gormigrate.Migration {
	const sends = `"notification-management".sms_sends`
	const daily = `"notification-management".sms_daily`
	statements := []string{
		`CREATE TABLE IF NOT EXISTS ` + sends + ` (
			id bigserial PRIMARY KEY,
			tenant_id varchar(128) NOT NULL,
			channel_id bigint NOT NULL,
			alarm_token varchar(128) NOT NULL,
			cycle_us bigint NOT NULL,
			step varchar(16) NOT NULL,
			step_ref bigint NOT NULL,
			reserved_at timestamp with time zone NOT NULL,
			status varchar(16) NOT NULL,
			reason varchar(32),
			settled_at timestamp with time zone
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uix_sms_sends_step ON ` + sends + ` (tenant_id, channel_id, alarm_token, cycle_us, step, step_ref);`,
		`CREATE TABLE IF NOT EXISTS ` + daily + ` (
			tenant_id varchar(128) NOT NULL,
			day varchar(10) NOT NULL,
			ceiling bigint NOT NULL,
			used bigint NOT NULL,
			PRIMARY KEY (tenant_id, day)
		);`,
	}
	return &gormigrate.Migration{
		ID: "20270622000511",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range statements {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`DROP TABLE IF EXISTS ` + daily + `, ` + sends + `;`).Error
		},
	}
}
