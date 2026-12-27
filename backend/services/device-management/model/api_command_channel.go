// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/gorm"
)

// requireShadowRoute checks the durable owner under its shared stage
// lock. A caller changing a setting keeps the lock through commit.
func (api *Api) requireShadowRoute(tx *gorm.DB) error {
	active, err := api.attributeActivation(tx, api.RDB.EvidencePlacementOf(tx.Statement.Context))
	if err != nil {
		return err
	}
	if active.Verified {
		return errControlDeferred
	}
	return nil
}

// CheckMQTT5Session prevents a new Preview CONNECT from reopening the
// route: a tenant whose route is closing or closed is refused, as one that
// left SHADOW is. It cannot retract an existing session, a queued downlink
// or a grant already issued; the listener asks DownlinkMode again before it
// opens a session on one.
func (api *Api) CheckMQTT5Session(ctx context.Context) error {
	db := api.RDB.DB(ctx)
	return db.Transaction(func(tx *gorm.DB) error {
		// Admission shares the route row that eligibility pins, before taking the owner lock.
		if err := fenceDeviceRoute(tx, RouteMQTT5); err != nil {
			return err
		}
		return api.requireShadowRoute(tx)
	}, fencedTxOptions(db, attributeClaimsEnabled)...)
}

// DownlinkMode answers an MQTT 5 listener that is about to write a downlink. A staged or
// unreadable policy is an error, never SHADOW. It reads the policy in every build, because a
// listener that can enforce may ask a pod that cannot during an upgrade.
//
// In a build that closes device routes it is also the MQTT5 route's only opener, and takes its
// fence first: a tenant whose route is closing or closed gets no answer, so its listeners write
// nothing more once the answers they hold run out (mqtt5RouteDrainWait).
func (api *Api) DownlinkMode(ctx context.Context) (control.Mode, error) {
	mode := control.ModeShadow
	db := api.RDB.DB(ctx)
	err := db.Transaction(func(tx *gorm.DB) error {
		// The route lock comes before the owner lock that the policy read takes.
		if err := fenceDeviceRoute(tx, RouteMQTT5); err != nil {
			return err
		}
		// The delivery hold is checked only by a build that can enforce: a dormant build never
		// writes one, and its policy read must not depend on the hold's table.
		active, err := api.readAttributeActivation(tx, api.RDB.EvidencePlacementOf(tx.Statement.Context), attributeClaimsEnabled)
		if active.Verified {
			mode = active.Mode
		}
		return err
	}, fencedTxOptions(db, true)...)
	if err != nil {
		return "", err
	}
	return mode, nil
}

// CommandChannelAccess is what the HTTP command endpoints learn about a device that presented an
// access token: who it is and how its type delivers commands.
type CommandChannelAccess struct {
	DeviceToken     string
	DeviceTypeToken string
	// CommandChannel is the type's command channel, empty for the default.
	CommandChannel string
	Unit           *unitswap.ResolvedUnit
}

// AuthenticateCommandChannel proves an access token on behalf of the HTTP command endpoints
// (the pull and the acknowledgement a device sends back) and names the device it belongs to. It
// returns nil with a nil error for a device's wrong answer (an unknown, revoked or expired token,
// or a device an operator has disabled), which the caller turns into one 401 for all of them, and
// an error for anything that is the platform's own failure.
//
// 🔴 IT READS THE DATABASE EVERY TIME, THROUGH authenticateCredential AND NEVER THE CACHED
// CHECK. A poll that is answered with a command is an actuation, so a revoked token must stop
// receiving commands on the next request on every replica, not when a cached copy ages out.
func (api *Api) AuthenticateCommandChannel(ctx context.Context, credentialId string,
	now time.Time) (*CommandChannelAccess, error) {
	cred, device, err := api.authenticateCredential(ctx, &PresentedCredential{
		CredentialType: string(CredentialAccessToken), CredentialId: credentialId,
	}, now)
	var unit *unitswap.ResolvedUnit
	if err == nil && api.Replacement != nil {
		var generation uint
		generation, err = api.connectUnit(ctx, withConnectExpiry(device, cred))
		unit = &unitswap.ResolvedUnit{Tenant: device.TenantId, DeviceID: device.ID, Generation: generation}
	}
	if err != nil {
		if IsCredentialRefusal(err) {
			return nil, nil
		}
		return nil, err
	}
	if device.IsDisabled() {
		return nil, nil
	}
	types, err := api.DeviceTypesById(ctx, []uint{device.DeviceTypeId})
	if err != nil {
		return nil, err
	}
	if len(types) == 0 {
		return nil, errors.New("the authenticated device's type could not be read")
	}
	return &CommandChannelAccess{
		DeviceToken:     device.Token,
		DeviceTypeToken: types[0].Token,
		CommandChannel:  types[0].CommandChannel.String,
		Unit:            unit,
	}, nil
}

// maxPullDeviceTokens bounds one commandPullDevices question, as the dispatch schedule's is.
const maxPullDeviceTokens = 2000

// ErrTooManyPullDevices is returned when one question names more devices than the limit.
var ErrTooManyPullDevices = errors.New("too many devices in one command channel question")

// PullDevices returns the subset of the named devices that exist, are enabled and whose type
// delivers commands over HTTP_PULL. A device that does not exist or is disabled is absent: the
// caller dispatches by the default rules for it, and a disabled device is gated elsewhere.
func (api *Api) PullDevices(ctx context.Context, deviceTokens []string) ([]string, error) {
	if len(deviceTokens) > maxPullDeviceTokens {
		return nil, ErrTooManyPullDevices
	}
	ordered := dedupeTokens(deviceTokens)
	out := make([]string, 0)
	typeIsPull := make(map[uint]bool)
	for start := 0; start < len(ordered); start += deviceLookupChunk {
		end := min(start+deviceLookupChunk, len(ordered))
		found, err := api.DevicesByToken(ctx, ordered[start:end])
		if err != nil {
			return nil, err
		}
		for _, d := range found {
			if d == nil || d.IsDisabled() {
				continue
			}
			pull, known := typeIsPull[d.DeviceTypeId]
			if !known {
				types, err := api.DeviceTypesById(ctx, []uint{d.DeviceTypeId})
				if err != nil {
					return nil, err
				}
				pull = len(types) > 0 && types[0].CommandChannel.String == CommandChannelHTTPPull
				typeIsPull[d.DeviceTypeId] = pull
			}
			if pull {
				out = append(out, d.Token)
			}
		}
	}
	return out, nil
}

// CommandGateway is a device behind a gateway, and that gateway.
type CommandGateway struct {
	DeviceToken, GatewayToken string
	// DeviceID is the row of the device behind the gateway: a token used again names another device.
	DeviceID uint
	// StoreID is the command store of the gateway's edge agent, empty when it takes no commands.
	StoreID string
	// Enabled is false while an operator has disabled the gateway.
	Enabled bool
}

// CommandGateways returns the gateway of each named device that is behind one. It reads the
// device rows, never the cache, so a child that was moved is not commanded through its old gateway
// for longer than the caller itself remembers the answer.
func (api *Api) CommandGateways(ctx context.Context, deviceTokens []string) ([]CommandGateway, error) {
	if len(deviceTokens) > maxPullDeviceTokens {
		return nil, ErrTooManyPullDevices
	}
	ordered := dedupeTokens(deviceTokens)
	out := make([]CommandGateway, 0)
	for start := 0; start < len(ordered); start += deviceLookupChunk {
		var children []Device
		if err := api.RDB.DB(ctx).Select("id", "token", "gateway_id").
			Where("token IN ? AND gateway_id IS NOT NULL", ordered[start:min(start+deviceLookupChunk, len(ordered))]).
			Order("id").Find(&children).Error; err != nil {
			return nil, err
		}
		if len(children) == 0 {
			continue
		}
		ids := make([]uint, 0, len(children))
		for i := range children {
			ids = append(ids, *children[i].GatewayId)
		}
		byID := make(map[uint]*Device, len(ids))
		stores := make(map[uint]string, len(ids))
		for chunk := range slices.Chunk(ids, rdb.MaxLookupKeys) {
			var gateways []Device
			if err := api.RDB.DB(ctx).Where("id IN ?", chunk).Find(&gateways).Error; err != nil {
				return nil, err
			}
			for i := range gateways {
				byID[gateways[i].ID] = &gateways[i]
			}
			var agents []EdgeAgent
			if err := api.RDB.DB(ctx).Select("device_id", "store_id").
				Where("device_id IN ? AND commands_enabled", chunk).Find(&agents).Error; err != nil {
				return nil, err
			}
			for _, a := range agents {
				stores[a.DeviceId] = a.StoreId
			}
		}
		for i := range children {
			if g := byID[*children[i].GatewayId]; g != nil {
				out = append(out, CommandGateway{DeviceToken: children[i].Token, GatewayToken: g.Token,
					DeviceID: children[i].ID, StoreID: stores[g.ID], Enabled: !g.IsDisabled()})
			}
		}
	}
	return out, nil
}
