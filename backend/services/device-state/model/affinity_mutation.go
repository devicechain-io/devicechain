// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// ErrAffinityBucketUnowned defers a device mutation to the bucket's current owner.
var ErrAffinityBucketUnowned = errors.New("this device-state pod does not own the device's projection bucket")

// AffinityMutation runs a device mutation on its bucket owner's queue inside
// the PostgreSQL fence transaction.
type AffinityMutation func(context.Context, string, func(*gorm.DB) error) error

// SetAffinityMutation binds the owner's queue before the API is served.
func (api *Api) SetAffinityMutation(mutate AffinityMutation) {
	api.affinityMutation = mutate
}

func (api *Api) AffinityMutationsEnabled() bool {
	return api.affinityMutation != nil
}

func (api *Api) deviceTransaction(ctx context.Context, device string, run func(*gorm.DB) error) error {
	if api.affinityMutation != nil {
		return api.affinityMutation(ctx, device, run)
	}
	return api.RDB.DB(ctx).Transaction(run)
}

func inactivityCandidates(db *gorm.DB, predicate string, args []any) *gorm.DB {
	return db.Model(&DeviceState{}).
		Where("active = ? AND presence_source <> ?", true, PresenceSourceAsserted).
		Where(predicate, args...)
}

func (api *Api) sweepAffinityInactive(ctx context.Context, now time.Time, predicate string, args []any) (int64, error) {
	db := api.RDB.DB(ctx)
	var after uint
	var total int64
	for {
		var candidates []DeviceState
		err := inactivityCandidates(db, predicate, args).Select("id", "tenant_id", "device_token").
			Where("id > ?", after).Order("id ASC").Limit(unreferencedTextBatch).Find(&candidates).Error
		if err != nil || len(candidates) == 0 {
			return total, err
		}
		for _, candidate := range candidates {
			tctx := core.WithTenant(core.WithoutSystemContext(ctx), candidate.TenantId)
			var changed int64
			err := api.deviceTransaction(tctx, candidate.DeviceToken, func(tx *gorm.DB) error {
				res := inactivityCandidates(tx, predicate, args).
					Where("id = ? AND device_token = ?", candidate.ID, candidate.DeviceToken).
					Updates(map[string]any{
						"active":                   false,
						"last_disconnect_time":     sql.NullTime{Time: now, Valid: true},
						"inactivity_alarm_time_v2": sql.NullTime{Time: now, Valid: true},
					})
				changed = res.RowsAffected
				return res.Error
			})
			if errors.Is(err, ErrAffinityBucketUnowned) || errors.Is(err, rdb.ErrTenantPurged) {
				continue
			}
			if err != nil {
				return total, err
			}
			total += changed
		}
		after = candidates[len(candidates)-1].ID
	}
}

func (api *Api) reconcileAffinityTexts(ctx context.Context) (int64, error) {
	db := api.RDB.DB(ctx)
	var after *LatestMeasurementText
	var total int64
	for {
		var candidates []LatestMeasurementText
		q := db.Unscoped().Model(&LatestMeasurementText{}).Select("device_token", "name").
			Where("NOT EXISTS (?)", servingReading(db)).Order("device_token ASC, name ASC").Limit(unreferencedTextBatch)
		if after != nil {
			q = q.Where("device_token > ? OR (device_token = ? AND name > ?)", after.DeviceToken, after.DeviceToken, after.Name)
		}
		if err := q.Find(&candidates).Error; err != nil || len(candidates) == 0 {
			return total, err
		}
		after = &candidates[len(candidates)-1]
		for len(candidates) != 0 {
			token := candidates[0].DeviceToken
			var names []string
			for len(candidates) != 0 && candidates[0].DeviceToken == token {
				names = append(names, candidates[0].Name)
				candidates = candidates[1:]
			}
			var changed int64
			err := api.deviceTransaction(ctx, token, func(tx *gorm.DB) error {
				res := tx.Unscoped().Where("device_token = ? AND name IN ?", token, names).
					Where("NOT EXISTS (?)", servingReading(tx)).Delete(&LatestMeasurementText{})
				changed = res.RowsAffected
				return res.Error
			})
			if errors.Is(err, ErrAffinityBucketUnowned) {
				continue
			}
			if err != nil {
				return total, err
			}
			total += changed
		}
	}
}
