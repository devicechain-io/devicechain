// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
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
	// GatewayId is that gateway's device identity: a token used again names another gateway.
	GatewayId uint64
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

// gatewayDispatch is the gateway a claim is sent through; the zero value is none.
type gatewayDispatch struct {
	token string
	id    uint64
}

// WithGatewayDispatch marks a claim as one sent through gateway. To claims enforcement it is a
// legacy route: a gateway keeps a command and delivers it later, which no reservation covers, so
// a tenant that enforces claims refuses it and a tenant that used it cannot start enforcing.
func WithGatewayDispatch(ctx context.Context, gateway string, id uint64) context.Context {
	return context.WithValue(withLegacyRoute(ctx, RouteMarkCommandSent), gatewayDispatchKey{}, gatewayDispatch{gateway, id})
}

func gatewayDispatchOf(ctx context.Context) gatewayDispatch {
	gateway, _ := ctx.Value(gatewayDispatchKey{}).(gatewayDispatch)
	return gateway
}

// recordGatewayDispatch runs in the winning claim's transaction.
func recordGatewayDispatch(tx *gorm.DB, gateway gatewayDispatch, id uint, nonce string) error {
	tenant, ok := core.TenantFromContext(tx.Statement.Context)
	if !ok {
		return core.ErrNoTenant
	}
	due := time.Now().Add(GatewayRepeatAfter)
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "command_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"dispatch_nonce", "gateway", "gateway_id", "repeats", "repeat_at"}),
	}).Create(&CommandGatewayDispatch{TenantId: tenant, CommandID: id, DispatchNonce: nonce, Gateway: gateway.token, GatewayId: gateway.id, RepeatAt: &due}).Error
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
	Dispatch CommandGatewayDispatch
	Command  *Command
	// FirstSentAt is since when the gateway may hold the command.
	FirstSentAt sql.NullTime
}

// DueGatewayRepeats lists dispatches whose answer is overdue, at most perTenant of one tenant and
// limit in all. Tenants take turns, so one tenant's backlog cannot keep another's waiting.
func (api *Api) DueGatewayRepeats(ctx context.Context, now time.Time, perTenant, limit int) ([]CommandGatewayDispatch, error) {
	due := make([]CommandGatewayDispatch, 0)
	ranked := api.RDB.DB(ctx).Model(&CommandGatewayDispatch{}).
		Select("*, ROW_NUMBER() OVER (PARTITION BY tenant_id ORDER BY repeat_at, command_id) AS turn").
		Where("repeat_at IS NOT NULL AND repeat_at <= ?", now)
	err := api.RDB.DB(ctx).Table("(?) AS ranked", ranked).Where("turn <= ?", perTenant).
		Order("turn, repeat_at, tenant_id").Limit(limit).Find(&due).Error
	return due, err
}

// repeatable selects the commands whose dispatch may be sent again: still sent, not expired, of a
// device that was not deleted.
func (api *Api) repeatable(ctx context.Context, now time.Time) *gorm.DB {
	live, args := liveWhere(now)
	return api.RDB.DB(ctx).Model(&Command{}).Where("status = ?", CommandSent.String()).
		Where(live, args...).Where("NOT EXISTS (?)", api.deletedCovers(ctx))
}

// startable narrows repeatable to the commands that may start right now.
func (api *Api) startable(ctx context.Context, q *gorm.DB) *gorm.DB {
	return api.withAgentDispatchFence(ctx, api.eligibleNow(q))
}

// ReadyGatewayRepeats answers which of one tenant's overdue dispatches may be sent again. The
// others are settled here: a command that ended or was dispatched again is not repeated any more,
// and one that may not start right now waits. There are at most rdb.MaxLookupKeys.
func (api *Api) ReadyGatewayRepeats(ctx context.Context, due []CommandGatewayDispatch, now time.Time) ([]GatewayRepeat, error) {
	ids := make([]uint, len(due))
	for i := range due {
		ids[i] = due[i].CommandID
	}
	var sent []Command
	if err := api.repeatable(ctx, now).Where("id IN ?", ids).Find(&sent).Error; err != nil {
		return nil, err
	}
	var startable []uint
	if err := api.startable(ctx, api.repeatable(ctx, now)).Where("id IN ?", ids).Pluck("id", &startable).Error; err != nil {
		return nil, err
	}
	commands := make(map[uint]*Command, len(sent))
	for i := range sent {
		commands[sent[i].ID] = &sent[i]
	}
	var ready []GatewayRepeat
	var ended, waiting []CommandGatewayDispatch
	for _, d := range due {
		cmd := commands[d.CommandID]
		switch {
		case cmd == nil || cmd.DispatchNonce.String != d.DispatchNonce:
			ended = append(ended, d)
		case !slices.Contains(startable, d.CommandID):
			waiting = append(waiting, d)
		default:
			first := cmd.SentTime
			if d.FirstSentAt != nil {
				first = sql.NullTime{Time: *d.FirstSentAt, Valid: true}
			}
			ready = append(ready, GatewayRepeat{Dispatch: d, Command: cmd, FirstSentAt: first})
		}
	}
	if err := api.RescheduleGatewayRepeats(ctx, ended, nil); err != nil {
		return nil, err
	}
	soon := now.Add(GatewayRepeatAfter)
	return ready, api.RescheduleGatewayRepeats(ctx, waiting, &soon)
}

// ClaimGatewayRepeat takes one overdue dispatch for sending again and moves its next repeat on.
// Whether the command may still be sent is decided again by the same statement. False means that
// another replica has it, or that it may not be sent any more.
func (api *Api) ClaimGatewayRepeat(ctx context.Context, d CommandGatewayDispatch, now time.Time) (bool, error) {
	wait := GatewayRepeatAfter
	if d.Repeats+1 >= gatewayQuickRepeats {
		wait = gatewaySlowRepeat
	}
	res := api.gatewayDispatchRows(ctx, d).Where("repeat_at <= ?", now).
		Where("EXISTS (?)", api.startable(ctx, api.repeatable(ctx, now)).Select("1").
			Where("id = ? AND dispatch_nonce = ?", d.CommandID, d.DispatchNonce)).
		Updates(map[string]any{"repeats": d.Repeats + 1, "repeat_at": now.Add(wait)})
	return res.RowsAffected == 1, res.Error
}

// ReturnGatewayRepeat gives back a claimed repeat that no gateway took: it is not counted.
func (api *Api) ReturnGatewayRepeat(ctx context.Context, d CommandGatewayDispatch, at time.Time) error {
	return api.gatewayDispatchRows(ctx, d).Updates(map[string]any{"repeats": d.Repeats, "repeat_at": at}).Error
}

// RescheduleGatewayRepeats sets when dispatches of one tenant are repeated next, nil for never.
func (api *Api) RescheduleGatewayRepeats(ctx context.Context, ds []CommandGatewayDispatch, at *time.Time) error {
	if len(ds) == 0 {
		return nil
	}
	return api.gatewayDispatchRows(ctx, ds...).Update("repeat_at", at).Error
}

// gatewayDispatchRows selects dispatches that are still the current ones of their commands.
func (api *Api) gatewayDispatchRows(ctx context.Context, ds ...CommandGatewayDispatch) *gorm.DB {
	ids, nonces := make([]uint, len(ds)), make([]string, len(ds))
	for i := range ds {
		ids[i], nonces[i] = ds[i].CommandID, ds[i].DispatchNonce
	}
	return api.RDB.DB(ctx).Model(&CommandGatewayDispatch{}).Where("command_id IN ? AND dispatch_nonce IN ?", ids, nonces)
}
