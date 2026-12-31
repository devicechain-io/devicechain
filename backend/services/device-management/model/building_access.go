// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"os"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// BuildingsPreviewEnabled reads the opt-in. A value it does not know refuses to start.
func BuildingsPreviewEnabled(getenv func(string) string) (bool, error) {
	return fleetPreviewEnabled(getenv, "DC_BUILDINGS_PREVIEW")
}

// BuildingV2WritesEnabled gates authoring separately from reading stored plans.
func BuildingV2WritesEnabled(getenv func(string) string) (bool, error) {
	writes, err := fleetPreviewEnabled(getenv, "DC_BUILDINGS_V2_WRITES")
	if err != nil || !writes {
		return false, err
	}
	return BuildingsPreviewEnabled(getenv)
}

// BuildingV2Writes reports whether this pod accepts plans with several floors.
func BuildingV2Writes() bool {
	on, _ := BuildingV2WritesEnabled(os.Getenv)
	return on
}

// BuildingV3WritesEnabled requires the v2 writer rollout first.
func BuildingV3WritesEnabled(getenv func(string) string) (bool, error) {
	writes, err := fleetPreviewEnabled(getenv, "DC_BUILDINGS_V3_WRITES")
	if err != nil || !writes {
		return false, err
	}
	return BuildingV2WritesEnabled(getenv)
}

// BuildingV3Writes reports whether this pod accepts equipment and pipes.
func BuildingV3Writes() bool {
	on, _ := BuildingV3WritesEnabled(os.Getenv)
	return on
}

// BuildingsPreview is independent of the writer census. Earlier pods never
// need to parse a new setting in the shared configuration.
func BuildingsPreview() bool {
	on, _ := BuildingsPreviewEnabled(os.Getenv)
	return on
}

func (Building) DefaultOrder() string { return "buildings.created_at DESC, buildings.token ASC" }

func (api *Api) Buildings(ctx context.Context, page rdb.Pagination) ([]Building, rdb.SearchResultsPagination, error) {
	var rows []Building
	if err := refuseScopedWrite(ctx); err != nil {
		return nil, rdb.SearchResultsPagination{}, err
	}
	pag, err := api.RDB.FindPage(ctx, &Building{}, func(db *gorm.DB) *gorm.DB {
		return db.Omit("draft")
	}, page, &rows)
	return rows, pag, err
}

func (api *Api) BuildingsByToken(ctx context.Context, tokens []string) ([]Building, error) {
	if err := refuseScopedWrite(ctx); err != nil {
		return nil, err
	}
	var rows []Building
	err := rdb.FindByKeys(api.RDB.DB(ctx).Omit("draft"), &rows, "token", tokens)
	return rows, err
}

func (live *PublishedBuildingPlan) Floor() (*planFloor, error) {
	_, ground, err := live.Floors()
	return ground, err
}

// Floors returns the published floors in document order and the ground floor
// from the same validated document.
func (live *PublishedBuildingPlan) Floors() ([]planFloor, *planFloor, error) {
	plan, _, err := readBuildingDocument(live.Version.Document, true)
	if err != nil {
		return nil, nil, err
	}
	return plan.Floors, plan.ground(), nil
}

// Validated plans have exactly one floor at order zero, in any array slot.
func (plan *buildingPlan) ground() *planFloor {
	for i := range plan.Floors {
		if plan.Floors[i].Order == 0 {
			return &plan.Floors[i]
		}
	}
	return nil
}
