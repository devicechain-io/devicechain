// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlShadowReceipts())

// An explicit SHADOW no-op has no epoch, owner proofs or policy write.
type controlShadowReceiptSnapshot struct {
	TenantID    string
	Incarnation int64
	RequestID   string
	RequestHash []byte
	Revision    int64
}

func (controlShadowReceiptSnapshot) TableName() string { return "iam_control_shadow_receipts" }

const shadowReceiptTable = `CREATE TABLE iam_control_shadow_receipts (
 tenant_id varchar(128) NOT NULL CHECK (tenant_id <> ''),
 incarnation bigint NOT NULL CHECK (incarnation > 0),
 request_id varchar(128) NOT NULL CHECK (length(btrim(request_id)) > 0),
 request_hash bytea NOT NULL CHECK (octet_length(request_hash) = 32),
 revision bigint NOT NULL CHECK (revision > 0),
 PRIMARY KEY (tenant_id,incarnation,request_id)
)`

func NewControlShadowReceipts() *gormigrate.Migration {
	return journalMigrationV20("20270408000001", func(tx *gorm.DB) error {
		return installJournalTable(tx, controlShadowReceiptSnapshot{}, shadowReceiptTable)
	})
}
