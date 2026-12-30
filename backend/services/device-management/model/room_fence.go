// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

var errBuildingFence = errors.New("geofence token belongs to a building")

// Retirement releases both IDs but keeps the tenant's token reservation.
type roomFence struct {
	rdb.TenantScoped
	Token      string
	BuildingId *uint
	SpaceKey   string
	FenceId    *uint
}

func roomBinding(tx *gorm.DB, building uint, key string) (*roomFence, error) {
	var row roomFence
	err := tx.Where("building_id = ? AND space_key = ?", building, key).Take(&row).Error
	return &row, err
}

type roomTarget struct {
	building string
	version  int32
	key      string
}

type RoomFenceRequest struct {
	Building, RoomKey string
	Version           int32
	ZoneConfirmation  ZoneConfirmation
}

func (api *Api) BindRoomFence(ctx context.Context, q RoomFenceRequest) (*GeoFence, error) {
	return api.bindRoomFence(WithZoneConfirmation(ctx, &q.ZoneConfirmation), roomTarget{q.Building, q.Version, q.RoomKey})
}

func (api *Api) RetireRoomFence(ctx context.Context, q RoomFenceRequest) error {
	return api.retireRoomFence(WithZoneConfirmation(ctx, &q.ZoneConfirmation), roomTarget{q.Building, q.Version, q.RoomKey}, q.ZoneConfirmation.FenceToken)
}

func (api *Api) roomWriter(ctx context.Context) error {
	if err := refuseScopedWrite(ctx); err != nil {
		return err
	}
	if !api.RoomFencesPreview() {
		return ErrFeatureOff
	}
	person, err := zoneWriter(ctx, api.Zones3D)
	if err != nil {
		return err
	}
	if !BuildingV3Writes() || !api.ConfirmBuildingWrite(ctx) || !auth.CanReadInstalledPosition(ctx) ||
		control.FromClaims(person.Claims, false) != control.ClassManual {
		return auth.ErrForbidden
	}
	return nil
}

// Lock building as publish does, then active_rules and the live frame as a
// zone create does. Retirement takes building, fence, active_rules, like an edit
// of a stored zone. Generic edits never acquire a building lock.
func (r roomTarget) lock(tx *gorm.DB) (*Building, error) {
	b, err := lockBuilding(tx, r.building)
	if err != nil {
		return nil, err
	}
	if b.PublishedVersion == nil || *b.PublishedVersion != r.version {
		return nil, ErrBuildingConflict
	}
	return b, nil
}

const roomPrefix = "room-"

// Under active_rules, a retired reservation cannot change between this read
// and activation. Only explicit tokens name a reservation, never the wildcard.
func checkRetiredRoomFences(tx *gorm.DB, rules map[string]string) error {
	var tokens []string
	for token := range rules {
		if strings.HasPrefix(token, roomPrefix) {
			tokens = append(tokens, token)
		}
	}
	return rdb.ForEachKeyBatch(tokens, func(batch []string) error {
		var retired []roomFence
		q := tx.Select("token").Where("fence_id IS NULL").Limit(1)
		if err := rdb.FindByKeys(q, &retired, "token", batch); err != nil {
			return err
		}
		if len(retired) != 0 {
			token := retired[0].Token
			return fmt.Errorf("rule %q names retired room fence %q", rules[token], token)
		}
		return nil
	})
}

func (api *Api) bindRoomFence(ctx context.Context, r roomTarget) (*GeoFence, error) {
	if err := api.roomWriter(ctx); err != nil {
		return nil, err
	}
	a, _ := ctx.Value(zoneConfirmationKey{}).(*ZoneConfirmation)
	if a == nil || a.FenceToken != "" {
		return nil, errors.New("confirm the published room before binding")
	}
	approval := *a
	approval.FenceToken = roomPrefix + core.RandomHexToken()
	return api.createGeoFence(WithZoneConfirmation(ctx, &approval), &GeoFenceCreateRequest{Token: approval.FenceToken}, &r)
}

func (r roomTarget) prism(tx *gorm.DB, owner *roomFence) (fenceWrite, error) {
	b, err := r.lock(tx)
	if err != nil {
		return fenceWrite{}, err
	}
	plan, err := placementPlan(tx, PlacementRevision{BuildingId: b.ID, Version: r.version})
	if err != nil {
		return fenceWrite{}, err
	}
	raw, err := plan.roomPrism(r.key)
	if err != nil {
		return fenceWrite{}, err
	}
	a, _ := tx.Statement.Context.Value(zoneConfirmationKey{}).(*ZoneConfirmation)
	if a == nil || a.FrameId != plan.Frame.ID || a.FrameId != fmt.Sprint(b.FrameId) || a.FrameToken != plan.Frame.Token ||
		a.FrameRevision != plan.Frame.Revision {
		return fenceWrite{}, ErrBuildingConflict
	}
	owner.BuildingId, owner.SpaceKey = &b.ID, r.key
	return fenceWrite{geometry: raw, zone: true}, nil
}

// The prefix only saves a lookup. Existing hand-authored tokens with it stay editable.
// The fence row is locked for edits and deletes. A create has no row yet, so
// serialize its lookup with a bind's active_rules lock through commit.
func guardRoomFence(tx *gorm.DB, token string, creating bool) error {
	if !strings.HasPrefix(token, roomPrefix) {
		return nil
	}
	if creating {
		tenant, _ := core.TenantFromContext(tx.Statement.Context)
		if err := lockTenantCreates(tx, tenant, "active_rules"); err != nil {
			return err
		}
	}
	var n int64
	if err := tx.Model(&roomFence{}).Where("token = ?", token).Count(&n).Error; err != nil {
		return err
	}
	if n != 0 {
		return errBuildingFence
	}
	return nil
}

func (api *Api) retireRoomFence(ctx context.Context, r roomTarget, token string) error {
	if err := api.roomWriter(ctx); err != nil {
		return err
	}
	_, err := api.deleteGeoFence(ctx, token, &r)
	return err
}

func (r roomTarget) release(tx *gorm.DB, b *Building, f *GeoFence, w *fenceWrite, enabled bool) error {
	owner, err := roomBinding(tx, b.ID, r.key)
	if err != nil {
		return err
	}
	if owner.Token != f.Token || owner.FenceId == nil || *owner.FenceId != f.ID || !zoneKind(f.Kind()) {
		return ErrBuildingConflict
	}
	if err := w.confirm(tx, enabled, f.Token, f); err != nil {
		return err
	}
	return tx.Model(owner).Where("token = ?", f.Token).Updates(map[string]any{"building_id": nil, "fence_id": nil}).Error
}
