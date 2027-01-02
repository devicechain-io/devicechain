// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"context"

	"github.com/devicechain-io/dc-event-management/internal/parquetstore"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

type Worker struct {
	*core.PeriodicTask
	api          *model.Api
	pod          *Pod
	Pressure     func() bool
	Destinations model.ParquetDestinations
	open         func(model.ParquetDestinations, model.ParquetDestination) (*parquetstore.Client, error)
	store        objectStore
}

type export struct {
	*Turn
	model.ParquetClaims
	api     *model.Api
	pin     model.ParquetRun
	store   objectStore
	prefix  string
	markers []model.ParquetMarker
	replay  model.ParquetReplay
}

func (x *export) loadMarkers() error {
	var loaded []model.ParquetMarker
	var after *int64
	for {
		var ids []int64
		err := x.State(func(context.Context) error {
			return x.pin.BatchPage(x.DB, after).Pluck("batch_id", &ids).Error
		})
		if err != nil {
			return err
		}
		err = rdb.ForEachKeyBatch(ids, func(batch []int64) error {
			return x.State(func(context.Context) error {
				var markers []model.ParquetMarker
				q := x.DB.Where("tenant_id = ? AND export_id = ?", x.tenant, x.pin.ExportID)
				if err := model.ParquetBatchKeys(q, batch).Order("batch_id").Find(&markers).Error; err != nil {
					return err
				}
				if len(markers) != len(batch) {
					return ErrHold
				}
				loaded = append(loaded, markers...)
				return nil
			})
		})
		if err != nil {
			return err
		}
		if len(ids) < rdb.KeyBatchSize {
			break
		}
		after = &ids[len(ids)-1]
	}
	if len(loaded) == 0 {
		return ErrHold
	}
	x.markers = loaded
	return nil
}

func (x *export) runDB() *gorm.DB {
	return x.DB.Where("tenant_id = ? AND run_id = ?", x.tenant, x.pin.RunID)
}
