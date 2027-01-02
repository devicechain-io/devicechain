// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrBuildingConflict = rdb.NewStaleWriteError("building")

// CreateBuilding takes a complete plan. The author selects the frame
// incarnation and revision. Only the server supplies its placement.
func (api *Api) CreateBuilding(ctx context.Context, token, name, document string) (*Building, error) {
	if err := refuseScopedWrite(ctx); err != nil {
		return nil, err
	}
	if err := core.ValidateToken(token); err != nil {
		return nil, err
	}
	if !planLabel(&name, 128) {
		return nil, errors.New("invalid building name")
	}
	plan, _, err := decodeBuildingPlan(ctx, []byte(document), false)
	if err != nil {
		return nil, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, core.ErrNoTenant
	}
	b := &Building{Token: token, Name: name}
	db := api.RDB.DB(ctx)
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := lockTenantCreates(tx, tenant, "building"); err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&Building{}).Count(&count).Error; err != nil {
			return err
		}
		if count >= 10000 {
			return errors.New("building limit reached")
		}
		id, err := strconv.ParseUint(plan.Frame.ID, 10, 0)
		if err != nil {
			return err
		}
		frame, err := rdb.LockPinned[LocalFrame](tx, uint(id), "SHARE")
		if err != nil {
			return err
		}
		if frame.Token != plan.Frame.Token || frame.Revision != plan.Frame.Revision {
			return ErrBuildingConflict
		}
		b.FrameId = frame.ID
		plan.pinFrame(frame)
		if b.Draft, err = buildingDraft(tx, plan); err != nil {
			return err
		}
		if err := tx.Create(b).Error; err != nil {
			return err
		}
		return tx.First(b, b.ID).Error
	}, readCommittedTx(db)...)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// lockBuildingAreas locks referenced Areas in ID order through commit. A delete
// that wins first leaves a missing ID even if its token has been reused. The
// refusal names the first room whose link does not hold.
func lockBuildingAreas(tx *gorm.DB, plan *buildingPlan) error {
	type link struct {
		id    uint
		token string
		room  *RoomRefusal
	}
	var links []link
	var ids []uint
	for _, floor := range plan.Floors {
		for _, room := range floor.Rooms {
			a := room.Area
			if a == nil {
				continue
			}
			id, err := strconv.ParseUint(a.ID, 10, 0)
			if err != nil {
				return err
			}
			refusal := &RoomRefusal{Room: room.Key, Reason: RoomArea}
			if plan.SchemaVersion > 1 {
				refusal.Floor = floor.Key
			}
			links = append(links, link{uint(id), a.Token, refusal})
			ids = append(ids, uint(id))
		}
	}
	tokens := make(map[uint]string)
	err := rdb.ForEachKeyBatch(ids, func(batch []uint) error {
		var areas []Area
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id", "token").
			Where("id IN ?", batch).Order("id").Find(&areas).Error; err != nil {
			return err
		}
		for _, area := range areas {
			tokens[area.ID] = area.Token
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, l := range links {
		if token, ok := tokens[l.id]; !ok || token != l.token {
			return l.room
		}
	}
	return nil
}

func (plan *buildingPlan) pinFrame(frame *LocalFrame) {
	plan.Frame.Revision = frame.Revision
	plan.Frame.Latitude = geo.Decimal(frame.Latitude)
	plan.Frame.Longitude = geo.Decimal(frame.Longitude)
	plan.Frame.ElevationMeters = geo.Decimal(frame.ElevationMeters)
	plan.Frame.YawDegrees = geo.Decimal(frame.YawDegrees)
}

func buildingDraft(tx *gorm.DB, plan *buildingPlan) (datatypes.JSON, error) {
	if err := lockBuildingAreas(tx, plan); err != nil {
		return nil, err
	}
	// Recheck the canonical byte limit after substituting the server snapshot.
	raw, err := json.Marshal(plan)
	if err != nil {
		return nil, err
	}
	checked, doc, err := decodeBuildingPlan(tx.Statement.Context, raw, false)
	if err != nil {
		return nil, err
	}
	_, err = checked.bindingDevices(tx, requireLive, nil)
	return doc, err
}

func (api *Api) BuildingByToken(ctx context.Context, token string) (*Building, error) {
	return api.buildingByToken(ctx, token, true)
}

// Metadata and version lookups must not depend on access to the current draft.
func (api *Api) buildingByToken(ctx context.Context, token string, includeDraft bool) (*Building, error) {
	if err := refuseScopedWrite(ctx); err != nil {
		return nil, err
	}
	var b Building
	err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(ctx context.Context, tx *gorm.DB) error {
		if !includeDraft {
			tx = tx.Omit("draft")
		}
		return tx.Where("token = ?", token).First(&b).Error
	})
	if err != nil {
		return nil, err
	}
	if includeDraft {
		if err := checkStoredPlanAccess(ctx, b.Draft); err != nil {
			return nil, err
		}
	}
	return &b, nil
}

func lockBuilding(tx *gorm.DB, token string) (*Building, error) {
	var target Building
	if err := tx.Select("id").Where("token = ?", token).First(&target).Error; err != nil {
		return nil, err
	}
	b, err := rdb.LockPinned[Building](tx, target.ID, "UPDATE")
	if err != nil {
		return nil, err
	}
	if b.Token != token {
		return nil, ErrBuildingConflict
	}
	return b, nil
}

// SaveBuildingDraft preserves the original snapshot even after the revision
// falls out of the frame's bounded history.
func (api *Api) SaveBuildingDraft(ctx context.Context, token, expectedUpdatedAt, document string) (*Building, error) {
	if err := refuseScopedWrite(ctx); err != nil {
		return nil, err
	}
	plan, _, err := decodeBuildingPlan(ctx, []byte(document), false)
	if err != nil {
		return nil, err
	}
	return api.editBuildingDraft(ctx, token, expectedUpdatedAt, plan)
}

// RefreshBuildingFrame takes only the live placement of the draft's original frame.
func (api *Api) RefreshBuildingFrame(ctx context.Context, token, expectedUpdatedAt string) (*Building, error) {
	if err := refuseScopedWrite(ctx); err != nil {
		return nil, err
	}
	return api.editBuildingDraft(ctx, token, expectedUpdatedAt, nil)
}

func (api *Api) editBuildingDraft(ctx context.Context, token, expectedUpdatedAt string, plan *buildingPlan) (*Building, error) {
	var saved Building
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		b, err := lockBuildingEdit(tx, token, expectedUpdatedAt)
		if err != nil {
			return err
		}
		pinned, _, err := readBuildingDocument(b.Draft, false)
		if err != nil {
			return err
		}
		if plan == nil { // Refresh starts from the locked draft, with no client document.
			frame, err := lockPlanFrame(tx, b, pinned)
			if err != nil {
				return err
			}
			plan = pinned
			plan.pinFrame(frame)
		} else {
			if plan.SchemaVersion < pinned.SchemaVersion && !pinned.writesEnabled() {
				return ErrBuildingConflict
			}
			// Locate ground by order even when a basement comes first.
			if pinned.SchemaVersion == 1 && plan.SchemaVersion >= 2 && plan.ground().Key != pinned.ground().Key {
				return &InvalidArgumentError{Msg: fmt.Sprintf("keep the ground floor key when upgrading to plan v%d", plan.SchemaVersion)}
			}
			if plan.Frame.ID != fmt.Sprint(b.FrameId) || plan.Frame.ID != pinned.Frame.ID || plan.Frame.Token != pinned.Frame.Token {
				return ErrBuildingConflict
			}
			if plan.Frame.Revision != pinned.Frame.Revision {
				return &InvalidArgumentError{Msg: "the draft pins a different frame revision. Reload it and use refreshBuildingFrame to take the current placement"}
			}
			plan.Frame = pinned.Frame
		}
		doc, err := buildingDraft(tx, plan)
		if err != nil {
			return err
		}
		if err := rdb.UpdateIfUnmoved(tx, b, b.UpdatedAt, map[string]any{"draft": doc}, ErrBuildingConflict); err != nil {
			return err
		}
		return tx.First(&saved, b.ID).Error
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

// DeleteBuilding releases a never-published draft, including when preview is off.
func (api *Api) DeleteBuilding(ctx context.Context, token, expectedUpdatedAt string) (bool, error) {
	if err := refuseScopedWrite(ctx); err != nil {
		return false, err
	}
	deleted := false
	db := api.RDB.DB(ctx)
	err := db.Transaction(func(tx *gorm.DB) error {
		b, err := lockBuildingEdit(tx, token, expectedUpdatedAt)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if b.PublishedVersion != nil {
			return ErrEntityInUse
		}
		if err := removeBuildingPins(tx, b.ID); err != nil {
			return err
		}
		if err := releaseBuildingPictures(tx, b, 0); err != nil {
			return err
		}
		result := tx.Delete(b)
		deleted = result.RowsAffected == 1
		return result.Error
	}, readCommittedTx(db)...)
	if err == nil && api.BuildingPictureStorage.Store != nil {
		ctx, cancel := context.WithTimeout(ctx, pictureCleanup)
		defer cancel()
		api.BuildingPictureStorage.drainPictures(db.WithContext(ctx))
	}
	return deleted && err == nil, err
}

// The caller holds the Area for UPDATE. A new statement after that lock
// sees drafts committed by every writer whose SHARE lock we waited out.
func refuseBuildingAreaUse(tx *gorm.DB, id uint) error {
	var room BuildingSpace
	err := tx.Select("id").Where("area_id = ?", id).Take(&room).Error
	if err == nil {
		return ErrEntityInUse
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	q := tx.Model(&Building{})
	if tx.Dialector.Name() == "postgres" {
		q = q.Where("draft @> ?::jsonb", fmt.Sprintf(`{"floors":[{"rooms":[{"area":{"id":"%d"}}]}]}`, id))
	} else {
		q = q.Where(`EXISTS (SELECT 1 FROM json_each(draft, '$.floors') AS floor,
			json_each(floor.value, '$.rooms') AS room WHERE json_extract(room.value, '$.area.id') = ?)`, fmt.Sprint(id))
	}
	var found Building
	match := q.Select("id").Limit(1).Find(&found)
	if match.Error != nil {
		return match.Error
	}
	if match.RowsAffected != 0 {
		return ErrEntityInUse
	}
	return nil
}
