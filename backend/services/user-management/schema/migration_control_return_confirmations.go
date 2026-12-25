// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlReturnConfirmations())

// One operator's confirmation that a return may end the effect of the claims
// seen at one generation. A repeated confirmation is the same row, and a claim
// changed since needs another. Like the activation events, a row is never
// updated or deleted before the tenant is purged. No rows are seeded.
type controlReturnConfirmationSnapshot struct {
	TenantID        string
	Incarnation     int64
	RequestID       string
	ClaimGeneration int64
	Epoch           int64
	Actor           string
	Reason          string
	Incident        string
	CreatedAt       time.Time
}

func (controlReturnConfirmationSnapshot) TableName() string {
	return "iam_control_return_confirmations"
}

const returnConfirmationTable = `CREATE TABLE iam_control_return_confirmations (
 tenant_id varchar(128) NOT NULL CHECK (tenant_id <> ''),
 incarnation bigint NOT NULL CHECK (incarnation > 0),
 request_id varchar(128) NOT NULL CHECK (length(btrim(request_id)) > 0),
 claim_generation bigint NOT NULL CHECK (claim_generation >= 0),
 epoch bigint NOT NULL CHECK (epoch > 0),
 actor varchar(256) NOT NULL CHECK (actor <> ''),
 reason varchar(1024) NOT NULL CHECK (length(btrim(reason)) > 0),
 incident varchar(256) NOT NULL CHECK (length(btrim(incident)) > 0),
 created_at timestamptz NOT NULL CHECK (isfinite(created_at)),
 PRIMARY KEY (tenant_id,incarnation,request_id,claim_generation)
)`

func NewControlReturnConfirmations() *gormigrate.Migration {
	return journalMigrationV20("20270420000103", func(tx *gorm.DB) error {
		return installJournalTable(tx, controlReturnConfirmationSnapshot{}, returnConfirmationTable)
	})
}
