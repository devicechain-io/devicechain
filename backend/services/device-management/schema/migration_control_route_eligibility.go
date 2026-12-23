// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlRouteEligibilitySchema())

const routeEligibilityCatalog = "7a0f36ce4fed80eefb200ec2351bdffc93a9bf8950bcbf5e8ecdaac371948c6b"

// routeEligibilitySnapshot is this migration's own picture of the column and
// the rule it carries: a pin is only meaningful on a closed route and is never
// blank. Both statements can run again after a failed attempt.
type routeEligibilitySnapshot struct {
	EligibilityRequestID *string
}

func (routeEligibilitySnapshot) ddl() []string {
	return []string{
		`ALTER TABLE "device-management".control_route_exclusions
 ADD COLUMN IF NOT EXISTS eligibility_request_id varchar(128)`,
		`ALTER TABLE "device-management".control_route_exclusions
 DROP CONSTRAINT IF EXISTS control_route_exclusion_eligibility`,
		`ALTER TABLE "device-management".control_route_exclusions
 ADD CONSTRAINT control_route_exclusion_eligibility CHECK (
   eligibility_request_id IS NULL OR
   (state = 'CLOSED' AND length(btrim(eligibility_request_id)) > 0))`,
	}
}

// NewControlRouteEligibilitySchema adds an activation request's pin to a closed route.
// The table is busy during a tenant purge sweep, so the change waits for a
// quiet moment through the shared helper instead of the owner retry.
func NewControlRouteEligibilitySchema() *gormigrate.Migration {
	install := func(tx *gorm.DB) error {
		if err := tx.Exec(`SET LOCAL search_path = pg_catalog, "device-management", pg_temp; SET LOCAL statement_timeout = '10s'`).Error; err != nil {
			return err
		}
		for _, ddl := range (routeEligibilitySnapshot{}).ddl() {
			if err := tx.Exec(ddl).Error; err != nil {
				return err
			}
		}
		return checkControlTable(tx, "control_route_exclusions", routeEligibilityCatalog)
	}
	m := ownerMigration("20270420000204", install)
	m.Migrate = func(db *gorm.DB) error {
		if db.Dialector.Name() == "sqlite" {
			return nil
		}
		return rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive,
			[]string{writerSchema + "control_route_exclusions"}, install)
	}
	return m
}
