// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"errors"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(newCommandDispatchFloorSchema())

type commandControlFloorSnapshot struct {
	TenantId       string    `gorm:"primaryKey;size:128"`
	PlacementEpoch uint64    `gorm:"primaryKey;autoIncrement:false"`
	Incarnation    int64     `gorm:"primaryKey;autoIncrement:false"`
	Presence       string    `gorm:"not null;size:8"`
	Generation     int64     `gorm:"not null"`
	CoverageEpoch  int64     `gorm:"not null"`
	SourceEpoch    int64     `gorm:"not null"`
	ObservedAt     time.Time `gorm:"not null"`
	SyncedAt       *time.Time
}

func (commandControlFloorSnapshot) TableName() string { return "command_control_floors" }

type commandControlVerdictSnapshot struct {
	TenantId       string    `gorm:"primaryKey;size:128"`
	PlacementEpoch uint64    `gorm:"primaryKey;autoIncrement:false"`
	Incarnation    int64     `gorm:"primaryKey;autoIncrement:false"`
	CommandId      uint      `gorm:"primaryKey;autoIncrement:false"`
	Token          string    `gorm:"not null;size:128"`
	CreatedAt      time.Time `gorm:"not null"`
	Status         string    `gorm:"not null;size:24"`
	DispatchNonce  sql.NullString
	Device         string `gorm:"not null;size:128"`
	Point          string `gorm:"not null;size:256"`
	Class          string `gorm:"size:16"`
	Kind           string `gorm:"size:16"`
	Writer         string
	Generation     int64     `gorm:"not null"`
	CoverageEpoch  int64     `gorm:"not null"`
	SourceEpoch    int64     `gorm:"not null"`
	ReadAt         time.Time `gorm:"not null"`
	RefreshAfter   time.Time `gorm:"not null;index:idx_command_control_verdicts_refresh"`
	Decision       string    `gorm:"type:text;not null"`
}

func (commandControlVerdictSnapshot) TableName() string { return "command_control_verdicts" }

type commandDispatchProvenanceSnapshot struct {
	FloorCoverageEpoch *int64
	FloorObservedAt    *time.Time
	FloorSyncedAt      *time.Time
}

func (commandDispatchProvenanceSnapshot) TableName() string { return "control_admission_journal" }

func newCommandDispatchFloorSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270112161311",
		Migrate: func(tx *gorm.DB) error {
			journal := &commandDispatchProvenanceSnapshot{}
			for _, field := range []string{"FloorCoverageEpoch", "FloorObservedAt", "FloorSyncedAt"} {
				if !tx.Migrator().HasColumn(journal, field) {
					if err := tx.Migrator().AddColumn(journal, field); err != nil {
						return err
					}
				}
			}
			return tx.AutoMigrate(&commandControlFloorSnapshot{}, &commandControlVerdictSnapshot{})
		},
		Rollback: func(*gorm.DB) error { return errors.New("dispatch floor tables are retained across rolling upgrades") },
	}
}
