// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlActivationRoundsSchema())

// activationRoundSnapshot is this migration's own shape. The live model is
// controljournal.ActivationRound; never point the migration at it.
type activationRoundSnapshot struct {
	TenantId, RequestID  string
	Incarnation, Epoch   int64
	ProofRound           int64
	CensusHash, Manifest []byte
}

func (activationRoundSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "command-delivery".control_activation_rounds (
 tenant_id varchar(128) PRIMARY KEY CHECK (length(btrim(tenant_id)) > 0),
 incarnation bigint NOT NULL CHECK (incarnation > 0),
 epoch bigint NOT NULL CHECK (epoch > 0),
 proof_round bigint NOT NULL CHECK (proof_round > 0),
 request_id varchar(128) NOT NULL CHECK (length(btrim(request_id)) > 0),
 census_hash bytea NOT NULL CHECK (octet_length(census_hash) = 32),
 manifest bytea NOT NULL CHECK (octet_length(manifest) BETWEEN 1 AND 65536)
)`
}

// NewControlActivationRoundsSchema adds the one manifest each tenant's current
// activation was staged with. The table is new and no build that cannot
// enforce writes it, so nothing is backfilled and the tenant purge sweeps it.
func NewControlActivationRoundsSchema() *gormigrate.Migration {
	return commandMigrationV20("20270420000405", func(tx *gorm.DB) error {
		return tx.Exec(activationRoundSnapshot{}.ddl()).Error
	})
}
