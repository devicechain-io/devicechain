// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/devicechain-io/dc-microservice/core"
)

// CommandGatewayDispatch is the current dispatch of a command that went through a gateway. The
// claim writes it before anything is sent. It is replaced by the command's next claim and removed
// with the command.
type CommandGatewayDispatch struct {
	TenantId      string `gorm:"primaryKey;size:128"`
	CommandID     uint   `gorm:"primaryKey;autoIncrement:false"`
	DispatchNonce string
	Gateway       string
	// StoreId is the one agent store this dispatch is for, and DeviceId the device's identity.
	StoreId     string
	DeviceId    uint64
	FirstSentAt time.Time
	// Repeats counts how often this dispatch was claimed to be sent again, and RepeatAt is when it is due
	// next: null until its first publish returned, and again when it is not repeated any more.
	Repeats  int
	RepeatAt *time.Time
}

func (CommandGatewayDispatch) AuditExempt() bool { return true }

type gatewayDispatchKey struct{}

// GatewayDispatch is where a claim is sent: a gateway, its agent's store, and the device's identity.
type GatewayDispatch struct {
	Token, StoreID string
	DeviceID       uint64
}

// WithGatewayDispatch marks a claim as one sent through a gateway. To claims enforcement it is a
// legacy route: a gateway keeps a command and delivers it later, which no reservation covers, so
// a tenant that enforces claims refuses it and a tenant that used it cannot start enforcing.
func WithGatewayDispatch(ctx context.Context, to GatewayDispatch) context.Context {
	return context.WithValue(withLegacyRoute(ctx, RouteMarkCommandSent), gatewayDispatchKey{}, to)
}

func gatewayDispatchOf(ctx context.Context) GatewayDispatch {
	to, _ := ctx.Value(gatewayDispatchKey{}).(GatewayDispatch)
	return to
}

// recordGatewayDispatch runs in the winning claim's transaction. The dispatch is not repeatable yet, so
// nothing else can send it while its first publish may still turn out to have reached nobody.
func recordGatewayDispatch(tx *gorm.DB, to GatewayDispatch, id uint, nonce string) error {
	tenant, ok := core.TenantFromContext(tx.Statement.Context)
	if !ok {
		return core.ErrNoTenant
	}
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}, {Name: "command_id"}}, UpdateAll: true,
	}).Create(&CommandGatewayDispatch{TenantId: tenant, CommandID: id, DispatchNonce: nonce,
		Gateway: to.Token, StoreId: to.StoreID, DeviceId: to.DeviceID, FirstSentAt: time.Now()}).Error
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
