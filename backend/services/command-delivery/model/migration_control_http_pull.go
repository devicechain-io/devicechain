// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewHTTPPullExclusionSchema())

// httpPullExclusionSnapshot is this migration's own shape. The live model is
// CommandRouteExclusion; never point the migration at it.
type httpPullExclusionSnapshot struct {
	TenantId, Route, State, Actor, Reason      string
	Generation, PlacementGroup, PlacementEpoch int64
	ErasureEpoch                               int64
	ClosingAt                                  time.Time
	ClosedAt, ReopenedAt                       *time.Time
	EvidenceDigest                             []byte
}

func (httpPullExclusionSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "command-delivery".control_http_pull_exclusions (
 tenant_id varchar(128) NOT NULL CHECK (length(btrim(tenant_id)) > 0),
 route varchar(64) NOT NULL CHECK (route = 'HTTP_PULL'),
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
 CONSTRAINT control_http_pull_exclusion_closed CHECK (
   (state = 'CLOSING' AND closed_at IS NULL AND evidence_digest IS NULL AND reopened_at IS NULL) OR
   (state = 'CLOSED' AND closed_at IS NOT NULL AND evidence_digest IS NOT NULL AND reopened_at IS NULL
     AND closed_at >= closing_at AND octet_length(evidence_digest) = 32) OR
   (state = 'OPEN' AND reopened_at IS NOT NULL AND reopened_at >= closing_at)),
 PRIMARY KEY (tenant_id, route)
)`
}

// NewHTTPPullExclusionSchema leaves the original two-route CHECK and all
// serving tables alone. A replay only checks the new table's catalog.
func NewHTTPPullExclusionSchema() *gormigrate.Migration {
	return commandMigrationV20("20270416000001", func(tx *gorm.DB) error {
		if err := tx.Exec(httpPullExclusionSnapshot{}.ddl()).Error; err != nil {
			return err
		}
		return checkHTTPPullExclusions(tx)
	})
}

func checkHTTPPullExclusions(tx *gorm.DB) error {
	return checkControlTable(tx, "control_http_pull_exclusions", "2d95d57f0cd013544979f355b17993a893c06c3b7662a08326328dce651de9be")
}
