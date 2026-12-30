// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

var errDraftFrameMoved = &InvalidArgumentError{Msg: "the local frame moved. Run refreshBuildingFrame and previewBuildingPublication again",
	Reason: "FRAME_MOVED"}

type roomChange struct {
	ZoneConfirmation
	Key, Geometry string
	fence         *GeoFence
}

// ReviewRoomFences returns only replacements, ordered by the stable fence ID.
func (api *Api) ReviewRoomFences(ctx context.Context, token, stamp string) ([]roomChange, error) {
	if err := api.roomWriter(ctx, token); err != nil {
		return nil, err
	}
	var changes []roomChange
	err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(ctx context.Context, tx *gorm.DB) error {
		var b Building
		if err := tx.Where("token = ?", token).First(&b).Error; err != nil {
			return err
		}
		if err := rdb.RefuseIfMoved(b.UpdatedAt, &stamp, ErrBuildingConflict); err != nil {
			return err
		}
		plan, err := publicationPlan(tx, b.Draft)
		if err != nil {
			return err
		}
		changes, err = roomChanges(tx, &b, plan, false)
		if err != nil || len(changes) == 0 {
			return err
		}
		var live LocalFrame
		if err := tx.First(&live, b.FrameId).Error; err != nil {
			return err
		}
		if fmt.Sprint(live.ID) != plan.Frame.ID || live.Token != plan.Frame.Token {
			return ErrBuildingConflict
		}
		if live.Revision != plan.Frame.Revision {
			return errDraftFrameMoved
		}
		return nil
	})
	return changes, err
}

// The parent lock excludes binding and retirement. Pin all fences in ID order
// before active_rules, then take the live frame before publication's SHARE lock.
func roomChanges(tx *gorm.DB, b *Building, plan *buildingPlan, writing bool) ([]roomChange, error) {
	if b.PublishedVersion == nil {
		return nil, nil
	}
	owners, err := roomOwners(tx, b.ID)
	if err != nil {
		return nil, err
	}
	var changes []roomChange
	for _, owner := range owners {
		raw, err := plan.roomPrism(owner.SpaceKey)
		if err != nil {
			return nil, err
		}
		if owner.FenceId == nil {
			return nil, ErrBuildingConflict
		}
		f := new(GeoFence)
		if writing {
			f, err = rdb.LockPinned[GeoFence](tx, *owner.FenceId, "UPDATE")
		} else {
			err = tx.First(f, *owner.FenceId).Error
		}
		if err != nil {
			return nil, err
		}
		if f.Token != owner.Token {
			return nil, ErrBuildingConflict
		}
		stored, _, err := canonicalZone(string(f.Geometry), nil)
		if err != nil {
			return nil, err
		}
		if stored == raw {
			continue
		}
		frame := plan.Frame
		changes = append(changes, roomChange{Key: owner.SpaceKey, Geometry: raw, fence: f,
			ZoneConfirmation: ZoneConfirmation{FenceToken: f.Token, GeometryDigest: GeoFenceGeometryHash([]byte(raw)),
				FrameId: frame.ID, FrameToken: frame.Token, FrameRevision: frame.Revision}})
	}
	if len(changes) > 0 {
		version, err := currentFenceSetVersion(tx)
		if err != nil {
			return nil, err
		}
		for i := range changes {
			changes[i].FenceSetVersion = version
		}
	}
	return changes, nil
}

func (api *Api) publishRooms(tx *gorm.DB, b *Building, plan *buildingPlan, approvals []ZoneConfirmation, caps geoFenceCapsAttempt) (fenceWrite, *GeoFenceSetVersion, error) {
	var write fenceWrite
	changes, err := roomChanges(tx, b, plan, true)
	if err != nil {
		return write, nil, err
	}
	if len(changes) > 0 && !api.RoomFencesPreview() {
		return write, nil, ErrFeatureOff
	}
	if len(approvals) != len(changes) {
		return write, nil, errors.New("confirm all changed room fences")
	}
	if len(changes) == 0 {
		return write, nil, nil
	}
	ctx := tx.Statement.Context
	if err := api.roomWriter(ctx, ""); err != nil {
		return write, nil, err
	}
	for i, change := range changes {
		a := approvals[i]
		if a.FenceSetVersion != change.FenceSetVersion {
			return write, nil, errors.New("stale fence-set version")
		}
		if a.FrameId == change.FrameId && a.FrameRevision != change.FrameRevision {
			return write, nil, &InvalidArgumentError{Msg: "run previewBuildingPublication again to confirm the refreshed frame"}
		}
		if a != change.ZoneConfirmation {
			return write, nil, ErrBuildingConflict
		}
		write = fenceWrite{geometry: change.Geometry, zone: true}
		if err := write.confirm(tx.WithContext(WithZoneConfirmation(ctx, &a)), api.Zones3D, change.FenceToken, change.fence); err != nil {
			if errors.Is(err, errZoneFrameChanged) {
				return write, nil, errDraftFrameMoved
			}
			return write, nil, err
		}
		edit := &GeoFenceUpdateRequest{Geometry: dcgraphql.OptionalStringOf(write.geometry)}
		if err := api.applyFenceEdit(tx, change.fence, edit, write, caps); err != nil {
			return write, nil, err
		}
	}
	minted, err := api.mintGeoFenceSetVersion(tx, time.Now(), caps, write.approval)
	return write, minted, err
}
