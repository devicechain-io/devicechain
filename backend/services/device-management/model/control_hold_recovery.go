// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/handoff/identity/workload"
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

// DrainControlHoldsForPurge is the DM pre-fence operation for the purge
// coordinator. A prior hold is resolved first. Only CD knows the attempts
// that survived cancellation. A purge seal stays closed through erasure and
// has no Decision. The varchar tenant_id puts every phase in ClassDirect.
func (api *Api) DrainControlHoldsForPurge(ctx context.Context) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return core.ErrNoTenant
	}
	if _, ok := auth.ClaimsFromContext(ctx); ok {
		return errControlDeferred
	}
	if !attributeClaimsEnabled {
		return nil
	}
	if _, nested := api.RDB.DB(ctx).Statement.ConnPool.(gorm.TxCommitter); nested {
		return errControlDeferred
	}
	if err := api.recoverHold(ctx, "", true); err != nil {
		return err
	}
	r := holdRound{api: api}
	req := holdRequest{Operation: holdPurge, Actor: "tenant-purge"}
	err := r.prepare(ctx, func(tx *gorm.DB, now time.Time) error {
		_, err := r.admit(tx, now, req)
		return err
	})
	if err != nil || r.row.RequestID == "" {
		return err
	}
	if r.row.Phase != holdPending {
		return errControlDeferred
	}
	if r.row.Drain != nil {
		return nil
	}
	p, err := r.drain(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w", handoff.PurgeHeldReason, err)
	}
	if err := r.readCoordinates(ctx); err != nil {
		return err
	}
	r.final = true
	r.id = r.row.RequestID
	err = api.runControlClaimTx(ctx, false, func(tx *gorm.DB, now time.Time) error {
		if _, err := r.admit(tx, now, req); err != nil {
			return err
		}
		if err := r.checkPending(tx, p, now); err != nil {
			return err
		}
		raw, err := workload.Canonical(p)
		if err != nil {
			return err
		}
		res := tx.Model(&holdIntent{}).Where("request_id = ? AND phase = ? AND seal = ? AND drain IS NULL", r.id, holdPending, r.row.Seal).Update("drain", raw)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errControlDeferred
		}
		return nil
	})
	if errors.Is(err, errHoldChanged) {
		return api.cancelRefusedHold(ctx, r.row, errHoldCancelled)
	}
	return err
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
