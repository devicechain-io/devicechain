// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"context"
	"crypto/sha256"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/parquetfile"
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

// retryStep waits two minutes, plus jitter, after every failed turn.
const retryStep = 2

var errRetry = errors.New("Parquet turn deferred")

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

func (x *export) park(cause error) error {
	var large *model.MeasurementTooLarge
	var invalid *parquetfile.ReadingError
	if errors.Is(cause, ErrHold) || errors.Is(cause, model.ErrParquetPart) || errors.As(cause, &large) || errors.As(cause, &invalid) {
		if err := x.Transition(x.pin, model.ParquetRunHold, nil, "CONFLICT"); err != nil {
			return err
		}
		return ErrHold
	}
	now, err := rdb.WallNow(x.DB, time.Now)
	if err != nil {
		return err
	}
	// Epoch also counts healthy turns, so it cannot serve as a failure step.
	retry := now.UTC().Add(RetryDelay(retryStep, rand.Float64()))
	if err := x.Transition(x.pin, model.ParquetRunActive, &retry, "TRANSIENT"); err != nil {
		return err
	}
	return cause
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

func (x *export) publish(p model.ParquetProgress) error {
	if p.RootKey == "" {
		if err := x.Read(func(ctx context.Context) error { return x.api.BalanceParquet(ctx, x.pin) }); err != nil {
			return err
		}
	}
	for {
		root, index, err := x.FreezeRoot(x.pin, parquetfile.EncoderVersion)
		if errors.Is(err, model.ErrParquetBalanceConflict) {
			return ErrHold
		}
		if err != nil {
			return err
		}
		if index == nil {
			err := x.Deliver(x.store, x.prefix+root.RootKey, root.RootLength, root.RootSHA256,
				func(context.Context) ([]byte, bool, error) { return root.RootBytes, false, nil })
			if err != nil {
				return err
			}
			err = x.Settle(x.pin, root.RootKey, sha256.Sum256(root.RootBytes), root.RootLength)
			if errors.Is(err, model.ErrParquetBalanceConflict) {
				return ErrHold
			}
			return err
		}
		sum := sha256.Sum256(index.Data)
		if err := x.Deliver(x.store, x.prefix+index.Key, int64(len(index.Data)), sum[:],
			func(context.Context) ([]byte, bool, error) { return index.Data, false, nil }); err != nil {
			return err
		}
		if err := x.CheckpointIndex(x.pin, *index); err != nil {
			return err
		}
	}
}
