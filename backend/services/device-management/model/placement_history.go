// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PlacementInterval covers [ValidFrom, ValidTo). Removed records an observed
// absence. A pin without a room still belongs to its building.
type PlacementInterval struct {
	rdb.TenantScoped
	ID          uint
	TenantEpoch time.Time
	BuildingId  uint
	DeviceId    uint
	DeviceToken string
	FloorKey    string
	SpaceKey    *string
	XMm         *int32 `gorm:"column:x_mm"`
	YMm         *int32 `gorm:"column:y_mm"`
	ZMm         *int32 `gorm:"column:z_mm"`
	Actor       string
	Removed     bool
	ValidFrom   time.Time `gorm:"check:ck_pin_interval,valid_to IS NULL OR valid_to >= valid_from"`
	ValidTo     *time.Time
}

func (PlacementInterval) TableName() string    { return "building_placement_history" }
func (PlacementInterval) DefaultOrder() string { return "building_placement_history.id DESC" }

var placementNow = time.Now

func placementClock(tx *gorm.DB) (time.Time, time.Time, error) {
	tenant, ok := core.TenantFromContext(tx.Statement.Context)
	if !ok || core.IsSystemContext(tx.Statement.Context) {
		return time.Time{}, time.Time{}, core.ErrNoTenant
	}
	now, err := rdb.WallNow(tx, placementNow)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	live, err := controljournal.EvidenceIncarnation(tx, tenant, now)
	if err == nil && !live.Known {
		return time.Time{}, time.Time{}, rdb.ErrTenantPurged
	}
	return now.UTC(), live.Epoch.UTC(), err
}

// A legacy trigger may already have closed the last interval. Take both
// endpoints across every batch before closing any pins in the publication.
func pinBoundary(tx *gorm.DB, devices []uint, now time.Time) (time.Time, error) {
	err := rdb.ForEachKeyBatch(devices, func(ids []uint) error {
		for _, column := range []string{"valid_from", "valid_to"} {
			var latest []time.Time
			err := tx.Model(&PlacementInterval{}).Where("device_id IN ?", ids).
				Where(column+" > ?", now).Order(column+" DESC").Limit(1).Pluck(column, &latest).Error
			if err != nil {
				return err
			}
			if len(latest) != 0 {
				now = latest[0].UTC()
			}
		}
		return nil
	})
	return now, err
}

// The caller holds the parent locks and, for a first pin, the device lock.
// Close before the legacy trigger runs. Never extend a row already closed
// by that trigger. One boundary serves an entire publication.
func changePins(tx *gorm.DB, devices []uint, actor string, removed bool, change func() ([]Placement, error)) error {
	if len(devices) == 0 || !BuildingsPreview() {
		_, err := change()
		return err
	}
	if err := controljournal.LockCaptureFence(tx); err != nil {
		return err
	}
	now, epoch, err := placementClock(tx)
	if err != nil {
		return err
	}
	now, err = pinBoundary(tx, devices, now)
	if err != nil {
		return err
	}
	err = rdb.ForEachKeyBatch(devices, func(ids []uint) error {
		return tx.Model(&PlacementInterval{}).Where("device_id IN ? AND valid_to IS NULL", ids).
			UpdateColumn("valid_to", now).Error
	})
	if err != nil {
		return err
	}
	pins, err := change()
	if err != nil || len(pins) == 0 {
		return err
	}
	rows := make([]PlacementInterval, len(pins))
	for i, pin := range pins {
		rows[i] = PlacementInterval{
			TenantEpoch: epoch, DeviceId: pin.DeviceId, DeviceToken: pin.DeviceToken,
			BuildingId: pin.BuildingId, Actor: actor, ValidFrom: now, Removed: removed,
		}
		if !removed {
			rows[i].FloorKey, rows[i].SpaceKey = pin.FloorKey, pin.SpaceKey
			rows[i].XMm, rows[i].YMm, rows[i].ZMm = pin.XMm, pin.YMm, pin.ZMm
		}
	}
	return rdb.CreateChunked(tx, &rows).Error
}

// The caller locks the parent before discovering its pins.
func removeBuildingPins(tx *gorm.DB, id uint) error {
	var devices []uint
	if err := tx.Model(&Placement{}).Where("building_id = ?", id).Pluck("device_id", &devices).Error; err != nil || len(devices) == 0 {
		return err
	}
	return changePins(tx, devices, configurationActor(tx.Statement.Context), true, func() ([]Placement, error) {
		var pins []Placement
		err := tx.Clauses(clause.Returning{}).Where("building_id = ?", id).Delete(&pins).Error
		return pins, err
	})
}

const placementRetention = 400 * 24 * time.Hour

// BuildingPlacementsAt uses registry IDs, including retired ones. A missing
// key is unknown, a present nil means absent, and a value is the recorded pin.
func (api *Api) BuildingPlacementsAt(ctx context.Context, building uint, at time.Time, devices []uint) (map[uint]*PlacementInterval, error) {
	if err := refuseScopedWrite(ctx); err != nil {
		return nil, err
	}
	if !BuildingsPreview() || !auth.CanReadInstalledPosition(ctx) {
		return nil, errors.New("placement history unavailable")
	}
	result := make(map[uint]*PlacementInterval)
	err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(_ context.Context, tx *gorm.DB) error {
		now, epoch, err := placementClock(tx)
		if err != nil || at.After(now) || at.Before(now.Add(-placementRetention)) {
			return err
		}
		var rows []PlacementInterval
		q := tx.Where("tenant_epoch = ? AND valid_from <= ? AND (valid_to IS NULL OR valid_to > ?)", epoch, at.UTC(), at.UTC())
		if err := rdb.FindByKeys(q, &rows, "device_id", devices); err != nil {
			return err
		}
		for i := range rows {
			row := &rows[i]
			if _, duplicate := result[row.DeviceId]; duplicate {
				return errors.New("overlapping placement history")
			}
			if row.Removed || row.BuildingId != building {
				result[row.DeviceId] = nil
			} else {
				result[row.DeviceId] = row
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (api *Api) PrunePlacementHistory(ctx context.Context) error {
	now, err := rdb.WallNow(api.RDB.DB(ctx), time.Now)
	if err != nil {
		return err
	}
	cutoff := now.UTC().Add(-placementRetention)
	expired := func(db *gorm.DB) *gorm.DB {
		return db.Where("(valid_to <= ? OR (valid_to IS NULL AND removed AND valid_from < ?))", cutoff, cutoff)
	}
	_, err = api.sweepTenantRows(ctx, &PlacementInterval{}, expired, func(ctx context.Context, _ string, ids []uint) (int64, error) {
		res := expired(api.RDB.DB(ctx)).Where("id IN ?", ids).Delete(&PlacementInterval{})
		return res.RowsAffected, res.Error
	})
	return err
}
