// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/handoff"
	"gorm.io/gorm"
)

// Recovery can replay a decision or abandon an expired seal. It never
// manufactures caller authority to commit a pending change.
func (api *Api) recoverHold(ctx context.Context, cancelID string, purge bool) error {
	db := api.passDB(controlFactContext(ctx))
	row, err := outstandingHold(db)
	if err != nil {
		return err
	}
	if row.RequestID == "" || row.RequestID != cancelID && cancelID != "" {
		if cancelID != "" {
			return gorm.ErrRecordNotFound
		}
		return nil
	}
	if api.holds.gate == nil || api.holds.authority == nil {
		return errControlDeferred
	}
	var req holdRequest
	if json.Unmarshal(row.Request, &req) != nil {
		return errControlDeferred
	}
	if cancelID != "" && (!req.visible(ctx) || !req.userIntent() || row.Phase != holdPending && row.Phase != string(handoff.Cancelled)) {
		return gorm.ErrRecordNotFound
	}
	if row.Phase != holdPending {
		return api.deliverHold(ctx, row)
	}
	if row.Drain != nil {
		return nil
	} // Purge is already drained. Never reopen it.
	seal, err := row.decode()
	if err != nil {
		return err
	}
	now, err := controlClaimNow(db)
	if err != nil {
		return err
	}
	if cancelID == "" && (!purge || req.Operation == holdPurge) && now.Before(seal.ValidUntil) && now.Before(seal.Certificate.ValidUntil) {
		return nil
	}
	r := holdRound{api: api, row: row, seal: seal}
	if _, err := r.cancel(ctx); err != nil {
		return err
	}
	return api.deliverHold(ctx, r.row)
}

func (api *Api) CancelPendingControlHold(ctx context.Context, id string) error {
	if !attributeClaimsEnabled || id == "" {
		return gorm.ErrRecordNotFound
	}
	if _, _, err := controlHoldActor(ctx); err != nil {
		return err
	}
	if _, err := auth.AuthorizeScoped(ctx, auth.ControlHold); err != nil {
		return err
	}
	return api.recoverHold(ctx, id, false)
}

// Keep replay history for at least the maximum life of a hold. Never
// prune an unacknowledged terminal decision or a drained purge.
const holdRetention = MaxControlHoldDuration + 24*time.Hour

func (api *Api) pruneHolds(ctx context.Context) error {
	db := api.passDB(controlFactContext(ctx))
	now, err := controlClaimNow(db)
	if err != nil {
		return err
	}
	done := db.Model(&holdIntent{}).Select("request_id").Where("reopened AND phase <> ? AND started_at < ?", holdPending, now.Add(-holdRetention)).
		Order("started_at, request_id").Limit(controlClaimSweepBatch)
	return db.Where("reopened AND request_id IN (?)", done).Delete(&holdIntent{}).Error
}
