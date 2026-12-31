// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrBuildingPictureUnavailable = errors.New("building picture is unavailable or has different dimensions")

func lockBuildingEdit(tx *gorm.DB, token, expectedUpdatedAt string) (*Building, error) {
	b, err := lockBuilding(tx, token)
	if err != nil {
		return nil, err
	}
	if err := rdb.RefuseIfMoved(b.UpdatedAt, &expectedUpdatedAt, ErrBuildingConflict); err != nil {
		return nil, err
	}
	// Check the locked draft too. A plain replacement could erase equipment.
	if err := checkStoredPlanAccess(tx.Statement.Context, b.Draft); err != nil {
		return nil, err
	}
	return b, nil
}

// Reuse the frozen frame even when its revision has aged out of history.
func checkBuildingVersion(tx *gorm.DB, b *Building, raw []byte) (*buildingPlan, error) {
	plan, err := publicationPlan(tx, raw)
	if err != nil {
		return nil, err
	}
	return plan, lockPlanReferences(tx, b, plan)
}

func publicationPlan(tx *gorm.DB, raw []byte) (*buildingPlan, error) {
	plan, _, err := readBuildingDocument(raw, true)
	if err != nil {
		return nil, err
	}
	if err := plan.checkPositions(tx.Statement.Context); err != nil {
		return nil, err
	}
	if err := plan.checkWrite(); err != nil {
		return nil, err
	}
	return plan, nil
}

func lockPlanFrame(tx *gorm.DB, b *Building, plan *buildingPlan) (*LocalFrame, error) {
	frame, err := rdb.LockPinned[LocalFrame](tx, b.FrameId, "SHARE")
	if err != nil {
		return nil, err
	}
	if plan.Frame.ID != fmt.Sprint(frame.ID) || plan.Frame.Token != frame.Token {
		return nil, ErrBuildingConflict
	}
	return frame, nil
}

func lockPlanReferences(tx *gorm.DB, b *Building, plan *buildingPlan) error {
	if _, err := lockPlanFrame(tx, b, plan); err != nil {
		return err
	}
	if err := lockBuildingAreas(tx, plan); err != nil {
		return err
	}
	if err := lockBuildingPictures(tx, b.ID, plan); err != nil {
		return err
	}
	return nil
}

func lockBuildingPictures(tx *gorm.DB, buildingID uint, plan *buildingPlan) error {
	tokens := make([]string, 0, len(plan.Floors))
	for _, floor := range plan.Floors {
		tokens = append(tokens, floor.Backdrop.PictureToken)
	}
	var ready []BuildingPicture
	q := tx.Clauses(clause.Locking{Strength: "SHARE"}).
		Select("token", "width_px", "height_px").
		Where("building_id = ? AND status = 'READY'", buildingID).Order("id")
	if err := rdb.FindByKeys(q, &ready, "token", tokens); err != nil {
		return err
	}
	byToken := make(map[string]BuildingPicture, len(ready))
	for _, pic := range ready {
		byToken[pic.Token] = pic
	}
	// A shared picture must match every calibration that names it.
	for _, floor := range plan.Floors {
		want := floor.Backdrop
		pic, ok := byToken[want.PictureToken]
		if !ok || int(pic.WidthPx) != want.WidthPx || int(pic.HeightPx) != want.HeightPx {
			return ErrBuildingPictureUnavailable
		}
	}
	return nil
}

// PublishBuilding consumes the edit timestamp so a replay cannot publish twice.
func (api *Api) PublishBuilding(ctx context.Context, token, expectedUpdatedAt string, expectedEpoch int64, publishedBy string, approvals ...ZoneConfirmation) (*BuildingVersion, error) {
	if approvals != nil && !api.RoomFencesPreview() {
		return nil, ErrFeatureOff
	}
	return api.publishBuilding(ctx, token, expectedUpdatedAt, expectedEpoch, publishedBy, approvals)
}

func (api *Api) publishBuilding(ctx context.Context, token, expectedUpdatedAt string, expectedEpoch int64, publishedBy string, approvals []ZoneConfirmation) (*BuildingVersion, error) {
	if err := refuseScopedWrite(ctx); err != nil {
		return nil, err
	}
	caps := geoFenceCapsNotNeeded()
	if len(approvals) > 0 {
		caps = api.geoFenceCaps(ctx)
	}
	var minted *GeoFenceSetVersion
	var v BuildingVersion
	var changes positionChanges
	db := api.RDB.DB(ctx)
	err := db.Transaction(func(tx *gorm.DB) error {
		b, err := lockBuildingEdit(tx, token, expectedUpdatedAt)
		if err != nil {
			return err
		}
		if b.PlacementEpoch != expectedEpoch {
			return ErrBuildingConflict
		}
		// Allocate from immutable history under the parent lock.
		// Rollback only changes the draft. The latest version holds the
		// old elevations needed to verify ownership before reprojecting.
		var previous BuildingVersion
		if err := tx.Where("building_id = ?", b.ID).Select("version", "document").
			Order("version DESC").Limit(1).Find(&previous).Error; err != nil {
			return err
		}
		if b.PublishedVersion != nil && *b.PublishedVersion != previous.Version {
			return ErrBuildingConflict
		}
		if previous.Version == math.MaxInt32 {
			return errors.New("building version limit reached")
		}
		plan, err := publicationPlan(tx, b.Draft)
		if err != nil {
			return err
		}
		write, set, err := api.publishRooms(tx, b, plan, approvals, caps)
		if err != nil {
			return err
		}
		minted = set
		if err := lockPlanReferences(tx, b, plan); err != nil {
			return err
		}
		v = BuildingVersion{BuildingId: b.ID, Version: previous.Version + 1, Document: b.Draft, PublishedBy: publishedBy}
		if err := tx.Create(&v).Error; err != nil {
			return err
		}
		if err := replaceBuildingSpaces(tx, &v, plan.Floors); err != nil {
			return err
		}
		if err := changes.reconcileBuildingPlacements(tx, b, previous.Document, plan, publishedBy); err != nil {
			return err
		}
		if err := rdb.UpdateIfUnmoved(tx, b, b.UpdatedAt, map[string]any{"published_version": v.Version}, ErrBuildingConflict); err != nil {
			return err
		}
		return write.finish(tx, trimBuildingHistory(tx, &v))
	}, readCommittedTx(db)...)
	if err != nil {
		return nil, err
	}
	api.announceMintedGeoFenceSet(ctx, minted)
	changes.evict(api, ctx)
	return &v, nil
}

// The publisher still holds the parent lock. Only retained rows count,
// even when a restore left gaps in the publication numbers.
func trimBuildingHistory(tx *gorm.DB, live *BuildingVersion) error {
	const retained = 1000
	if live.Version <= retained {
		return nil
	}
	var count int64
	if err := tx.Model(&BuildingVersion{}).Where("building_id = ?", live.BuildingId).Count(&count).Error; err != nil || count <= retained {
		return err
	}
	rooms := tx.Model(&BuildingSpace{}).Select("version").Where("building_id = ?", live.BuildingId)
	var oldest BuildingVersion
	if err := tx.Select("id").Where("building_id = ? AND version <> ?", live.BuildingId, live.Version).
		Where("version NOT IN (?)", rooms).Order("version").Take(&oldest).Error; err != nil {
		return err
	}
	return tx.Delete(&oldest).Error
}

func buildingVersion(tx *gorm.DB, id uint, number int32, v *BuildingVersion) error {
	return tx.Where("building_id = ? AND version = ?", id, number).First(v).Error
}

// RollbackBuilding only replaces the draft. Publishing it appends a version.
func (api *Api) RollbackBuilding(ctx context.Context, token string, number int32, expectedUpdatedAt string) (*Building, error) {
	if err := refuseScopedWrite(ctx); err != nil {
		return nil, err
	}
	var saved Building
	db := api.RDB.DB(ctx)
	err := db.Transaction(func(tx *gorm.DB) error {
		b, err := lockBuildingEdit(tx, token, expectedUpdatedAt)
		if err != nil {
			return err
		}
		var v BuildingVersion
		if err := buildingVersion(tx, b.ID, number, &v); err != nil {
			return err
		}
		plan, err := checkBuildingVersion(tx, b, v.Document)
		if err != nil {
			return err
		}
		draft, err := plan.unbindMissing(tx, v.Document, restoreDraft)
		if err != nil {
			return err
		}
		if err := rdb.UpdateIfUnmoved(tx, b, b.UpdatedAt, map[string]any{"draft": draft}, ErrBuildingConflict); err != nil {
			return err
		}
		return tx.First(&saved, b.ID).Error
	}, readCommittedTx(db)...)
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

func (api *Api) BuildingVersions(ctx context.Context, token string, page *VersionListArgs) ([]BuildingVersion, error) {
	b, err := api.buildingByToken(ctx, token, false)
	if err != nil {
		return nil, err
	}
	limit, offset, err := page.window()
	if err != nil {
		return nil, err
	}
	var versions []BuildingVersion
	err = api.RDB.DB(ctx).Where("building_id = ?", b.ID).Omit("document").
		Order("version DESC").Limit(limit).Offset(offset).Find(&versions).Error
	return versions, err
}

func (api *Api) BuildingVersion(ctx context.Context, token string, number int32) (*BuildingVersion, error) {
	b, err := api.buildingByToken(ctx, token, false)
	if err != nil {
		return nil, err
	}
	var v BuildingVersion
	if err := buildingVersion(api.RDB.DB(ctx), b.ID, number, &v); err != nil {
		return nil, err
	}
	if err := checkStoredPlanAccess(ctx, v.Document); err != nil {
		return nil, err
	}
	return &v, nil
}
