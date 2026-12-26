// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewEdgeAgentsSchema())

// edgeAgentSnapshot is the frozen shape of the last status each edge agent reported.
type edgeAgentSnapshot struct {
	TenantId        string    `gorm:"primaryKey;size:128"`
	DeviceId        uint      `gorm:"primaryKey;autoIncrement:false;index:idx_edge_agents_device"`
	Version         string    `gorm:"not null;size:64"`
	OS              string    `gorm:"column:os;not null;size:32"`
	Arch            string    `gorm:"not null;size:32"`
	StartedAt       time.Time `gorm:"not null"`
	ReportedAt      time.Time `gorm:"not null"`
	EverySeconds    int       `gorm:"not null"`
	BacklogEvents   int64     `gorm:"not null"`
	BacklogBytes    int64     `gorm:"not null"`
	DroppedEvents   int64     `gorm:"not null"`
	CommandsEnabled bool      `gorm:"not null"`
	WaitingCommands int64     `gorm:"not null"`
	StoreId         string    `gorm:"not null;size:36"`
}

func (edgeAgentSnapshot) TableName() string { return "edge_agents" }

// NewEdgeAgentsSchema adds the table behind the edge agents page. Its rows go with their device
// through the foreign key, also when a pod of the previous release deletes the device.
func NewEdgeAgentsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270601000012",
		Migrate: func(tx *gorm.DB) error {
			if err := tx.AutoMigrate(&edgeAgentSnapshot{}); err != nil {
				return err
			}
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			return addForeignKeyIfAbsent(tx, "edge_agents", "fk_edge_agents_device",
				`ALTER TABLE "device-management"."edge_agents" ADD CONSTRAINT fk_edge_agents_device `+
					`FOREIGN KEY (device_id) REFERENCES "device-management"."devices"(id) ON DELETE CASCADE NOT VALID;`)
		},
		Rollback: func(tx *gorm.DB) error { return dropTables(tx, []string{"edge_agents"}) },
	}
}
