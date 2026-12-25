// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlRouteExclusionSchema())

// routeExclusionSnapshot is this migration's own shape. The live model is
// model.DeviceRouteExclusion; never point the migration at it.
type routeExclusionSnapshot struct {
	TenantId, Route, State, Actor, Reason      string
	Generation, PlacementGroup, PlacementEpoch int64
	ErasureEpoch                               int64
	ClosingAt                                  time.Time
	ClosedAt, ReopenedAt                       *time.Time
	EvidenceDigest                             []byte
}

// The table names all seven device-management routes, so a later release can close the two
// whose evidence lives in other services (OTA, MQTT5) without changing it. This release
// refuses to close them.
func (routeExclusionSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "device-management".control_route_exclusions (
 tenant_id varchar(128) NOT NULL CHECK (length(btrim(tenant_id)) > 0),
 route varchar(64) NOT NULL CHECK (route IN ('HTTP_PULL', 'LORAWAN', 'LWM2M', 'SPARKPLUG', 'OTA', 'MQTT5', 'DESIRED_CONFIGURATION')),
 state varchar(16) NOT NULL CHECK (state IN ('OPEN', 'CLOSING', 'CLOSED')),
 generation bigint NOT NULL CHECK (generation > 0),
 placement_group bigint NOT NULL CHECK (placement_group >= 0),
 placement_epoch bigint NOT NULL CHECK (placement_epoch >= 0),
 erasure_epoch bigint NOT NULL CHECK (erasure_epoch >= 0),
 closing_at timestamptz NOT NULL,
 closed_at timestamptz,
 reopened_at timestamptz,
 evidence_digest bytea,
 actor varchar(256) NOT NULL CHECK (length(btrim(actor)) > 0),
 reason varchar(1024) NOT NULL CHECK (length(btrim(reason)) > 0),
 CONSTRAINT control_route_exclusion_closed CHECK (
   (state = 'CLOSING' AND closed_at IS NULL AND evidence_digest IS NULL AND reopened_at IS NULL) OR
   (state = 'CLOSED' AND closed_at IS NOT NULL AND evidence_digest IS NOT NULL AND reopened_at IS NULL
     AND closed_at >= closing_at AND octet_length(evidence_digest) = 32) OR
   (state = 'OPEN' AND reopened_at IS NOT NULL AND reopened_at >= closing_at)),
 PRIMARY KEY (tenant_id, route)
)`
}

// NewControlRouteExclusionSchema installs device-management's durable record of a
// route it refuses for one tenant. A row that is not OPEN fences the route; only a
// CLOSED row bound to the tenant's current placement and erasure epoch is evidence
// that the route was drained.
func NewControlRouteExclusionSchema() *gormigrate.Migration {
	return ownerMigration("20270413000100", func(tx *gorm.DB) error {
		for _, ddl := range []string{routeExclusionSnapshot{}.ddl(),
			`LOCK TABLE "device-management".control_route_exclusions IN SHARE ROW EXCLUSIVE MODE`} {
			if err := tx.Exec(ddl).Error; err != nil {
				return err
			}
		}
		return CheckControlRouteExclusions(tx)
	})
}

// CheckControlRouteExclusions validates both the original catalog and its appended
// eligibility column. The original migration can replay after the column is installed.
func CheckControlRouteExclusions(tx *gorm.DB) error {
	return checkControlTable(tx, "control_route_exclusions", routeExclusionCatalog, routeEligibilityCatalog)
}

const routeExclusionCatalog = "1c399e2c8091ab7f1a689c7103a134c016557a0539b3730055093d32901ec72a"
