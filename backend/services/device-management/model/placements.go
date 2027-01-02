// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type PlacementRevision struct {
	BuildingId uint
	Version    int32
	Epoch      int64
}

type PlacementEdit struct {
	Target      PlacementRevision
	From        *PlacementRevision // Required only for a move between buildings.
	DeviceId    uint
	DeviceToken string
	UpdatedBy   string
}

type PlacementPoint struct {
	FloorKey string
	SpaceKey string
	XMm      int32
	YMm      int32
	ZMm      int32
}

func (api *Api) PlaceDevice(ctx context.Context, edit PlacementEdit, point PlacementPoint) (int64, error) {
	return api.editPlacement(ctx, edit, &point)
}

func (api *Api) UnplaceDevice(ctx context.Context, edit PlacementEdit) (int64, error) {
	return api.editPlacement(ctx, edit, nil)
}

// ErrPlacedElsewhere refuses to place a device that stands in another building. It
// does not say which: reading the same plan again would never help the caller.
var ErrPlacedElsewhere = &placedElsewhereError{}

type placedElsewhereError struct{}

func (*placedElsewhereError) Error() string {
	return "this device is on the plan of another building; take it off that plan first"
}

func (*placedElsewhereError) Extensions() map[string]any {
	return map[string]any{"code": "DEVICE_PLACED_ELSEWHERE"}
}

// The building lock serializes all changes to its pins, including publication.
// A device can be absent from both buildings, so recheck ownership under its row lock.
func (api *Api) editPlacement(ctx context.Context, edit PlacementEdit, point *PlacementPoint) (int64, error) {
	if err := refuseScopedWrite(ctx); err != nil {
		return 0, err
	}
	target := edit.Target
	source := target
	if edit.From != nil {
		source = *edit.From
		if point == nil || source.BuildingId == target.BuildingId {
			return 0, ErrBuildingConflict
		}
	}
	var changes positionChanges
	db := api.RDB.DB(ctx)
	err := unitTransaction(db, func(tx *gorm.DB) error {
		changes = nil // Discard evictions from rolled-back attempts.
		if _, err := boundUnitWaits(tx); err != nil {
			return err
		}
		revisions := []PlacementRevision{target}
		if edit.From != nil {
			revisions = append(revisions, source)
			if source.BuildingId < target.BuildingId {
				revisions[0], revisions[1] = source, target
			}
		}
		for _, expected := range revisions {
			b, err := rdb.LockPinned[Building](tx, expected.BuildingId, "UPDATE")
			if err != nil {
				return err
			}
			if b.PublishedVersion == nil || *b.PublishedVersion != expected.Version || b.PlacementEpoch != expected.Epoch {
				return ErrBuildingConflict
			}
		}
		device, err := readLockedDevice(tx, edit.DeviceToken, true)
		if err != nil {
			return err
		}
		if device.ID != edit.DeviceId {
			return ErrBuildingConflict
		}
		var p Placement
		if err := tx.Where("device_id = ?", device.ID).Limit(1).Find(&p).Error; err != nil {
			return err
		}
		if p.ID != 0 && p.BuildingId != target.BuildingId && point != nil && edit.From == nil {
			return ErrPlacedElsewhere
		}
		if p.ID != 0 && (p.BuildingId != source.BuildingId || p.DeviceToken != device.Token) {
			return ErrBuildingConflict
		}
		if p.ID == 0 && (point == nil || edit.From != nil) {
			return ErrBuildingConflict
		}
		if point == nil && p.InferredAt != nil {
			plan, err := placementPlan(tx, source)
			if err != nil {
				return err
			}
			if err := changes.clear(tx, device, p, plan); err != nil {
				return err
			}
		}
		err = changePins(tx, []uint{device.ID}, edit.UpdatedBy, point == nil, func() ([]Placement, error) {
			if point == nil {
				return []Placement{p}, tx.Delete(&p).Error
			}
			err := changes.writePlacement(tx, device, edit, point, &p)
			return []Placement{p}, err
		})
		if err != nil {
			return err
		}
		for _, rev := range revisions {
			if err := advancePlacementEpoch(tx, rev.BuildingId); err != nil {
				return err
			}
		}
		return nil
	}, readCommittedTx(db)...)
	if err != nil {
		return 0, err
	}
	changes.evict(api, ctx)
	return target.Epoch + 1, nil
}

func placementPlan(tx *gorm.DB, target PlacementRevision) (*buildingPlan, error) {
	var v BuildingVersion
	if err := buildingVersion(tx, target.BuildingId, target.Version, &v); err != nil {
		return nil, err
	}
	plan, _, err := readBuildingDocument(v.Document, true)
	return plan, err
}

func (changes *positionChanges) writePlacement(tx *gorm.DB, device *Device, edit PlacementEdit, point *PlacementPoint, p *Placement) error {
	target := edit.Target
	plan, err := placementPlan(tx, target)
	if err != nil {
		return err
	}
	previous := plan
	if edit.From != nil && p.InferredAt != nil {
		previous, err = placementPlan(tx, *edit.From)
		if err != nil {
			return err
		}
	}
	owned := p.ownsPosition(device, previous)
	p.DeviceId, p.DeviceToken = edit.DeviceId, edit.DeviceToken
	p.FloorKey, p.SpaceKey = point.FloorKey, &point.SpaceKey
	p.XMm, p.YMm, p.ZMm = &point.XMm, &point.YMm, &point.ZMm
	p.UpdatedBy = edit.UpdatedBy
	if !p.fits(plan) {
		return errors.New("point outside published room")
	}
	if p.BuildingId != target.BuildingId {
		var count int64
		if err := tx.Model(&Placement{}).Where("building_id = ?", target.BuildingId).Count(&count).Error; err != nil {
			return err
		}
		if count >= 2000 {
			return limit.Exceeded("building placements", int(count)+1, 2000)
		}
		p.BuildingId = target.BuildingId
	}
	if err := changes.infer(tx, device, p, plan, owned); err != nil {
		return err
	}
	if p.ID == 0 {
		return tx.Create(p).Error
	}
	// Include a nil stamp when an independent writer took over.
	return tx.Model(p).Select("BuildingId", "FloorKey", "SpaceKey", "XMm", "YMm", "ZMm",
		"UpdatedBy", "InferredAt", "UpdatedAt").Updates(p).Error
}

func (p Placement) fits(plan *buildingPlan) bool {
	floor := plan.floor(p.FloorKey)
	if floor == nil || *p.ZMm < 0 || float64(*p.ZMm)/1000 > floor.Height {
		return false
	}
	for _, room := range floor.Rooms {
		if room.Key == *p.SpaceKey {
			return room.contains(float64(*p.XMm)/1000, float64(*p.YMm)/1000)
		}
	}
	return false
}

// Epoch changes do not consume the draft edit timestamp.
func advancePlacementEpoch(tx *gorm.DB, id uint) error {
	return tx.Model(&Building{}).Where("id = ?", id).
		UpdateColumn("placement_epoch", gorm.Expr("placement_epoch + 1")).Error
}

func (changes *positionChanges) reconcileBuildingPlacements(tx *gorm.DB, b *Building, previous []byte, plan *buildingPlan, actor string) error {
	var pins []Placement
	if err := tx.Where("building_id = ? AND space_key IS NOT NULL", b.ID).Find(&pins).Error; err != nil {
		return err
	}
	if len(pins) == 0 {
		_, err := plan.bindingDevices(tx, requireLive, nil)
		return err
	}
	old, _, err := readBuildingDocument(previous, true)
	if err != nil {
		return err
	}
	var lost []uint
	affected := make(map[uint]Placement)
	for _, p := range pins {
		prior := old.floor(p.FloorKey)
		if prior == nil {
			return ErrBuildingConflict
		}
		if !p.fits(plan) {
			lost = append(lost, p.DeviceId)
		} else if p.InferredAt == nil || (old.Frame == plan.Frame && prior.Z == plan.floor(p.FloorKey).Z) {
			continue
		}
		if p.InferredAt != nil {
			affected[p.DeviceId] = p
		}
	}
	if err := changes.reconcilePositions(tx, affected, old, plan); err != nil {
		return err
	}
	if len(lost) == 0 && len(affected) == 0 {
		return nil
	}
	ground := plan.ground()
	if len(lost) != 0 {
		err = changePins(tx, lost, actor, false, func() ([]Placement, error) {
			var pins []Placement
			err := rdb.ForEachKeyBatch(lost, func(ids []uint) error {
				var changed []Placement
				err := tx.Model(&changed).Clauses(clause.Returning{}).Where("device_id IN ?", ids).Updates(map[string]any{
					"floor_key": ground.Key, "space_key": nil, "x_mm": nil, "y_mm": nil, "z_mm": nil, "inferred_at": nil, "updated_by": actor,
				}).Error
				pins = append(pins, changed...)
				return err
			})
			return pins, err
		})
	}
	if err != nil {
		return err
	}
	return advancePlacementEpoch(tx, b.ID)
}

// Discover the parent before the device lock. A concurrent first pin or
// transfer to a different parent forces the existing delete retry to start over.
func lockPlacementParent(tx *gorm.DB, id uint) (uint, error) {
	var p Placement
	if err := tx.Select("building_id").Where("device_id = ?", id).Limit(1).Find(&p).Error; err != nil || p.BuildingId == 0 {
		return 0, err
	}
	_, err := rdb.LockPinned[Building](tx, p.BuildingId, "UPDATE")
	return p.BuildingId, err
}

func deleteDevicePlacement(tx *gorm.DB, id, locked uint) error {
	// The caller now holds the device lock. Recheck the parent before
	// touching history, even when discovery found no pin.
	var p Placement
	if err := tx.Where("device_id = ?", id).Limit(1).Find(&p).Error; err != nil {
		return err
	}
	if p.BuildingId != locked {
		return errDevicesBusy
	}
	if locked == 0 {
		return nil
	}
	err := changePins(tx, []uint{id}, configurationActor(tx.Statement.Context), true, func() ([]Placement, error) {
		return []Placement{p}, tx.Delete(&p).Error
	})
	if err != nil {
		return err
	}
	return advancePlacementEpoch(tx, locked)
}
