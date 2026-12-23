// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/transport"
	"gorm.io/gorm"
)

type CommandDispatchAttempt struct {
	TenantId          string `gorm:"primaryKey;size:128"`
	CommandID         uint   `gorm:"primaryKey;autoIncrement:false"`
	DispatchNonce     string `gorm:"primaryKey"`
	Route, Provenance string
	RecoveryOnly      bool
}

func (CommandDispatchAttempt) AuditExempt() bool { return true }

type lwmBrokerKey struct{}

// WithLwM2MBroker records the routing decision independently of optional wire headers.
func WithLwM2MBroker(ctx context.Context) context.Context {
	return context.WithValue(ctx, lwmBrokerKey{}, true)
}

func lwmAdapter(ctx context.Context) bool {
	c, ok := auth.ClaimsFromContext(ctx)
	return ok && c.TokenType == auth.TokenTypeService && c.Subject == siteWorkload(handoff.SiteLwM2MWake)
}

// A live confirmer can carry forward a broker decision, never supply a
// missing one. Keep the original row as history across nonce rotation.
func (c dispatchCapture) recordAttempt(tx *gorm.DB, cmd *Command, nonce string) error {
	if c.previous != "" {
		var prior CommandDispatchAttempt
		read := tx.Select("route").Where("tenant_id = ? AND command_id = ? AND dispatch_nonce = ?", cmd.TenantId, cmd.ID, c.previous).Limit(1).Find(&prior)
		if read.Error != nil || prior.Route != string(transport.LwM2M) {
			return read.Error
		}
	}
	return tx.Create(&CommandDispatchAttempt{TenantId: cmd.TenantId, CommandID: cmd.ID,
		DispatchNonce: nonce, Route: string(transport.LwM2M), Provenance: c.provenance}).Error
}

const currentAttempt = "SELECT 1 FROM command_dispatch_attempts a WHERE a.tenant_id = commands.tenant_id AND a.command_id = commands.id AND a.dispatch_nonce = commands.dispatch_nonce"
const recoverable = "EXISTS (" + currentAttempt + " AND a.route = 'lwm2m')"

// A waiting UPDATE can see a newer command than its subqueries. Refuse
// a nonce from outside the snapshot, whose restriction could be invisible.
const unrestricted = "(commands.dispatch_nonce IS NULL OR (commands.dispatch_nonce = " +
	"(SELECT s.dispatch_nonce FROM commands s WHERE s.tenant_id = commands.tenant_id AND s.id = commands.id) " +
	"AND NOT EXISTS (" + currentAttempt + " AND a.recovery_only)))"

func wakeBacklog(q *gorm.DB) *gorm.DB {
	if lwmAdapter(q.Statement.Context) {
		return q
	}
	return q.Where(gorm.Expr(unrestricted))
}

// ParkStranded retires only the scanned attempt. Lock the command before
// changing its restriction so a losing park cannot affect a later claim.
func (api *Api) ParkStranded(ctx context.Context, cmd *Command) (CommandStatus, bool, error) {
	nonce := cmd.DispatchNonce.String
	where := "id = ? AND dispatch_nonce = ? AND delivered_time IS NULL AND " + recoverable
	args := []any{cmd.ID, nonce}
	live, values := liveWhere(time.Now())
	claim := api.releasableClaim(ctx, where, args).Where(live, values...).Where("NOT EXISTS (?)", api.deletedCovers(ctx))
	var parked bool
	err := claim.Transaction(func(tx *gorm.DB) error {
		res := tx.Updates(map[string]any{"status": CommandParked.String(), "sent_time": sql.NullTime{}})
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		pin := tx.Session(&gorm.Session{NewDB: true}).Model(&CommandDispatchAttempt{}).
			Where("tenant_id = ? AND command_id = ? AND dispatch_nonce = ?", cmd.TenantId, cmd.ID, nonce).Update("recovery_only", true)
		if pin.Error == nil && pin.RowsAffected != 1 {
			return errors.New("missing dispatch attempt during recovery")
		}
		parked = pin.Error == nil
		return pin.Error
	})
	if err != nil {
		return "", false, err
	}
	if parked {
		return CommandParked, true, nil
	}
	stopped, err := api.stopCancelledBatchCommand(ctx, where, args)
	if stopped {
		return CommandCancelled, true, nil
	}
	return "", false, err
}

// deleteDispatchAttempts removes the attempts of hard-deleted commands. It is
// called from Command.AfterDelete, which runs in the command delete transaction.
// A predicate delete has no model IDs, so retain every row with a surviving parent.
func (cmd *Command) deleteDispatchAttempts(tx *gorm.DB) error {
	if !tx.Statement.Unscoped {
		return nil
	}
	q := tx.Where("NOT EXISTS (SELECT 1 FROM commands c WHERE c.tenant_id = command_dispatch_attempts.tenant_id AND c.id = command_dispatch_attempts.command_id)")
	if cmd.ID != 0 {
		q = q.Where("command_id = ?", cmd.ID)
	}
	return q.Delete(&CommandDispatchAttempt{}).Error
}
