// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlReturnsV20())

// One immutable follow-up per in-flight epoch. The existing partial unique
// index continues to allow exactly one unfinished request per tenant.
type controlReturnV20Snapshot struct {
	TenantID                string
	Incarnation, AfterEpoch int64
	RequestID               string
	RequestHash             []byte
	Actor, Reason           string
	CreatedAt               time.Time
}

func (controlReturnV20Snapshot) TableName() string { return "iam_control_activation_returns" }

const returnTableV20 = `CREATE TABLE iam_control_activation_returns (
 tenant_id varchar(128) NOT NULL CHECK (tenant_id <> ''),
 incarnation bigint NOT NULL CHECK (incarnation > 0),
 after_epoch bigint NOT NULL CHECK (after_epoch > 0),
 request_id varchar(128) NOT NULL CHECK (length(btrim(request_id)) > 0),
 request_hash bytea NOT NULL CHECK (octet_length(request_hash) = 32),
 actor varchar(256) NOT NULL CHECK (length(btrim(actor)) > 0),
 reason varchar(1024) NOT NULL CHECK (length(btrim(reason)) > 0),
 created_at timestamptz NOT NULL CHECK (isfinite(created_at)),
 PRIMARY KEY (tenant_id,incarnation,after_epoch)
)`

func NewControlReturnsV20() *gormigrate.Migration {
	return journalMigrationV20("20270405000109", func(tx *gorm.DB) error {
		return installJournalTable(tx, controlReturnV20Snapshot{}, returnTableV20)
	})
}
