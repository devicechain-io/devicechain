// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// NewLatestMeasurementTextsSchema creates the sibling from its own snapshot.
// Table and index creation are separately re-runnable after a partial migration.
func NewLatestMeasurementTextsSchema() *gormigrate.Migration {
	type latestMeasurementText struct {
		TenantId    string `gorm:"not null;size:128;uniqueIndex:idx_latest_measurement_text_tenant_device_name,priority:1"`
		DeviceToken string `gorm:"type:text;not null;uniqueIndex:idx_latest_measurement_text_tenant_device_name,priority:2"`
		Name        string `gorm:"type:text;not null;uniqueIndex:idx_latest_measurement_text_tenant_device_name,priority:3"`
		TextDigest  []byte `gorm:"type:bytea;not null"`
		TextValue   string `gorm:"type:text;not null"`
		CreatedAt   time.Time
		UpdatedAt   time.Time
	}
	return &gormigrate.Migration{ID: "20261128120100", Migrate: func(tx *gorm.DB) error {
		m := tx.Migrator()
		if !m.HasTable(&latestMeasurementText{}) {
			if err := m.CreateTable(&latestMeasurementText{}); err != nil {
				return err
			}
		}
		if !m.HasIndex(&latestMeasurementText{}, "idx_latest_measurement_text_tenant_device_name") {
			return m.CreateIndex(&latestMeasurementText{}, "idx_latest_measurement_text_tenant_device_name")
		}
		return nil
	}}
}
