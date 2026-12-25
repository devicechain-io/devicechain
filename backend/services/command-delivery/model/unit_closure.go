// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"slices"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ReplacementCommandOwner supplies the command store's side of DM's replacement
// exchange. The gate and terminal writes commit together.
func (api *Api) ReplacementCommandOwner() unitswap.Owner {
	return unitswap.Owner{Store: api.RDB, CloseWork: func(tx *gorm.DB, b unitswap.Binding) error {
		return closeReplacedCommands(tx, b, "")
	}}
}

// closeReplacedCommands also closes the commands of token that were stored without a device ID, when
// a token is given.
func closeReplacedCommands(tx *gorm.DB, b unitswap.Binding, token string) error {
	newer := tx.Model(&CommandUnit{}).Select("1").
		Where("command_units.tenant_id = commands.tenant_id AND command_units.command_id = commands.id").
		Where("command_units.unit_generation > ?", b.Expected)
	var after uint
	for {
		var rows []Command
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "status", "dispatch_nonce", "dispatch_failures", "delivery_attempts", "sent_time", "delivered_time", "scope_anchors").
			Where("id > ? AND status IN ?", after, nonTerminalStatuses).
			Where("device_incarnation = ? OR device_incarnation IS NULL AND ? <> '' AND device_token = ?", b.DeviceID, token, token).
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

// settleReplacement lists the sends of the closed unit that have not ended, from every pod. Under
// enforcement each send has a reservation, committed with its claim, so the ledger is complete. The
// dispatch gate serializes this read with reservations: one that committed first is listed, and a
// later one meets the unit's closure (replacementBlocksSend). A row without a device ID counts
// against every unit.
func (api *Api) settleReplacement(ctx context.Context, in unitswap.Request) (unitswap.Settled, error) {
	b := in.Binding
	out := unitswap.Settled{Binding: b, Epoch: in.Epoch, Revision: in.Revision}
	if err := b.Validate(ctx); err != nil {
		return out, err
	}
	lock := api.lockUnenforced
	if in.Epoch != 0 {
		store := &DispatchStore{API: api}
		gate, err := store.BrokerBinding(ctx)
		if err != nil {
			return out, err
		}
		if gate.Activation != (control.PolicyStamp{Tenant: b.Tenant, Epoch: in.Epoch, Revision: in.Revision}) {
			return out, unitswap.ErrBlocked
		}
		lock = func(tx *gorm.DB) error {
			_, err := store.lockGate(tx, gate)
			return err
		}
	}
	db := api.RDB.DB(ctx)
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := lock(tx); err != nil {
			return err
		}
		var closed int64
		if err := tx.Model(&unitswap.Gate{}).Where("tenant_id = ? AND device_id = ? AND operation = ? AND expected = ? AND generation = ?",
			b.Tenant, b.DeviceID, b.Operation, b.Expected, b.Next).
			Where("closed_at IS NOT NULL AND released_at IS NULL").Count(&closed).Error; err != nil {
			return err
		}
		if closed != 1 {
			return unitswap.ErrBlocked
		}
		if in.Epoch == 0 {
			// Nothing else pins such a command to a unit here: under enforcement its reservation does.
			// This waits for a claim that holds one, so the claim's row is in the list below.
			if err := closeReplacedCommands(tx, b, in.DeviceToken); err != nil {
				return err
			}
		}
		var rows []dispatchReservation
		if err := unresolved(tx, b.Tenant).Select("device", "attempt").Find(&rows).Error; err != nil {
			return err
		}
		out.Open, out.Pods = 0, nil
		for _, row := range rows {
			id := row.Attempt.DeviceID
			if id == uint64(b.DeviceID) || id == 0 && (in.Epoch != 0 || row.Device == in.DeviceToken) {
				out.Open++
				out.Pods = append(out.Pods, row.Attempt.Holder.PodUID)
			}
		}
		slices.Sort(out.Pods)
		out.Pods = slices.Compact(out.Pods)
		return nil
	}, api.activationTx(db)...)
	return out, err
}

// lockUnenforced holds the owner fence, so that the tenant cannot begin to enforce claims before the
// caller commits. Its broker sends leave a row as well, but only for the device token.
func (api *Api) lockUnenforced(tx *gorm.DB) error {
	if !api.checksControl() {
		return errControlDeferred
	}
	active, err := api.readCommandActivation(tx, false)
	if err == nil && active.Verified {
		err = unitswap.ErrBlocked
	}
	return err
}

// unitClosedToCommand matches a command whose device is being replaced, or was replaced after the
// command was made. A claim without a reservation has no other check of it.
const unitClosedToCommand = `EXISTS (SELECT 1 FROM unit_admission_gates g
 WHERE g.tenant_id = commands.tenant_id AND g.device_id = commands.device_incarnation
 AND (g.closed_at IS NOT NULL AND g.released_at IS NULL OR g.generation > COALESCE((SELECT u.unit_generation
  FROM command_units u WHERE u.tenant_id = commands.tenant_id AND u.command_id = commands.id), 0)))`

// responseOnTerminal preserves ordinary terminal replay semantics while
// refusing answers to work closed by replacement.
func (api *Api) responseOnTerminal(ctx context.Context, cmd *Command) (*Command, error) {
	if api.Replacement != nil && CommandStatus(cmd.Status).Terminal() {
		var unit CommandUnit
		// A command without a row, or without a generation, belongs to the original unit.
		err := api.RDB.DB(ctx).Where("command_id = ?", cmd.ID).Limit(1).Find(&unit).Error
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
