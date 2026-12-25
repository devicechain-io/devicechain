// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/devicechain-io/dc-microservice/core"
)

// CommandGatewayDispatch is the current dispatch of a command that went through a gateway. It is
// replaced by the command's next claim and removed with the command.
type CommandGatewayDispatch struct {
	TenantId      string `gorm:"primaryKey;size:128"`
	CommandID     uint   `gorm:"primaryKey;autoIncrement:false"`
	DispatchNonce string
	Gateway       string
	// Repeats counts how often this dispatch was sent again, and RepeatAt is when it is due
	// next, null when it is not repeated any more.
	Repeats  int
	RepeatAt *time.Time
	// FirstSentAt is when an earlier dispatch may have reached the gateway although its publish
	// was not confirmed. Null otherwise: a command's own sent_time says it then.
	FirstSentAt *time.Time
}

func (CommandGatewayDispatch) AuditExempt() bool { return true }

// GatewayRepeatAfter is how long an answer is waited for before the same dispatch is sent to the
// gateway again. The broker hands a command to a connected gateway once and keeps no copy.
const GatewayRepeatAfter = 2 * time.Minute

type gatewayDispatchKey struct{}

// WithGatewayDispatch marks a claim as one sent through gateway. To claims enforcement it is a
// legacy route: a gateway keeps a command and delivers it later, which no reservation covers, so
// a tenant that enforces claims refuses it and a tenant that used it cannot start enforcing.
func WithGatewayDispatch(ctx context.Context, gateway string) context.Context {
	return context.WithValue(withLegacyRoute(ctx, RouteMarkCommandSent), gatewayDispatchKey{}, gateway)
}

func gatewayDispatchOf(ctx context.Context) string {
	gateway, _ := ctx.Value(gatewayDispatchKey{}).(string)
	return gateway
}

// recordGatewayDispatch runs in the winning claim's transaction.
func recordGatewayDispatch(tx *gorm.DB, gateway string, id uint, nonce string) error {
	tenant, ok := core.TenantFromContext(tx.Statement.Context)
	if !ok {
		return core.ErrNoTenant
	}
	due := time.Now().Add(GatewayRepeatAfter)
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "command_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"dispatch_nonce", "gateway", "repeats", "repeat_at"}),
	}).Create(&CommandGatewayDispatch{TenantId: tenant, CommandID: id, DispatchNonce: nonce, Gateway: gateway, RepeatAt: &due}).Error
}

// GatewayPublishUncertain records that a dispatch may have reached its gateway although its
// publish failed. Call it before the claim is released: the next dispatch then tells the gateway
// since when it may already hold the command.
func (api *Api) GatewayPublishUncertain(ctx context.Context, id uint, nonce string) error {
	return api.RDB.DB(ctx).Model(&CommandGatewayDispatch{}).
		Where("command_id = ? AND dispatch_nonce = ? AND first_sent_at IS NULL", id, nonce).
		Update("first_sent_at", time.Now()).Error
}

// GatewayFirstSent is when an earlier dispatch of the command may have reached a gateway.
func (api *Api) GatewayFirstSent(ctx context.Context, id uint) (sql.NullTime, error) {
	var rows []CommandGatewayDispatch
	if err := api.RDB.DB(ctx).Where("command_id = ? AND first_sent_at IS NOT NULL", id).Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return sql.NullTime{}, err
	}
	return sql.NullTime{Time: *rows[0].FirstSentAt, Valid: true}, nil
}

// deleteGatewayDispatches removes the gateway dispatches of hard-deleted commands, as
// deleteDispatchAttempts does its attempts.
func (cmd *Command) deleteGatewayDispatches(tx *gorm.DB) error {
	if !tx.Statement.Unscoped {
		return nil
	}
	q := tx.Where("NOT EXISTS (SELECT 1 FROM commands c WHERE c.tenant_id = command_gateway_dispatches.tenant_id AND c.id = command_gateway_dispatches.command_id)")
	if cmd.ID != 0 {
		q = q.Where("command_id = ?", cmd.ID)
	}
	return q.Delete(&CommandGatewayDispatch{}).Error
}

// ErrNotTheCommandsGateway refuses an answer from a gateway the command was not sent through. The
// broker confines a gateway to its own subjects, not to its own devices.
var ErrNotTheCommandsGateway = errors.New("the gateway did not carry this command")

// MarkGatewayResponse records the answer a gateway sent for the device child, as MarkResponse
// records a device's own.
func (api *Api) MarkGatewayResponse(ctx context.Context, gateway, commandToken, child, dispatchNonce string,
	success bool, reach Reach, payload, errMsg *string) (*Command, error) {
	found, err := api.CommandsByToken(ctx, []string{commandToken})
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	var carried int64
	if err := api.RDB.DB(ctx).Model(&CommandGatewayDispatch{}).
		Where("command_id = ? AND gateway = ?", found[0].ID, gateway).Count(&carried).Error; err != nil {
		return nil, err
	}
	if carried == 0 {
		return nil, fmt.Errorf("%w: %q answered %q", ErrNotTheCommandsGateway, gateway, commandToken)
	}
	return api.markResponse(ctx, api.RDB.DB(ctx), found[0], commandToken, child, dispatchNonce, success, reach, payload, errMsg)
}

const (
	// gatewayQuickRepeats is how often a dispatch is repeated at GatewayRepeatAfter before the
	// interval grows to gatewaySlowRepeat, at which it stays until the command ends.
	gatewayQuickRepeats = 5
	gatewaySlowRepeat   = time.Hour
)

// GatewayRepeat is one dispatch to send to its gateway again.
type GatewayRepeat struct {
	Command *Command
	Gateway string
	// FirstSentAt is since when the gateway may hold the command.
	FirstSentAt sql.NullTime
}

// DueGatewayRepeats lists the dispatches whose answer is overdue, the longest overdue first.
func (api *Api) DueGatewayRepeats(ctx context.Context, now time.Time, limit int) ([]CommandGatewayDispatch, error) {
	due := make([]CommandGatewayDispatch, 0)
	err := api.RDB.DB(ctx).Where("repeat_at IS NOT NULL AND repeat_at <= ?", now).
		Order("repeat_at, tenant_id, command_id").Limit(limit).Find(&due).Error
	return due, err
}

// ClaimGatewayRepeat takes one overdue dispatch for sending again, and moves its next repeat on.
// It answers nil when there is nothing to send: the command has ended or was dispatched again
// (the repeats stop), it may not start right now (they wait), or another replica has it.
func (api *Api) ClaimGatewayRepeat(ctx context.Context, d CommandGatewayDispatch, now time.Time) (*GatewayRepeat, error) {
	sent := func(q *gorm.DB) *gorm.DB {
		live, args := liveWhere(now)
		return q.Where("id = ? AND status = ? AND dispatch_nonce = ?", d.CommandID, CommandSent.String(), d.DispatchNonce).
			Where(live, args...).Where("NOT EXISTS (?)", api.deletedCovers(ctx))
	}
	var current []Command
	if err := sent(api.RDB.DB(ctx)).Limit(1).Find(&current).Error; err != nil {
		return nil, err
	}
	if len(current) == 0 {
		return nil, api.RescheduleGatewayRepeat(ctx, d, d.Repeats, nil)
	}
	wait := GatewayRepeatAfter
	if d.Repeats+1 >= gatewayQuickRepeats {
		wait = gatewaySlowRepeat
	}
	next, soon := now.Add(wait), now.Add(GatewayRepeatAfter)
	var ready []uint
	if err := api.eligibleNow(sent(api.RDB.DB(ctx).Model(&Command{}))).Scopes(api.agentDispatchScope(ctx)).Pluck("id", &ready).Error; err != nil {
		return nil, err
	}
	if len(ready) == 0 {
		return nil, api.RescheduleGatewayRepeat(ctx, d, d.Repeats, &soon)
	}
	res := api.gatewayDispatchRow(ctx, d).Where("repeat_at <= ?", now).
		Updates(map[string]any{"repeats": d.Repeats + 1, "repeat_at": next})
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, res.Error
	}
	first := current[0].SentTime
	if d.FirstSentAt != nil {
		first = sql.NullTime{Time: *d.FirstSentAt, Valid: true}
	}
	return &GatewayRepeat{Command: &current[0], Gateway: d.Gateway, FirstSentAt: first}, nil
}

// RescheduleGatewayRepeat sets when a dispatch is repeated next, nil for never, and how many
// repeats it has had. A repeat no gateway took is not counted.
func (api *Api) RescheduleGatewayRepeat(ctx context.Context, d CommandGatewayDispatch, repeats int, at *time.Time) error {
	return api.gatewayDispatchRow(ctx, d).Updates(map[string]any{"repeats": repeats, "repeat_at": at}).Error
}

func (api *Api) gatewayDispatchRow(ctx context.Context, d CommandGatewayDispatch) *gorm.DB {
	return api.RDB.DB(ctx).Model(&CommandGatewayDispatch{}).
		Where("command_id = ? AND dispatch_nonce = ?", d.CommandID, d.DispatchNonce)
}
