// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlRouteEligibilitySchema())

const routeEligibilityCatalog = "f2982798ca785fc93d08bdb20fde6d280e42754738c1de1a42de002d38b58974"

// NewControlRouteEligibilitySchema adds an activation request's pin to a closed route.
func NewControlRouteEligibilitySchema() *gormigrate.Migration {
	return ownerMigration("20270420000102", func(tx *gorm.DB) error {
		if err := tx.Exec(`ALTER TABLE "device-management".control_route_exclusions
			ADD COLUMN IF NOT EXISTS eligibility_request_id varchar(128)`).Error; err != nil {
			return err
		}
		return checkControlTable(tx, "control_route_exclusions", routeEligibilityCatalog)
	})
}
