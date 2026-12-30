// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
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
}

func (gatewayBinding) AuditExempt() bool { return true }

type gatewayReport struct {
	gateway, child     string
	gatewayID, childID uint
	route              ota.GatewayConfigRoute
	sync               bool
}

// HandleGatewayReport is deliberately unsubscribed. An initial sync only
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
	db := api.RDB.DB(ctx)
	var pair []Device
	if err := db.Select("id", "token").Where("token IN ?", []string{child, gateway}).Find(&pair).Error; err != nil {
		return ota.GatewayConfigRoute{}, err
	}
	if len(pair) != 2 {
		return ota.GatewayConfigRoute{}, ErrGatewayBinding
	}
	if pair[0].Token != child {
		pair[0], pair[1] = pair[1], pair[0]
	}
	r := gatewayReport{gateway, child, pair[1].ID, pair[0].ID, route, report.Sync != nil}
	switch {
	case route.OpensSession():
		err = unitTransaction(db, func(tx *gorm.DB) error {
			return r.lock(tx, true)
		})
	case r.sync:
		_, err = api.syncDeviceConfiguration(ctx, child, &r)
	default:
		s := report.ConfigStatus
		err = api.applyDeviceConfigurationReport(ctx, child, s.Revision, s.Digest, ConfigurationStatus(s.Status), s.Errors, &r)
	}
	if err != nil {
		return ota.GatewayConfigRoute{}, err
	}
	return r.route, nil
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
			d, err := lockEnabledParent(tx, id)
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
	var b gatewayBinding
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ? AND device_token = ? AND device_id = ?", child.TenantId, child.Token, child.ID).Take(&b).Error
	if err != nil {
		return err
	}
	now, err := rdb.WallNow(tx, syncClock)
	if err != nil {
		return err
	}
	if !establish {
		if b.Generation != b.BoundGeneration || b.GatewayId != r.gatewayID ||
			b.SessionId != r.route.SessionID || b.AssignmentId != r.route.AssignmentID || !now.Before(b.ExpiresAt) {
			return ErrGatewayBinding
		}
		if !r.sync {
			return nil
		}
	} else {
		// The stable part survives lost challenges, lease expiry and restart.
		// Check under the assignment lock before issuing another challenge.
		pin := fmt.Sprintf("d%d_g%d_", child.ID, b.Generation)
		if r.route.AssignmentID != ota.GatewayConfigOpen && !strings.HasPrefix(r.route.AssignmentID, ota.GatewayConfigRenew+pin) {
			return ErrGatewayBinding
		}
		b.BoundGeneration = b.Generation
		b.GatewayId = r.gatewayID
		b.SessionId = r.route.SessionID
		b.AssignmentId = pin + uuid.NewString()
		r.route.AssignmentID = b.AssignmentId
	}
	// Only an echoed sync makes a binding eligible for a future push.
	b.Confirmed = !establish
	b.ExpiresAt = now.Add(time.Minute)
	return tx.Model(&b).Select("*").Updates(b).Error
}
