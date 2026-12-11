// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDelegatedAlarmProposalsSchema())

// delegatedAlarmProposal is the frozen storage snapshot. The character tenant_id
// lets earlier releases discover and sweep the table through the purge catalog.
type delegatedAlarmProposal struct {
	ID         uint           `gorm:"primaryKey;index:idx_delegated_alarm_proposal_list,priority:4"`
	CreatedAt  time.Time      `gorm:"not null"`
	ExpiresAt  time.Time      `gorm:"not null"`
	TenantId   string         `gorm:"size:128;not null;uniqueIndex:uix_delegated_alarm_proposal_token,priority:1;uniqueIndex:uix_delegated_alarm_proposal_request,priority:1;index:idx_delegated_alarm_proposal_list,priority:1"`
	Token      string         `gorm:"size:64;not null;uniqueIndex:uix_delegated_alarm_proposal_token,priority:2"`
	Membership string         `gorm:"size:128;not null;uniqueIndex:uix_delegated_alarm_proposal_request,priority:2;index:idx_delegated_alarm_proposal_list,priority:2"`
	Customer   string         `gorm:"size:128;not null;index:idx_delegated_alarm_proposal_list,priority:3"`
	RequestId  string         `gorm:"size:128;not null;uniqueIndex:uix_delegated_alarm_proposal_request,priority:3"`
	Principal  string         `gorm:"size:320;not null"`
	SessionId  string         `gorm:"size:64;not null"`
	Digest     string         `gorm:"size:80;not null"`
	Terms      datatypes.JSON `gorm:"not null"`
}

// NewDelegatedAlarmProposalsSchema adds the dormant ACK ledger. AutoMigrate
// creates the table and indexes on a fresh install and resumes incomplete DDL
// on replay. Legacy proposals continue to use their own table.
func NewDelegatedAlarmProposalsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270215120000",
		Migrate: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&delegatedAlarmProposal{})
		},
		Rollback: func(tx *gorm.DB) error {
			return dropTables(tx, []string{"delegated_alarm_proposals"})
		},
	}
}
