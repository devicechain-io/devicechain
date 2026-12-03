// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const TokenQuarantinedCode = "TOKEN_QUARANTINED"

type TokenQuarantinedError struct {
	Token       string
	AvailableAt time.Time
	Draining    bool
}

func (e *TokenQuarantinedError) Error() string {
	switch {
	case e.Draining:
		return fmt.Sprintf("device token %q is quarantined, waiting for queued messages to drain", e.Token)
	case !e.AvailableAt.IsZero():
		return fmt.Sprintf("device token %q is quarantined until %s", e.Token, e.AvailableAt.UTC().Format(time.RFC3339Nano))
	default:
		return fmt.Sprintf("device token %q is quarantined, waiting for broker retention to be verified", e.Token)
	}
}

func (e *TokenQuarantinedError) Extensions() map[string]any {
	result := map[string]any{"code": TokenQuarantinedCode, "draining": e.Draining}
	if !e.AvailableAt.IsZero() {
		result["availableAt"] = e.AvailableAt.UTC().Format(time.RFC3339Nano)
	}
	return result
}

type TokenDrainBarrier struct {
	Sequence int64
	Epoch    time.Time
}

// TokenQuarantineBroker supplies live retention and evidence from the MQTT store leader.
type TokenQuarantineBroker interface {
	StrictMQTT() bool
	CaptureBarrier(context.Context) (TokenDrainBarrier, error)
	BarrierDrained(context.Context, string, string, TokenDrainBarrier) (bool, error)
	DownstreamWindow(context.Context, string) (time.Duration, error)
}

type DeviceTokenTombstone struct {
	TenantId            string    `gorm:"primaryKey;size:128;not null"`
	Token               string    `gorm:"primaryKey;size:128;not null"`
	DeletedAt           time.Time `gorm:"not null"`
	StrictMQTT          bool      `gorm:"not null"`
	BarrierSequence     *int64
	BarrierEpoch        *time.Time
	AwaitingSessionEnd  bool `gorm:"not null"`
	DrainedAt           *time.Time
	RecoveryFingerprint string `gorm:"size:64;not null"`
}

// The delete and operator decisions carry their own audit entries.
func (DeviceTokenTombstone) AuditExempt() bool { return true }

func lockDeviceToken(tx *gorm.DB, tenant, token string) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))",
		"device-token:"+tenant+":"+token).Error
}

func tokenTombstone(tx *gorm.DB, tenant, token string) *gorm.DB {
	return tx.Where("tenant_id = ? AND token = ?", tenant, token)
}

func (api *Api) recordDeviceTokenDeletion(tx *gorm.DB, tenant, token string, at time.Time) error {
	if api.TokenQuarantine == nil {
		return nil
	}
	row := DeviceTokenTombstone{
		TenantId: tenant, Token: token, DeletedAt: at, StrictMQTT: api.TokenQuarantine.StrictMQTT(),
		AwaitingSessionEnd: api.SessionKicker != nil,
	}
	if row.StrictMQTT {
		// If no leader can confirm the sequence now, the tombstone remains closed.
		// A later snapshot includes the missing cut and any messages admitted before the kick.
		if cut, err := api.TokenQuarantine.CaptureBarrier(tx.Statement.Context); err == nil {
			row.BarrierSequence, row.BarrierEpoch = &cut.Sequence, &cut.Epoch
		}
	}
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}, {Name: "token"}}, UpdateAll: true,
	}).Create(&row).Error
}

// advanceTokenDrain runs under the same lock as create and delete. A confirmed kick closes
// the old session's publish interval. Take a second cut to include messages accepted after
// the delete transaction took its cut and before the broker closed that session.
func (api *Api) advanceTokenDrain(tx *gorm.DB, row *DeviceTokenTombstone) error {
	ctx := tx.Statement.Context
	updates := map[string]any{}
	if row.AwaitingSessionEnd {
		var pending int64
		if err := tx.Model(&PendingSessionKick{}).
			Where("tenant_id = ? AND device_token = ? AND origin = ?", row.TenantId, row.Token, kickOriginDeviceDeleted).
			Count(&pending).Error; err != nil {
			return err
		}
		if pending > 0 {
			return nil
		}
	}
	if row.StrictMQTT && (row.AwaitingSessionEnd || row.BarrierSequence == nil) {
		cut, err := api.TokenQuarantine.CaptureBarrier(ctx)
		if err != nil || (row.BarrierEpoch != nil && (!cut.Epoch.Equal(*row.BarrierEpoch) || cut.Sequence < *row.BarrierSequence)) {
			return nil
		}
		row.BarrierSequence, row.BarrierEpoch = &cut.Sequence, &cut.Epoch
		updates["barrier_sequence"], updates["barrier_epoch"] = cut.Sequence, cut.Epoch
	}
	if row.AwaitingSessionEnd {
		row.AwaitingSessionEnd = false
		updates["awaiting_session_end"] = false
		if !row.StrictMQTT {
			at := api.deletionNow()
			row.DrainedAt, updates["drained_at"] = &at, at
		}
	}
	if row.StrictMQTT && row.DrainedAt == nil && row.BarrierSequence != nil && row.BarrierEpoch != nil {
		drained, err := api.TokenQuarantine.BarrierDrained(ctx, row.TenantId, row.Token,
			TokenDrainBarrier{Sequence: *row.BarrierSequence, Epoch: *row.BarrierEpoch})
		if err == nil && drained {
			at := api.deletionNow()
			row.DrainedAt, updates["drained_at"] = &at, at
		}
	}
	if len(updates) == 0 {
		return nil
	}
	return tokenTombstone(tx.Model(&DeviceTokenTombstone{}), row.TenantId, row.Token).UpdateColumns(updates).Error
}

// tokenReuseRefusal is also the pruning predicate. No retention evidence means no expiry.
func (api *Api) tokenReuseRefusal(ctx context.Context, row *DeviceTokenTombstone) *TokenQuarantinedError {
	refusal := &TokenQuarantinedError{Token: row.Token}
	if row.AwaitingSessionEnd || (row.StrictMQTT && row.DrainedAt == nil) {
		refusal.Draining = true
		return refusal
	}
	window, err := api.TokenQuarantine.DownstreamWindow(ctx, row.TenantId)
	if err != nil || window <= 0 {
		return refusal
	}
	start := row.DeletedAt
	if row.DrainedAt != nil && row.DrainedAt.After(start) {
		start = *row.DrainedAt
	}
	refusal.AvailableAt = start.Add(window)
	if api.deletionNow().Before(refusal.AvailableAt) {
		return refusal
	}
	return nil
}

// checkDeviceTokenOnTx is called before each device insert. Batch creates acquire all keys
// in a fixed order first, then call this under the same transaction.
func (api *Api) checkDeviceTokenOnTx(tx *gorm.DB, tenant, token string, override bool, fingerprint string) error {
	if api.TokenQuarantine == nil {
		return nil
	}
	if tenant == "" {
		var err error
		tenant, err = ctxTenant(tx.Statement.Context)
		if err != nil {
			return err
		}
	}
	if err := lockDeviceToken(tx, tenant, token); err != nil {
		return err
	}
	var row DeviceTokenTombstone
	err := tokenTombstone(tx, tenant, token).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := api.advanceTokenDrain(tx, &row); err != nil {
		return err
	}
	refusal := api.tokenReuseRefusal(tx.Statement.Context, &row)
	if refusal == nil {
		return nil
	}
	if refusal.Draining {
		return refusal
	}
	switch {
	case override:
		return recordTokenRecovery(tx, tenant, token, "device.token-quarantine-override")
	case fingerprint != "" && row.RecoveryFingerprint == fingerprint:
		return tokenTombstone(tx.Model(&DeviceTokenTombstone{}), tenant, token).
			UpdateColumn("recovery_fingerprint", "").Error
	default:
		return refusal
	}
}

func recordTokenRecovery(tx *gorm.DB, tenant, label, action string) error {
	claims, _ := auth.ClaimsFromContext(tx.Statement.Context)
	if claims == nil {
		return auth.ErrUnauthenticated
	}
	entry := rdb.AuditEvent{
		TenantId: tenant, OccurredTime: time.Now().UTC(), Category: rdb.AuditCategoryAuth,
		Actor: claims.Username, Operation: action, EntityLabel: label,
	}
	return tx.Create(&entry).Error
}

// RecoverDeletedCertificateToken permits a single verified JIT registration of the exact
// token and fingerprint once the MQTT drain barrier has passed.
func (api *Api) RecoverDeletedCertificateToken(ctx context.Context, token, fingerprint string) (bool, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return false, err
	}
	fingerprint = strings.ToLower(strings.TrimSpace(fingerprint))
	if decoded, err := hex.DecodeString(fingerprint); err != nil || len(decoded) != 32 {
		return false, &InvalidArgumentError{Msg: "certificate fingerprint must be a SHA-256 hex digest"}
	}
	tenant, err := ctxTenant(ctx)
	if err != nil {
		return false, err
	}
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockDeviceToken(tx, tenant, token); err != nil {
			return err
		}
		var row DeviceTokenTombstone
		if err := tokenTombstone(tx, tenant, token).Take(&row).Error; err != nil {
			return err
		}
		if err := tokenTombstone(tx.Model(&DeviceTokenTombstone{}), tenant, token).
			UpdateColumn("recovery_fingerprint", fingerprint).Error; err != nil {
			return err
		}
		return recordTokenRecovery(tx, tenant, token+" "+fingerprint, "device.token-certificate-recovery")
	})
	return err == nil, err
}

// PruneDeviceTokenTombstones advances broker confirmations and removes expired rows under
// the same per-token lock as reuse. The cursor bounds each pass even when nothing expires.
func (api *Api) PruneDeviceTokenTombstones(ctx context.Context) error {
	if api.TokenQuarantine == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	db := api.RDB.DB(core.WithSystemContext(ctx))
	var rows []DeviceTokenTombstone
	if err := db.Where("tenant_id > ? OR (tenant_id = ? AND token > ?)",
		api.tokenPruneTenant, api.tokenPruneTenant, api.tokenPruneToken).
		Order("tenant_id, token").Limit(100).Find(&rows).Error; err != nil {
		return err
	}
	var failures error
	for _, key := range rows {
		if err := ctx.Err(); err != nil {
			return errors.Join(failures, err)
		}
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := lockDeviceToken(tx, key.TenantId, key.Token); err != nil {
				return err
			}
			var row DeviceTokenTombstone
			if err := tokenTombstone(tx, key.TenantId, key.Token).Take(&row).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				return err
			}
			if err := api.advanceTokenDrain(tx, &row); err != nil {
				return err
			}
			if api.tokenReuseRefusal(ctx, &row) != nil {
				return nil
			}
			return tokenTombstone(tx, key.TenantId, key.Token).Delete(&DeviceTokenTombstone{}).Error
		})
		failures = errors.Join(failures, err)
		api.tokenPruneTenant, api.tokenPruneToken = key.TenantId, key.Token
	}
	if len(rows) < 100 {
		api.tokenPruneTenant, api.tokenPruneToken = "", ""
	}
	return failures
}
