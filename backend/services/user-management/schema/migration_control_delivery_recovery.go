// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlDeliveryRecovery())

type controlDeliveryRecoverySnapshot struct {
	TenantID                      string
	Incarnation, Epoch            int64
	RequestID, Target             string
	Revision                      int64
	PlacementGroup                int32
	PlacementEpoch, ProofRound    int64
	CensusHash                    []byte
	DeviceFloor, CommandFloor     int64
	Reason                        string
	CreatedAt                     time.Time
	DeviceHoldAck, CommandHoldAck []byte
}

func (controlDeliveryRecoverySnapshot) TableName() string { return "iam_control_delivery_recovery" }

// The decision is separate from activation receipts. Each nullable acknowledgement
// reserves space for one verified hold attestation. NULL means still outstanding.
const deliveryRecoveryTable = `CREATE TABLE iam_control_delivery_recovery (
 tenant_id varchar(128) NOT NULL CHECK (tenant_id <> ''),
 incarnation bigint NOT NULL CHECK (incarnation > 0),
 epoch bigint NOT NULL CHECK (epoch > 0),
 request_id varchar(128) NOT NULL CHECK (length(btrim(request_id)) > 0),
 target varchar(16) NOT NULL CHECK (target = 'ENFORCE'),
 revision bigint NOT NULL CHECK (revision > 0),
 placement_group integer NOT NULL CHECK (placement_group >= 0),
 placement_epoch bigint NOT NULL CHECK (placement_epoch >= 0),
 proof_round bigint NOT NULL CHECK (proof_round > 0),
 census_hash bytea NOT NULL CHECK (octet_length(census_hash) = 32),
 device_floor bigint NOT NULL CHECK (device_floor >= 0),
 command_floor bigint NOT NULL CHECK (command_floor >= 0),
 reason varchar(32) NOT NULL CHECK (reason IN ('PARTICIPATION_LOST','EXCLUSION_LOST')),
 created_at timestamptz NOT NULL CHECK (isfinite(created_at)),
 device_hold_ack bytea CHECK (octet_length(device_hold_ack) BETWEEN 1 AND 65536),
 command_hold_ack bytea CHECK (octet_length(command_hold_ack) BETWEEN 1 AND 65536),
 PRIMARY KEY (tenant_id, incarnation, epoch)
)`

func NewControlDeliveryRecovery() *gormigrate.Migration {
	return journalMigrationV20("20270414000103", func(tx *gorm.DB) error {
		return installJournalTable(tx, controlDeliveryRecoverySnapshot{}, deliveryRecoveryTable)
	})
}
