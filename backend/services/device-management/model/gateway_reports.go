// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
)

var ErrGatewayBinding = errors.New("invalid gateway configuration binding")

type gatewayBinding struct {
	TenantId        string `gorm:"primaryKey;size:128"`
	DeviceToken     string `gorm:"primaryKey;size:128"`
	DeviceId        uint
	Generation      int64
	BoundGeneration int64
	GatewayId       uint
	Confirmed       bool
	SessionId       string
	AssignmentId    string
	ExpiresAt       time.Time

	PreviousSessionId    string
	PreviousAssignmentId string
	PreviousExpiresAt    time.Time
}

func (gatewayBinding) AuditExempt() bool { return true }

type gatewayReport struct {
	gateway, child     string
	gatewayID, childID uint
	route              ota.GatewayConfigRoute
	sync, delivery     bool
}

// HandleGatewayReport answers only after the transaction ends. An initial sync
// establishes a challenge. Only an echo may affect configuration state.
func (api *Api) HandleGatewayReport(ctx context.Context, instance, subject string, body []byte) (ota.GatewayConfigRoute, error) {
	tenant, gateway, child, ok := messaging.ParseGatewayReportSubject(instance, subject)
	if !ok || core.IsSystemContext(ctx) {
		return ota.GatewayConfigRoute{}, ErrGatewayBinding
	}
	route, inner, err := ota.DecodeGatewayReport(body)
	if err != nil {
		return ota.GatewayConfigRoute{}, err
	}
	report, err := ota.DecodeDeviceReport(inner)
	if err != nil {
		return ota.GatewayConfigRoute{}, err
	}
	// Legacy openings are ambiguous: a cached renewal is byte-for-byte
	// indistinguishable from a child sync. Never challenge either one.
	if route.AssignmentID == "" || route.OpensSession() && report.Sync == nil {
		return ota.GatewayConfigRoute{}, ErrGatewayBinding
	}
	ctx = core.WithTenant(ctx, tenant)
	r := gatewayReport{gateway: gateway, child: child, route: route, sync: report.Sync != nil}
	err = api.recordGatewayReport(ctx, &r, report)
	var refusal *ConfigurationReportRefusal
	final := errors.Is(err, ErrGatewayBinding) || errors.Is(err, gorm.ErrRecordNotFound) || errors.As(err, &refusal)
	if err != nil && (r.sync || !final) {
		// Including throttle and uncertain commit. The agent will retry.
		return ota.GatewayConfigRoute{}, err
	}
	if api.GatewayReply != nil && ctx.Err() == nil {
		if route.OpensSession() {
			sync, encodeErr := json.Marshal(ota.SyncReport{V: ota.ReportVersion, Kind: ota.KindSync,
				SyncID: route.SessionID, Config: &ota.SyncConfig{}})
			if encodeErr != nil {
				return ota.GatewayConfigRoute{}, encodeErr
			}
			body, encodeErr = ota.EncodeGatewayReport(r.route, sync)
			if encodeErr != nil {
				return ota.GatewayConfigRoute{}, encodeErr
			}
		}
		// A bound sync echo confirms success. Only statuses settle on final refusal.
		if sendErr := api.GatewayReply(messaging.GatewayDesiredSubject(instance, tenant, gateway, child), body); sendErr != nil {
			return ota.GatewayConfigRoute{}, errors.Join(err, sendErr)
		}
	}
	return r.route, err
}

func (api *Api) recordGatewayReport(ctx context.Context, r *gatewayReport, report ota.DeviceReport) error {
	db := api.RDB.DB(ctx)
	var pair []Device
	if err := db.Select("id", "token").Where("token IN ?", []string{r.child, r.gateway}).Find(&pair).Error; err != nil {
		return err
	}
	if len(pair) != 2 {
		return ErrGatewayBinding
	}
	if pair[0].Token != r.child {
		pair[0], pair[1] = pair[1], pair[0]
	}
	r.gatewayID, r.childID = pair[1].ID, pair[0].ID
	switch {
	case r.route.OpensSession():
		return unitTransaction(db, func(tx *gorm.DB) error {
			return r.lock(tx, true)
		})
	case r.sync:
		_, err := api.syncDeviceConfiguration(ctx, r.child, r)
		return err
	default:
		s := report.ConfigStatus
		return api.applyDeviceConfigurationReport(ctx, r.child, s.Revision, s.Digest, ConfigurationStatus(s.Status), s.Errors, r)
	}
}

func (api *Api) configurationReporter(ctx context.Context, token string, via *gatewayReport) (uint, error) {
	if via != nil {
		return via.childID, nil
	}
	return api.reportingDeviceId(ctx, token)
}

func (r *gatewayReport) lockParent(tx *gorm.DB, id uint) error {
	if r == nil {
		return lockConfigurationParent(tx, id)
	}
	return r.lock(tx, false)
}

// Take both devices in assignment order before the binding, then the
// configuration lock. Keep the original IDs through retries and token reuse.
func (r *gatewayReport) lock(tx *gorm.DB, establish bool) error {
	return boundedUnitWrite(tx, func() error {
		var child, gateway *Device
		for _, id := range []uint{min(r.childID, r.gatewayID), max(r.childID, r.gatewayID)} {
			d, err := lockEnabledParent(tx, id, "SHARE")
			if err != nil {
				return err
			}
			if id == r.childID {
				child = d
			} else {
				gateway = d
			}
		}
		if child.Token != r.child || gateway.Token != r.gateway || child.GatewayId == nil || *child.GatewayId != gateway.ID {
			return ErrGatewayBinding
		}
		return r.bind(tx, child, establish)
	})
}

func (r *gatewayReport) bind(tx *gorm.DB, child *Device, establish bool) error {
	// Pre-upgrade assignments have no generation until their first sync.
	row := gatewayBinding{TenantId: child.TenantId, DeviceToken: child.Token, DeviceId: child.ID, Generation: 1}
	if establish {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
	}
	strength := "SHARE"
	if establish || r.sync && !r.delivery {
		strength = "UPDATE"
	}
	var b gatewayBinding
	err := tx.Clauses(clause.Locking{Strength: strength}).Where("tenant_id = ? AND device_token = ? AND device_id = ?", child.TenantId, child.Token, child.ID).Take(&b).Error
	if err != nil {
		return err
	}
	now, err := rdb.WallNow(tx, syncClock)
	if err != nil {
		return err
	}
	const lease = time.Hour
	current := b.Generation > 0 && b.Generation == b.BoundGeneration && b.GatewayId == r.gatewayID &&
		b.AssignmentId != ""
	live := current && now.Before(b.ExpiresAt)
	if establish {
		// The stable part survives lost challenges, lease expiry and restart.
		// Check under the assignment lock before replay OR replacement.
		pin := fmt.Sprintf("d%d_g%d_", child.ID, b.Generation)
		// A direct sync cleared the assignment: only the child may move back here.
		if r.route.AssignmentID != ota.GatewayConfigOpen &&
			(b.AssignmentId == "" || !strings.HasPrefix(r.route.AssignmentID, ota.GatewayConfigRenew+pin)) {
			return ErrGatewayBinding
		}
		if live && b.SessionId == r.route.SessionID {
			r.route.AssignmentID = b.AssignmentId
			return nil
		}
		// Expiry is fixed at establishment, including across confirmations.
		if b.SessionId != r.route.SessionID && now.Before(b.ExpiresAt.Add(SyncCooldown-lease)) {
			return ErrSyncThrottled
		}
		// Keep the last confirmed route for late statuses only. Abandoned
		// challenges cannot replace it or extend its original lease.
		if !live {
			b.PreviousSessionId, b.PreviousAssignmentId, b.PreviousExpiresAt = "", "", time.Time{}
		} else if b.Confirmed {
			b.PreviousSessionId, b.PreviousAssignmentId, b.PreviousExpiresAt = b.SessionId, b.AssignmentId, b.ExpiresAt
		}
		b.BoundGeneration = b.Generation
		b.GatewayId = r.gatewayID
		b.SessionId = r.route.SessionID
		b.AssignmentId = pin + uuid.NewString()
		r.route.AssignmentID = b.AssignmentId
		b.Confirmed = false
		b.ExpiresAt = now.Add(lease)
		return tx.Model(&b).Select("*").Updates(b).Error
	}
	if live && !r.delivery && !r.sync && now.Before(b.PreviousExpiresAt) &&
		b.PreviousSessionId == r.route.SessionID && b.PreviousAssignmentId == r.route.AssignmentID {
		return nil
	}
	// Expiry stops new work. Only a stored status can still use the exact
	// confirmed assignment after its lease, without extending it.
	if !current || b.SessionId != r.route.SessionID || b.AssignmentId != r.route.AssignmentID {
		return ErrGatewayBinding
	}
	if (r.sync || r.delivery) && !live {
		return ErrGatewayBinding
	}
	if r.delivery {
		// The binding must outlast the writer's entire bounded turn.
		if !b.Confirmed || !now.Add(desiredHandoffWindow).Before(b.ExpiresAt) {
			return ErrGatewayBinding
		}
		return nil
	}
	if !r.sync && !b.Confirmed {
		return ErrGatewayBinding
	}
	if b.Confirmed {
		return nil
	}
	return tx.Model(&b).Update("confirmed", true).Error
}
