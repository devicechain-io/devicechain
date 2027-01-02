// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewEdgeRulesSchema())

// Keep the previous writer's prepared statements valid across rollout.
type edgeRuleSnapshot struct {
	TenantId     string `gorm:"primaryKey;size:128"`
	DeviceId     uint   `gorm:"primaryKey;autoIncrement:false;index:idx_edge_rule_reports_device"`
	ReportedAt   time.Time
	PublishedAt  time.Time
	Replacement  uint
	Installation string
	Epoch        string
	Semantics    int
	Outcome      *string
}

func (edgeRuleSnapshot) TableName() string { return "edge_rule_reports" }

func NewEdgeRulesSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270710000101",
		Migrate: func(tx *gorm.DB) error {
			if err := tx.AutoMigrate(&edgeRuleSnapshot{}); err != nil {
				return err
			}
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			return addForeignKeyIfAbsent(tx, "edge_rule_reports", "fk_edge_rule_reports_device",
				`ALTER TABLE "device-management"."edge_rule_reports" ADD CONSTRAINT fk_edge_rule_reports_device `+
					`FOREIGN KEY (device_id) REFERENCES "device-management"."devices"(id) ON DELETE CASCADE NOT VALID;`)
		},
		Rollback: func(tx *gorm.DB) error { return dropTables(tx, []string{"edge_rule_reports"}) },
	}
}
