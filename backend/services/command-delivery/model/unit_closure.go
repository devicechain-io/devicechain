// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ReplacementCommandOwner supplies the command store's side of DM's replacement
// exchange. The gate and terminal writes commit together.
func (api *Api) ReplacementCommandOwner() unitswap.Owner {
	return unitswap.Owner{Store: api.RDB, CloseWork: closeReplacedCommands}
}

func closeReplacedCommands(tx *gorm.DB, b unitswap.Binding) error {
	newer := tx.Model(&CommandUnit{}).Select("1").
		Where("command_units.tenant_id = commands.tenant_id AND command_units.command_id = commands.id").
		Where("command_units.unit_generation > ?", b.Expected)
	var after uint
	for {
		var rows []Command
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "status", "dispatch_nonce", "dispatch_failures", "delivery_attempts", "sent_time", "delivered_time", "scope_anchors").
			Where("id > ? AND device_incarnation = ? AND status IN ?", after, b.DeviceID, nonTerminalStatuses).
			Where("NOT EXISTS (?)", newer).Order("id").Limit(rdb.MaxLookupKeys).Find(&rows).Error
		if err != nil || len(rows) == 0 {
			return err
		}
		byOutcome := make(map[CommandOutcome][]uint, 2)
		units := make([]CommandUnit, 0, len(rows))
		for _, cmd := range rows {
			// A failed publish can return a command to the queue with its nonce
			// still live. A cleared send time alone is insufficient evidence.
			outcome := OutcomeUnknown
			if cmd.Status != CommandSent.String() && !cmd.DispatchNonce.Valid &&
				!cmd.SentTime.Valid && !cmd.DeliveredTime.Valid &&
				cmd.DispatchFailures == 0 && cmd.DeliveryAttempts.Int32 == 0 {
				outcome = OutcomeNotDelivered
			}
			byOutcome[outcome] = append(byOutcome[outcome], cmd.ID)
			units = append(units, CommandUnit{TenantId: b.Tenant, CommandID: cmd.ID,
				ScopeAnchors: cmd.ScopeAnchors, ClosureReason: sql.NullString{String: string(RejectDeviceReplaced), Valid: true},
				ClosingOperation: sql.NullString{String: b.Operation, Valid: true}})
		}
		for _, outcome := range []CommandOutcome{OutcomeNotDelivered, OutcomeUnknown} {
			ids := byOutcome[outcome]
			if len(ids) == 0 {
				continue
			}
			write := tx.Model(&Command{}).Where("id IN ?", ids).
				Updates(terminalUpdate(CommandFailed, outcome, map[string]any{
					"error": string(RejectDeviceReplaced) + ": the command was closed during physical replacement",
				}))
			if write.Error != nil {
				return write.Error
			}
			if write.RowsAffected != int64(len(ids)) {
				return unitswap.ErrBlocked
			}
		}
		// Legacy work with a pinned device ID can be closed even when its
		// physical generation was never known. Keep that generation NULL.
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "command_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"closure_reason", "closing_operation"}),
		}).Create(&units).Error; err != nil {
			return err
		}
		after = rows[len(rows)-1].ID
	}
}

// replacementBlocksSend also fences legacy work whose device was pinned by
// the reservation but absent from the command when replacement closed work.
func replacementBlocksSend(tx *gorm.DB, device uint64, c Command) *gorm.DB {
	db := tx.WithContext(tenantWideReadContext(tx.Statement.Context))
	generation := db.Model(&CommandUnit{}).Select("unit_generation").
		Where("tenant_id = ? AND command_id = ?", c.TenantId, c.ID)
	return db.Model(&unitswap.Gate{}).Select("1").
		Where("tenant_id = ? AND device_id = ?", c.TenantId, device).
		Where("(generation > COALESCE((?), 0) OR (closed_at IS NOT NULL AND released_at IS NULL))", generation)
}

// DrainReplacementPublisher checks both ordinary and reserved broker handoffs
// from this boot after closure commits. The coordinator obtains proof for every
// publisher and clears broker sessions before releasing the incoming unit.
func (api *Api) DrainReplacementPublisher(ctx context.Context, b unitswap.Binding, bootID string) error {
	if err := b.Validate(ctx); err != nil {
		return err
	}
	s := api.shadow
	if s == nil || bootID == "" || s.boot.BootID != bootID {
		return unitswap.ErrUnavailable
	}
	check := func() error {
		var gate unitswap.Gate
		return api.RDB.DB(ctx).Where("tenant_id = ? AND device_id = ? AND operation = ? AND expected = ? AND generation = ?",
			b.Tenant, b.DeviceID, b.Operation, b.Expected, b.Next).
			Where("closed_at IS NOT NULL AND released_at IS NULL").Take(&gate).Error
	}
	if err := check(); err != nil {
		return err
	}
	if err := s.drained(ctx, s.count(b.Tenant)); err != nil {
		return err
	}
	return check()
}

// responseOnTerminal preserves ordinary terminal replay semantics while
// refusing answers to work closed by replacement.
func (api *Api) responseOnTerminal(ctx context.Context, cmd *Command) (*Command, error) {
	if api.Replacement != nil && CommandStatus(cmd.Status).Terminal() {
		var unit CommandUnit
		err := api.RDB.DB(ctx).Where("command_id = ? AND closing_operation IS NOT NULL", cmd.ID).Limit(1).Find(&unit).Error
		if err != nil {
			return nil, err
		}
		if unit.ClosingOperation.Valid {
			return nil, ErrCommandNotAnswerable
		}
		if cmd.DeviceIncarnation.Valid {
			// Previously finished commands retain their original outcomes and
			// companion rows. The gate still retires their reply authority.
			var gate unitswap.Gate
			err = api.RDB.DB(ctx).Where("tenant_id = ? AND device_id = ?", cmd.TenantId, cmd.DeviceIncarnation.Int64).
				Limit(1).Find(&gate).Error
			if err != nil {
				return nil, err
			}
			generation := uint(unit.UnitGeneration.Int64)
			if gate.Generation > generation ||
				gate.ClosedAt != nil && gate.ReleasedAt == nil && gate.Generation == generation {
				return nil, ErrCommandNotAnswerable
			}
		}
	}
	return cmd, nil
}
