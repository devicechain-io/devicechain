// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// NewLatestMeasurementTextDigestSchema expands the hot row without changing old
// writers: nullable, no default, no backfill. The local shape is a frozen snapshot.
func NewLatestMeasurementTextDigestSchema() *gormigrate.Migration {
	type latestMeasurement struct {
		TextDigest []byte `gorm:"type:bytea"`
	}
	return &gormigrate.Migration{ID: "20261128120000", Migrate: func(tx *gorm.DB) error {
		if tx.Migrator().HasColumn(&latestMeasurement{}, "TextDigest") {
			return nil
		}
		return tx.Migrator().AddColumn(&latestMeasurement{}, "TextDigest")
	}}
}
