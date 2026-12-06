// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const TokenQuarantinedCode = "TOKEN_QUARANTINED"

func mapTokenQuarantineError(token string, err error) error {
	var state interface{ SQLState() string }
	if errors.As(err, &state) && state.SQLState() == "DC001" {
		return &TokenQuarantinedError{Token: token}
	}
	return err
}

type TokenQuarantinedError struct {
	Token              string
	AvailableAt        time.Time
	Draining           bool
	DeletionGeneration int64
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
	if e.DeletionGeneration > 0 {
		result["deletionGeneration"] = strconv.FormatInt(e.DeletionGeneration, 10)
	}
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
	Generation          int64
	FirstSweepAt        *time.Time
	SweepSafeAfter      *time.Time
}

// The delete, early release and operator decisions carry their own audit entries.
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
	if api.TokenQuarantine == nil || tx.Dialector.Name() == "postgres" {
		return nil
	}
	row := DeviceTokenTombstone{
		TenantId: tenant, Token: token, DeletedAt: at, StrictMQTT: api.TokenQuarantine.StrictMQTT(),
		AwaitingSessionEnd: api.SessionKicker != nil,
		Generation:         rand.Int64(),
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

type quarantineSessionKicker interface {
	KickQuarantinedDevice(context.Context, string, string, int64, time.Time) error
}

const (
	quarantineKickLifetime = 3 * time.Second
	// Leave time for clock skew between device-management and event-sources
	// before a responder's request deadline can be treated as elapsed.
	quarantineClockAllowance = 5 * time.Second
)

// TokenReuseSweepFloor is the least time between a token's withdrawal (its device's delete)
// and the token's next holder, on an instance that ends device sessions (SessionKicker set):
// the quarantine drains until its final sweep's kick has expired and the clock allowance has
// passed (SweepSafeAfter), and an operator override is refused while it drains. Anything that
// keeps "this device still holds its token" must keep it for less.
const TokenReuseSweepFloor = quarantineKickLifetime + quarantineClockAllowance

// advanceTokenDrain runs under the per-token lock. Sweep confirmations are
// recorded by the delete follow-up and the background pass. A create does not
// call it: it reads their progress from the row (checkDeviceTokenOnTx).
func (api *Api) advanceTokenDrain(tx *gorm.DB, row *DeviceTokenTombstone, sweep bool) error {
	ctx := tx.Statement.Context
	updates := map[string]any{}
	if row.AwaitingSessionEnd {
		if !row.StrictMQTT && api.TokenQuarantine.StrictMQTT() {
			row.StrictMQTT = true
			updates["strict_mqtt"] = true
		}
		if api.SessionKicker != nil {
			now := api.deletionNow()
			switch {
			case row.SweepSafeAfter != nil:
				if now.Before(*row.SweepSafeAfter) {
					return nil
				}
			case !sweep || (row.FirstSweepAt != nil && now.Before(row.FirstSweepAt.Add(api.revocationResweepAfter()))):
				return nil
			default:
				if row.FirstSweepAt == nil {
					// v1.11 event-sources can confirm this inline sweep. The
					// later sweep has a deadline and fences token reuse.
					if err := api.endDeviceSessions(ctx, row.TenantId, messaging.SessionKickDeviceDeleted, row.Token); err != nil {
						return nil
					}
					at := api.deletionNow()
					row.FirstSweepAt, updates["first_sweep_at"] = &at, at
				} else {
					// A v1.11 delete owes its own kick. Let it confirm before
					// starting the final sweep and the reuse safety interval.
					var pending int64
					if err := tx.Model(&PendingSessionKick{}).
						Where("tenant_id = ? AND device_token = ? AND origin = ?", row.TenantId, row.Token, kickOriginDeviceDeleted).
						Count(&pending).Error; err != nil || pending != 0 {
						return err
					}
					kicker, ok := api.SessionKicker.(quarantineSessionKicker)
					if !ok {
						return nil
					}
					expiry := now.Add(quarantineKickLifetime)
					if err := kicker.KickQuarantinedDevice(ctx, row.TenantId, row.Token, row.Generation, expiry); err != nil {
						return nil
					}
					updates["sweep_safe_after"] = expiry.Add(quarantineClockAllowance)
				}
				return tokenTombstone(tx.Model(&DeviceTokenTombstone{}), row.TenantId, row.Token).
					Where("generation = ?", row.Generation).UpdateColumns(updates).Error
			}
		}
	}
	if row.StrictMQTT && row.DrainedAt == nil {
		cut, err := api.TokenQuarantine.CaptureBarrier(ctx)
		if err != nil || (row.BarrierEpoch != nil && (cut.Epoch.Before(*row.BarrierEpoch) ||
			(cut.Epoch.Equal(*row.BarrierEpoch) && row.BarrierSequence != nil && cut.Sequence < *row.BarrierSequence))) {
			return nil
		}
		// A settled replacement stream has discarded the retired epoch. Establish
		// a cut in the replacement and start the downstream window when it drains.
		// Within a single epoch the cut stays fixed after the session sweep.
		if row.AwaitingSessionEnd || row.BarrierSequence == nil || row.BarrierEpoch == nil || cut.Epoch.After(*row.BarrierEpoch) {
			row.BarrierSequence, row.BarrierEpoch = &cut.Sequence, &cut.Epoch
			updates["barrier_sequence"], updates["barrier_epoch"] = cut.Sequence, cut.Epoch
		}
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
	return tokenTombstone(tx.Model(&DeviceTokenTombstone{}), row.TenantId, row.Token).
		Where("generation = ?", row.Generation).UpdateColumns(updates).Error
}

func (api *Api) confirmFirstTokenSweep(ctx context.Context, tenant, token string) error {
	ctx, cancel := context.WithTimeout(core.WithTenant(ctx, tenant), quarantineKickLifetime)
	defer cancel()
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockDeviceToken(tx, tenant, token); err != nil {
			return err
		}
		var row DeviceTokenTombstone
		err := tokenTombstone(tx, tenant, token).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil || row.FirstSweepAt != nil || !row.AwaitingSessionEnd {
			return err
		}
		if err := api.advanceTokenDrain(tx, &row, true); err != nil {
			return err
		}
		if row.FirstSweepAt == nil {
			return ErrSessionsNotEnded
		}
		return nil
	})
	if err != nil && !errors.Is(err, ErrSessionsNotEnded) {
		return fmt.Errorf("%w: %v", ErrSessionsNotEnded, err)
	}
	return err
}

func (row *DeviceTokenTombstone) draining() bool {
	return row.AwaitingSessionEnd || (row.StrictMQTT && row.DrainedAt == nil)
}

func (row *DeviceTokenTombstone) reuseDeadline(window time.Duration) time.Time {
	start := row.DeletedAt
	if row.DrainedAt != nil && row.DrainedAt.After(start) {
		start = *row.DrainedAt
	}
	return start.Add(window)
}

// A tombstone always refuses ordinary creation. A fresh cached window can give the
// caller a future retry time while the prune pass verifies expiry against live retention.
func (api *Api) tokenReuseRefusal(ctx context.Context, row *DeviceTokenTombstone) *TokenQuarantinedError {
	refusal := &TokenQuarantinedError{Token: row.Token, DeletionGeneration: row.Generation}
	if row.draining() {
		refusal.Draining = true
		return refusal
	}
	if window, ok := api.tokenWindow.get(ctx, api.TokenQuarantine, row.TenantId, false); ok {
		if deadline := row.reuseDeadline(window); api.deletionNow().Before(deadline) {
			refusal.AvailableAt = deadline
		}
	}
	return refusal
}

// checkDeviceTokenOnTx is called before each device insert. Batch creates acquire all keys
// in a fixed order first, then call this under the same transaction.
func (api *Api) checkDeviceTokenOnTx(tx *gorm.DB, tenant, token string, recoveryGeneration int64, fingerprint string) error {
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
		if recoveryGeneration != 0 {
			return &InvalidArgumentError{Msg: "the device token's deletion generation has changed"}
		}
		return nil
	}
	if err != nil {
		return err
	}
	if recoveryGeneration != 0 && row.Generation != recoveryGeneration {
		return &InvalidArgumentError{Msg: "the device token's deletion generation has changed"}
	}
	// Decided from the tombstone row and this replica's cached retention window, with no broker
	// call: the callers hold the token lock and, for a registration, the provisioning profile FOR
	// UPDATE, and a broker that is slow to answer would hold every registration of the profile
	// behind it. The broker confirmations are advanced by the delete follow-up and the prune pass.
	refusal := api.tokenReuseRefusal(tx.Statement.Context, &row)
	if refusal.Draining {
		return refusal
	}
	switch {
	case recoveryGeneration != 0:
		if err := recordTokenRecovery(tx, tenant, token, "device.token-quarantine-override"); err != nil {
			return err
		}
	case fingerprint != "" && row.RecoveryFingerprint == fingerprint:
		if err := tokenTombstone(tx.Model(&DeviceTokenTombstone{}), tenant, token).
			UpdateColumn("recovery_fingerprint", "").Error; err != nil {
			return err
		}
	default:
		return refusal
	}
	if tx.Dialector.Name() == "postgres" {
		return tokenTombstone(tx.Model(&DeviceTokenTombstone{}), tenant, token).
			Where("generation = ?", row.Generation).
			UpdateColumn("recovery_xid", gorm.Expr("pg_current_xact_id()::text")).Error
	}
	return nil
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
func (api *Api) RecoverDeletedCertificateToken(ctx context.Context, token, fingerprint string, generation int64) (bool, error) {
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
		if row.Generation != generation {
			return &InvalidArgumentError{Msg: "the device token's deletion generation has changed"}
		}
		if err := tokenTombstone(tx.Model(&DeviceTokenTombstone{}), tenant, token).
			Where("generation = ?", generation).
			UpdateColumn("recovery_fingerprint", fingerprint).Error; err != nil {
			return err
		}
		return recordTokenRecovery(tx, tenant, token+" "+fingerprint, "device.token-certificate-recovery")
	})
	if err == nil {
		api.invalidateDeviceGeneration(tenant, token)
	}
	return err == nil, err
}

// DeviceTokenQuarantine reports the generation an operator can name in a
// recovery request and whether ordinary creation would still be refused.
func (api *Api) DeviceTokenQuarantine(ctx context.Context, token string) (*DeviceTokenTombstone, bool, error) {
	row, refusal, err := api.DeviceTokenQuarantineStatus(ctx, token)
	return row, refusal != nil, err
}

// DeviceTokenQuarantineStatus reports the deletion record and the current refusal, if any.
func (api *Api) DeviceTokenQuarantineStatus(ctx context.Context, token string) (*DeviceTokenTombstone, *TokenQuarantinedError, error) {
	if api.TokenQuarantine == nil {
		return nil, nil, nil
	}
	tenant, err := ctxTenant(ctx)
	if err != nil {
		return nil, nil, err
	}
	var row DeviceTokenTombstone
	err = tokenTombstone(api.RDB.DB(ctx), tenant, token).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if !row.draining() {
		api.tokenWindow.get(ctx, api.TokenQuarantine, tenant, true)
	}
	return &row, api.tokenReuseRefusal(ctx, &row), nil
}

// PruneDeviceTokenTombstones advances broker confirmations and removes expired rows under
// the same per-token lock as reuse. The cursor bounds each pass even when nothing expires.
func (api *Api) PruneDeviceTokenTombstones(ctx context.Context) error {
	if api.TokenQuarantine == nil {
		return nil
	}
	if !api.tokenPruneMu.TryLock() {
		return nil
	}
	defer api.tokenPruneMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// This instance-wide prune walks expired tombstones across tenants. Each locked
	// update or delete below still names the tenant and token of the tombstone.
	systemCtx := core.WithSystemContext(ctx)
	db := api.RDB.DB(systemCtx)
	hasCoveredTombstone := func(deadline, cutoff time.Time) (bool, error) {
		// Use the prune pass's cross-tenant handle for the probe's bounded lookup.
		queryCtx, cancel := context.WithDeadline(systemCtx, deadline)
		defer cancel()
		// Match draining() and the max(deleted_at, drained_at) reuse deadline.
		var covered DeviceTokenTombstone
		err := db.WithContext(queryCtx).Select("token").Where("deleted_at <= ? AND NOT awaiting_session_end", cutoff).
			Where("(drained_at <= ? OR (drained_at IS NULL AND NOT strict_mqtt))", cutoff).
			Take(&covered).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return err == nil, err
	}
	var rows []DeviceTokenTombstone
	if err := db.Where("tenant_id > ? OR (tenant_id = ? AND token > ?)",
		api.tokenPruneTenant, api.tokenPruneTenant, api.tokenPruneToken).
		Order("tenant_id, token").Limit(100).Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) > 0 {
		api.tokenWindow.get(ctx, api.TokenQuarantine, rows[0].TenantId, true)
	}
	fenced := api.tokenQuarantineRolloutFenceRaised()
	var probeEarly sync.Once
	var downstreamProof *tokenDownstreamProof
	var failures error
	for _, key := range rows {
		if err := ctx.Err(); err != nil {
			return errors.Join(failures, err)
		}
		api.tokenPruneTenant, api.tokenPruneToken = key.TenantId, key.Token
		var liveWindow time.Duration
		var early *tokenDownstreamProof
		if !key.draining() {
			window, ok := api.tokenWindow.get(ctx, api.TokenQuarantine, key.TenantId, false)
			if !ok {
				continue
			}
			if api.deletionNow().Before(key.reuseDeadline(window)) {
				settledAt := key.reuseDeadline(tokenDownstreamSettle)
				if !fenced || api.deletionNow().Before(settledAt) {
					continue
				}
				probeEarly.Do(func() {
					downstreamProof = api.probeDownstreamDrain(ctx, settledAt, hasCoveredTombstone)
				})
				early = downstreamProof
				if early == nil || early.SettledThrough.Before(settledAt) {
					continue
				}
			} else {
				// Read retention immediately before attempting expiry, outside the token lock
				// so a create for this token can still refuse while the broker is slow.
				liveWindow, ok = api.tokenWindow.refresh(ctx, api.TokenQuarantine, key.TenantId, true)
				if !ok || api.deletionNow().Before(key.reuseDeadline(liveWindow)) {
					continue
				}
			}
		}
		var releasedEarly bool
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
			if row.Generation != key.Generation {
				return nil
			}
			if row.draining() {
				return api.advanceTokenDrain(tx, &row, true)
			}
			if early != nil {
				if !row.reuseDeadline(0).Equal(key.reuseDeadline(0)) {
					return nil
				}
			} else if liveWindow == 0 || api.deletionNow().Before(row.reuseDeadline(liveWindow)) {
				return nil
			}
			deleted := tokenTombstone(tx, key.TenantId, key.Token).Where("generation = ?", row.Generation).
				Delete(&DeviceTokenTombstone{})
			if deleted.Error != nil || deleted.RowsAffected == 0 || early == nil {
				return deleted.Error
			}
			releasedEarly = true
			return recordTokenEarlyRelease(tx, row, early)
		})
		if err == nil && releasedEarly {
			if api.TokenQuarantineEarlyReleases != nil {
				api.TokenQuarantineEarlyReleases.Inc()
			}
			log.Info().Str("tenant", key.TenantId).Str("token", key.Token).Int64("generation", key.Generation).
				Msg("Released device token quarantine early after downstream streams drained.")
		}
		failures = errors.Join(failures, err)
	}
	if len(rows) < 100 {
		api.tokenPruneTenant, api.tokenPruneToken = "", ""
	}
	return failures
}
