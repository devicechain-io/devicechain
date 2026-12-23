// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// CommandUnit binds a command to its physical unit. A missing row or
// NULL generation means unknown. Only explicit zero
// proves the original unit. Never infer a binding from a reused token.
type CommandUnit struct {
	TenantId                        string        `gorm:"primaryKey;size:128"`
	CommandID                       uint          `gorm:"primaryKey;autoIncrement:false"`
	UnitGeneration                  sql.NullInt64 `gorm:"<-:create"`
	ClosureReason, ClosingOperation sql.NullString
	ScopeAnchors                    rdb.Anchors `gorm:"type:text[]"`
}

func (CommandUnit) ScopedBy() rdb.ScopeRule {
	return rdb.AnchorColumn("scope_anchors", rdb.AllowScopedCreate)
}

// AfterDelete covers GORM deletes, including bulk deletes without a model
// ID. The separate SQL tenant purge deletes both tables by tenant_id.
func (c *Command) AfterDelete(tx *gorm.DB) error {
	if c.ID != 0 {
		tx = tx.Where("command_id = ?", c.ID)
	}
	return tx.Where(`NOT EXISTS (SELECT 1 FROM commands c WHERE c.tenant_id = command_units.tenant_id
  AND c.id = command_units.command_id AND c.deleted_at IS NULL)`).Delete(&CommandUnit{}).Error
}

// Bind only inserted commands, in the transaction still holding their gates.
func (api *Api) bindCommandUnits(tx *gorm.DB, targets []enqueueTarget) error {
	if api.Replacement == nil || len(targets) == 0 {
		return nil
	}
	rows := make([]CommandUnit, 0, len(targets))
	for _, target := range targets {
		rows = append(rows, CommandUnit{
			TenantId: target.unit.Tenant, CommandID: target.ID, ScopeAnchors: target.ScopeAnchors,
			UnitGeneration: sql.NullInt64{Int64: int64(target.unit.Generation), Valid: true},
		})
	}
	return rdb.CreateChunked(tx, &rows).Error
}
