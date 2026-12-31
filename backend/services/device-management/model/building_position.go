// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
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
func (p Placement) ownsPosition(d *Device, plan *buildingPlan) bool {
	if p.InferredAt == nil || p.SpaceKey == nil || d.InstalledUpdatedAt == nil ||
		derefString(d.InstalledSource) != InstalledSourceInferred ||
		!p.InferredAt.Equal(*d.InstalledUpdatedAt) {
		return false
	}
	// Different clocks can repeat a microsecond. Compare the old point at
	// installed-column precision, just as the import replay check does.
	want, err := p.project(plan)
	return err == nil && !installedPositionDiffers(d, &want)
}

func (p Placement) project(plan *buildingPlan) (InstalledPositionInput, error) {
	floor := plan.floor(p.FloorKey)
	if floor == nil {
		return InstalledPositionInput{}, ErrBuildingConflict
	}
	lat, lon, elev := plan.Frame.geoFrame().ToGeodetic(geo.Local{
		X: float64(*p.XMm) / 1000, Y: float64(*p.YMm) / 1000, Z: floor.Z + float64(*p.ZMm)/1000,
	})
	return InstalledPositionInput{Latitude: lat, Longitude: lon, Elevation: &elev}, nil
}

func (changes *positionChanges) write(tx *gorm.DB, d *Device, cols map[string]any) error {
	if err := writeInstalledOnTx(tx, &Device{}, d.ID, cols); err != nil {
		return err
	}
	*changes = append(*changes, positionKey{d.TenantId, d.ID, d.Token})
	return nil
}

func (changes *positionChanges) infer(tx *gorm.DB, d *Device, p *Placement, plan *buildingPlan, owned bool) error {
	p.InferredAt = nil
	if !owned && d.InstalledPosition != (InstalledPosition{}) {
		return nil
	}
	in, err := p.project(plan)
	if err != nil {
		return err
	}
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

func (changes *positionChanges) clear(tx *gorm.DB, d *Device, p Placement, plan *buildingPlan) error {
	if !p.ownsPosition(d, plan) {
		return nil
	}
	return changes.write(tx, d, clearedInstalledColumns())
}
