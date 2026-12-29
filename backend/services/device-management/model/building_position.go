// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Keep only cache keys until the outer transaction commits.
type positionChanges []positionKey

type positionKey struct {
	tenant string
	id     uint
	token  string
}

func (changes positionChanges) evict(api *Api, ctx context.Context) {
	for _, key := range changes {
		api.evictDeviceCredentials(ctx, key.tenant, key.id)
		api.evictDeviceByToken(ctx, key.token)
	}
}

// Another tool can also write INFERRED. Compare the stored instants under
// the device lock, including when a publication invalidates the point.
func (p Placement) ownsPosition(d *Device, frame planFrame) bool {
	if p.InferredAt == nil || p.SpaceKey == nil || d.InstalledUpdatedAt == nil ||
		derefString(d.InstalledSource) != InstalledSourceInferred ||
		!p.InferredAt.Equal(*d.InstalledUpdatedAt) {
		return false
	}
	// Different clocks can repeat a microsecond. Compare the old point at
	// installed-column precision, just as the import replay check does.
	want := p.project(frame)
	return !installedPositionDiffers(d, &want)
}

func (p Placement) project(frame planFrame) InstalledPositionInput {
	lat, lon, elev := frame.geoFrame().ToGeodetic(geo.Local{
		X: float64(*p.XMm) / 1000, Y: float64(*p.YMm) / 1000, Z: float64(*p.ZMm) / 1000,
	})
	return InstalledPositionInput{Latitude: lat, Longitude: lon, Elevation: &elev}
}

func (changes *positionChanges) write(tx *gorm.DB, d *Device, cols map[string]any) error {
	if err := writeInstalledOnTx(tx, &Device{}, d.ID, cols); err != nil {
		return err
	}
	*changes = append(*changes, positionKey{d.TenantId, d.ID, d.Token})
	return nil
}

func (changes *positionChanges) infer(tx *gorm.DB, d *Device, p *Placement, frame planFrame, owned bool) error {
	p.InferredAt = nil
	if !owned && d.InstalledPosition != (InstalledPosition{}) {
		return nil
	}
	in := p.project(frame)
	if _, err := in.validate(); err != nil {
		return err
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return err
	}
	now = now.UTC().Truncate(time.Microsecond)
	p.InferredAt = &now
	return changes.write(tx, d, in.installedColumns(InstalledSourceInferred, now))
}

func (changes *positionChanges) clear(tx *gorm.DB, d *Device, p Placement, frame planFrame) error {
	if !p.ownsPosition(d, frame) {
		return nil
	}
	return changes.write(tx, d, clearedInstalledColumns())
}

// The building lock protects the pins. Lock the affected devices in ID
// order before checking ownership. An old deleting pod can leave an orphan.
func (changes *positionChanges) clearLost(tx *gorm.DB, lost map[uint]Placement, frame planFrame) error {
	if len(lost) == 0 {
		return nil
	}
	ids := make([]uint, 0, len(lost))
	for id := range lost {
		ids = append(ids, id)
	}
	return rdb.ForEachKeyBatch(ids, func(batch []uint) error {
		var devices []Device
		lock := clause.Locking{Strength: unitLockStrength, Options: "NOWAIT"}
		if err := tx.Clauses(lock).Where("id IN ?", batch).Order("id").Find(&devices).Error; err != nil {
			return err
		}
		for i := range devices {
			d := &devices[i]
			p := lost[d.ID]
			if d.Token == p.DeviceToken {
				if err := changes.clear(tx, d, p, frame); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
