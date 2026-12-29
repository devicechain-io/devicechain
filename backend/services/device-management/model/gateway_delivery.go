// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func GatewayDesiredPreviewEnabled(getenv func(string) string) (bool, error) {
	return fleetPreviewEnabled(getenv, "DC_GATEWAY_DESIRED_PREVIEW")
}

var ErrDesiredPresenceUnknown = errors.New("gateway desired session presence unavailable")

type desiredSyncKey struct{}
type gatewayDeliveryKey struct{}

type gatewayDelivery struct {
	gateway string
	message messaging.Message
}

// GatewayDesiredMessage is present only for a committed, revalidated relay attempt.
func GatewayDesiredMessage(ctx context.Context) (string, messaging.Message) {
	d, _ := ctx.Value(gatewayDeliveryKey{}).(gatewayDelivery)
	return d.gateway, d.message
}

type desiredRoute struct {
	via      *gatewayReport
	unbound  bool
	delivery gatewayDelivery
}

// A generation-only row from an ordinary gateway assignment is not a binding.
// Resolve presence outside the transactions. Neither transaction may choose a
// different route if the original selection can no longer be proved.
func (api *Api) desiredRoute(db *gorm.DB, row desiredPublishObligation, id uint) (desiredRoute, error) {
	ctx := db.Statement.Context
	if via, sync := ctx.Value(desiredSyncKey{}).(*gatewayReport); sync {
		return desiredRoute{via: via}, nil
	}
	if api.GatewayDesiredInstance == "" {
		return desiredRoute{}, nil
	}
	var b gatewayBinding
	found := desiredBindings(db, row).Limit(1).Find(&b)
	if found.Error != nil || found.RowsAffected == 0 {
		return desiredRoute{unbound: true}, found.Error
	}
	if api.DesiredSessions == nil {
		return desiredRoute{}, ErrDesiredPresenceUnknown
	}
	var g Device
	if err := db.Select("token").Where("id = ?", b.GatewayId).Take(&g).Error; err != nil {
		return desiredRoute{}, err
	}
	direct, connected, err := api.DesiredSessions(ctx, row.DeviceToken, g.Token)
	if err != nil || (!direct && !connected) {
		return desiredRoute{}, errors.Join(ErrDesiredPresenceUnknown, err)
	}
	if direct {
		return desiredRoute{}, nil
	}
	return desiredRoute{via: &gatewayReport{gateway: g.Token, child: row.DeviceToken, gatewayID: b.GatewayId, childID: id,
		route: ota.GatewayConfigRoute{SessionID: b.SessionId, AssignmentID: b.AssignmentId}}}, nil
}

func desiredBindings(tx *gorm.DB, row desiredPublishObligation) *gorm.DB {
	return tx.Model(&gatewayBinding{}).Where("tenant_id = ? AND device_token = ? AND assignment_id <> ''", row.TenantId, row.DeviceToken)
}

func (path desiredRoute) check(tx *gorm.DB, row desiredPublishObligation, rev *DeviceConfigurationRevision, sending bool) error {
	target := tx
	if path.via != nil {
		if err := path.via.lock(tx, false); err != nil {
			return err
		}
	} else if path.unbound {
		// Conflict with a first binding's SHARE even when no binding row exists yet.
		target = tx.Clauses(clause.Locking{Strength: unitLockStrength})
	} else if sending {
		target = tx.Clauses(clause.Locking{Strength: "SHARE"})
	}
	if err := checkDesiredTarget(target, row.DeviceToken, rev, row.TenantId); err != nil {
		return err
	}
	if path.unbound {
		var count int64
		if err := desiredBindings(tx, row).Count(&count).Error; err != nil || count != 0 {
			return errors.Join(ErrGatewayBinding, err)
		}
	}
	return nil
}

func (path *desiredRoute) pin(instance string, row *desiredPublishObligation, rev *DeviceConfigurationRevision) error {
	if path.via == nil {
		return nil
	}
	g := path.via.gateway
	row.GatewaySubject = messaging.GatewayDesiredSubject(instance, row.TenantId, g, row.DeviceToken)
	if !messaging.MatchesGatewayDesiredSubject(row.GatewaySubject, instance, row.TenantId, g, row.DeviceToken) {
		return ErrGatewayBinding
	}
	inner, err := ota.EncodeConfigRevision(rev.Revision, rev.Digest, rev.Document)
	if err != nil {
		return err
	}
	route := path.via.route
	route.AttemptID = row.AttemptID
	frame, err := ota.EncodeGatewayDesired(route, inner)
	if err != nil {
		return err
	}
	row.FrameHash = ConfigurationDigest(frame)
	path.delivery = gatewayDelivery{g, messaging.Message{Value: frame}.WithCorrelationID(row.AttemptID)}
	return nil
}
