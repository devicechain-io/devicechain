// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlFloorSchema())

type controlFloorHeadSnapshot struct {
	TenantId               string `gorm:"primaryKey;size:128"`
	CoverageEpoch          int64  `gorm:"not null;default:0"`
	PublishedGeneration    int64  `gorm:"not null;default:0"`
	PublishedCoverageEpoch int64  `gorm:"not null;default:0"`
}

func (controlFloorHeadSnapshot) TableName() string { return "control_claim_heads" }

type controlDispatchProvenanceSnapshot struct {
	FloorCoverageEpoch *int64
	FloorObservedAt    *time.Time
	FloorSyncedAt      *time.Time
}

func (controlDispatchProvenanceSnapshot) TableName() string { return "control_admission_journal" }

// NewControlFloorSchema adds the coalescing publication watermarks and receipt provenance.
func NewControlFloorSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270120000003",
		Migrate: func(tx *gorm.DB) error {
			head := &controlFloorHeadSnapshot{}
			for _, field := range []string{"CoverageEpoch", "PublishedGeneration", "PublishedCoverageEpoch"} {
				if !tx.Migrator().HasColumn(head, field) {
					if err := tx.Migrator().AddColumn(head, field); err != nil {
						return err
					}
				}
			}
			journal := &controlDispatchProvenanceSnapshot{}
			for _, field := range []string{"FloorCoverageEpoch", "FloorObservedAt", "FloorSyncedAt"} {
				if !tx.Migrator().HasColumn(journal, field) {
					if err := tx.Migrator().AddColumn(journal, field); err != nil {
						return err
					}
				}
			}
			return tx.Exec(`CREATE INDEX IF NOT EXISTS idx_control_claim_heads_pending
				ON control_claim_heads (tenant_id) WHERE published_generation < generation OR published_coverage_epoch < coverage_epoch`).Error
		},
		Rollback: func(*gorm.DB) error { return errors.New("claim floor columns are retained across rolling upgrades") },
	}
}
