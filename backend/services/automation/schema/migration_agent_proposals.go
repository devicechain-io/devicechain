// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const AgentProposalsSchemaID = "20270601000051"

var _ = MigrationChain.Register(NewAgentProposalsSchema())

// agentProposalSnapshot is the frozen shape of this area's agent-proposal ledger: one row per
// intent an AI agent asked for, with its action, digest, proposer, decision and approvals. The
// character tenant_id column puts it in the tenant purge.
type agentProposalSnapshot struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt gorm.DeletedAt `gorm:"index"`

	TenantId string `gorm:"index;not null;size:128"`

	Token             string         `gorm:"size:64;not null;index"`
	RequestId         string         `gorm:"size:128;not null"`
	EffectToken       string         `gorm:"size:64;not null"`
	Kind              string         `gorm:"size:32;not null"`
	State             string         `gorm:"size:16;not null;index"`
	Payload           datatypes.JSON `gorm:"not null"`
	TargetSet         datatypes.JSON `gorm:"not null"`
	Dependencies      datatypes.JSON `gorm:"not null"`
	Digest            string         `gorm:"size:80;not null"`
	Impact            string         `gorm:"size:16;not null"`
	TargetCount       int            `gorm:"not null"`
	ProposerSub       string         `gorm:"size:320;not null;index"`
	ProposerClient    string         `gorm:"size:255;not null;index"`
	ClientAttested    bool           `gorm:"not null"`
	ProposerSid       sql.NullString `gorm:"size:64"`
	Provenance        *datatypes.JSON
	Rationale         sql.NullString `gorm:"size:2048"`
	PolicyVersion     int            `gorm:"not null"`
	RequiredApprovals int            `gorm:"not null"`
	Approvals         datatypes.JSON `gorm:"not null"`
	Revision          int            `gorm:"not null"`
	Reasons           datatypes.JSON `gorm:"not null"`
	ExpiresAt         time.Time      `gorm:"not null;index"`
	ResultRef         sql.NullString `gorm:"size:128"`
	DecidedAt         sql.NullTime
	DecidedBy         sql.NullString `gorm:"size:320"`
	Note              sql.NullString `gorm:"size:512"`
	ExecutedAt        sql.NullTime
}

func (agentProposalSnapshot) TableName() string { return "agent_proposals" }

// NewAgentProposalsSchema adds the ledger. It touches no existing table, so pods of the previous
// release running beside new ones never see it. A token names one row, and an agent's request key
// one proposal of its client and principal.
func NewAgentProposalsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: AgentProposalsSchemaID,
		Migrate: func(db *gorm.DB) error {
			if err := db.AutoMigrate(&agentProposalSnapshot{}); err != nil {
				return err
			}
			for _, stmt := range []string{
				`CREATE UNIQUE INDEX IF NOT EXISTS uix_agent_proposals_tenant_token
					ON agent_proposals (tenant_id, token) WHERE deleted_at IS NULL`,
				`CREATE UNIQUE INDEX IF NOT EXISTS uix_agent_proposals_request
					ON agent_proposals (tenant_id, proposer_client, proposer_sub, request_id) WHERE deleted_at IS NULL`,
			} {
				if err := db.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error { return errors.New("the agent proposal ledger cannot be rolled back") },
	}
}
