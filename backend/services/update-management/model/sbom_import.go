// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-update-management/sbom"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrImportBusy     = errors.New("tenant import in progress")
	ErrImportLost     = errors.New("import lease expired or replaced")
	ErrImportConflict = errors.New("request ID already used for different content")
)

// FeedLease pins the admission across the body read. A completed attempt
// permits only a digest comparison, never a second effect.
type FeedLease struct {
	api     *Api
	op      SBOMOperation
	attempt SBOMImportAttempt
	pinned  *Artifact
}

const FeedRenewal = 20 * time.Second

func (api *Api) feedTx(ctx context.Context, op SBOMOperation, fn func(*gorm.DB, time.Time) error) error {
	if err := api.AuthorizeSBOM(ctx, op); err != nil {
		return err
	}
	if err := api.RefuseDeletedTenant(ctx); err != nil {
		return err
	}
	tenant, _ := core.TenantFromContext(ctx)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ctx, live := rdb.ObserveFreshTenantIncarnation(ctx)
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := controljournal.LockCaptureFence(tx); err != nil {
			return err
		}
		if err := rdb.CheckTenantFence(ctx, tx, tenant); err != nil {
			return err
		}
		if !live.Known {
			return ErrImportLost
		}
		return fn(tx, live.Epoch)
	})
}

// BeginFeed reserves the full streaming allowance even for chunked uploads.
// The partial unique index backs the admission check across all replicas.
func (api *Api) BeginFeed(ctx context.Context, id string) (*FeedLease, error) {
	return api.beginImport(ctx, id, SBOMImport, "feed", sbom.MaxFeedBytes, "")
}

func (api *Api) beginImport(ctx context.Context, id string, op SBOMOperation, kind string, limit int64, token string) (*FeedLease, error) {
	if err := core.ValidateToken(id); err != nil {
		return nil, err
	}
	lease := &FeedLease{api: api, op: op}
	var prior SBOMImportAttempt
	err := api.feedTx(ctx, op, func(tx *gorm.DB, epoch time.Time) error {
		if err := lockTenantArtifacts(ctx, tx); err != nil {
			return err
		}
		if err := api.expireFeed(tx); err != nil {
			return err
		}
		found := tx.Where("request_id = ? OR lease_until IS NOT NULL", id).
			Order("lease_until IS NULL").Limit(1).Find(&prior)
		if found.Error != nil {
			return found.Error
		}
		if prior.LeaseUntil != nil {
			return ErrImportBusy
		}
		if op == SBOMAttach {
			if found.RowsAffected != 0 {
				return ErrImportConflict
			}
			var a Artifact
			if err := tx.Where("token = ?", token).First(&a).Error; err != nil {
				return err
			}
			if !storedArtifact(&a) {
				return ErrPartsConflict
			}
			lease.pinned = &a
		}
		if found.RowsAffected != 0 {
			if !prior.TenantEpoch.Equal(epoch) || prior.Kind != kind {
				return ErrImportConflict
			}
			if prior.BodyDigest != "" {
				return nil
			}
		}
		now, err := rdb.WallNow(tx, api.now)
		if err != nil {
			return err
		}
		claims, _ := auth.ClaimsFromContext(ctx)
		until := now.Add(3 * FeedRenewal)
		prior = SBOMImportAttempt{
			RequestID: id, TenantEpoch: epoch, Kind: kind, Actor: claims.Username,
			StartedAt: now, LeaseID: rand.Text(), LeaseUntil: &until,
			ReservedBytes: limit, State: "reading",
		}
		if found.RowsAffected == 0 {
			return tx.Create(&prior).Error
		}
		retry := tx.Model(&SBOMImportAttempt{}).Where("request_id = ? AND state = ?", id, "interrupted").
			Select("*").Omit("TenantId", "RequestID").Updates(&prior)
		if retry.Error == nil && retry.RowsAffected != 1 {
			return ErrImportLost
		}
		return retry.Error
	})
	lease.attempt = prior
	return lease, err
}

func (l *FeedLease) Replay() bool { return l.attempt.BodyDigest != "" }

// Renew is called between bounded reads. A paused reader cannot revive its lease.
func (l *FeedLease) Renew(ctx context.Context) error {
	if l.Replay() {
		return nil
	}
	return l.update(ctx, "", nil)
}

// Finish stages only a fully read, validated snapshot. An interrupted stream has no digest.
func (l *FeedLease) Finish(ctx context.Context, digest, rejection string, feed *sbom.Feed) (string, error) {
	// A lease for attaching a parts list needs fewer rights. It can only be given back.
	if l.op != SBOMImport && (digest != "" || feed != nil) {
		return "", ErrImportLost
	}
	var stage *SBOMFeedGeneration
	if !l.Replay() && rejection == "" && digest != "" {
		if feed == nil {
			return "", errors.New("missing parsed snapshot")
		}
		var err error
		stage, err = l.stage(ctx, digest, feed)
		if err != nil {
			return "", err
		}
	}
	err := l.update(ctx, digest, func(tx *gorm.DB, now time.Time) (map[string]any, error) {
		state := "activated"
		if stage != nil {
			var err error
			rejection, err = activateFeed(tx, stage, now)
			if err != nil {
				return nil, err
			}
		}
		if rejection != "" {
			state = "rejected"
		}
		if digest == "" {
			state = "interrupted"
		}
		return finished(state, digest, rejection), nil
	})
	if err == nil && l.Replay() {
		rejection = l.attempt.RejectionCode
	}
	return rejection, err
}

// finished ends an attempt and gives its reservation back.
func finished(state, digest, rejection string) map[string]any {
	return map[string]any{
		"lease_until": nil, "reserved_bytes": 0, "state": state,
		"body_digest": digest, "rejection_code": rejection,
	}
}

// Each effect holds the attempt row through commit. A nil change renews the
// deadline. Finishing returns the terminal attempt fields in the same transaction.
func (l *FeedLease) update(ctx context.Context, digest string, effect func(*gorm.DB, time.Time) (map[string]any, error)) error {
	a := l.attempt
	return l.api.feedTx(ctx, l.op, func(tx *gorm.DB, epoch time.Time) error {
		if !epoch.Equal(a.TenantEpoch) {
			return ErrImportLost
		}
		var current SBOMImportAttempt
		row := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
			Where("request_id = ? AND lease_id = ? AND tenant_epoch = ?", a.RequestID, a.LeaseID, epoch).
			Limit(1).Find(&current)
		if row.Error != nil {
			return row.Error
		}
		if row.RowsAffected != 1 {
			return ErrImportLost
		}
		if a.BodyDigest != "" {
			if current.BodyDigest != digest {
				return ErrImportConflict
			}
			return nil
		}
		now, err := l.checkDeadline(tx, current.LeaseUntil)
		if err != nil {
			return err
		}
		var change map[string]any
		if effect != nil {
			change, err = effect(tx, now)
			if err != nil {
				return err
			}
			now, err = l.checkDeadline(tx, current.LeaseUntil)
			if err != nil {
				return err
			}
		}
		if change != nil {
			change["finished_at"] = now // after lock waits and the effect's own writes
		} else {
			change = map[string]any{"lease_until": now.Add(3 * FeedRenewal)}
		}
		return tx.Model(&current).Updates(change).Error
	})
}

func (l *FeedLease) checkDeadline(tx *gorm.DB, until *time.Time) (time.Time, error) {
	now, err := rdb.WallNow(tx, l.api.now)
	if err == nil && (until == nil || !now.Before(*until)) {
		return now, ErrImportLost
	}
	return now, err
}

func (api *Api) expireFeed(db *gorm.DB) error {
	now := rdb.WallNowExpr(db, api.now)
	return db.Model(&SBOMImportAttempt{}).Where("lease_until <= ?", now).
		Updates(map[string]any{"lease_until": nil, "reserved_bytes": 0, "finished_at": now,
			"state": "interrupted", "rejection_code": "lease expired"}).Error
}

// SweepFeedLeases releases expired reservations and removes one bounded
// batch per tenant, including generations left behind by successful switches.
func (api *Api) SweepFeedLeases(ctx context.Context) error {
	if !api.SBOMPreview.Enabled || len(api.SBOMPreview.Tenants) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	selected := slices.Collect(maps.Keys(api.SBOMPreview.Tenants))
	tenants, err := api.RDB.TenantsWithMatching(ctx, &SBOMImportAttempt{}, func(db *gorm.DB) *gorm.DB {
		return db.Where("tenant_id IN ?", selected).
			Where("lease_until <= ?", rdb.WallNowExpr(db, api.now)).Limit(32)
	})
	if err != nil {
		return err
	}
	stale, err := api.RDB.TenantsWithMatching(ctx, &SBOMFeedGeneration{}, func(db *gorm.DB) *gorm.DB {
		return unusedFeed(db).Where("tenant_id IN ?", selected).Limit(32)
	})
	if err != nil {
		return err
	}
	work := slices.Concat(tenants, stale)
	slices.Sort(work)
	_, err = core.ForEachTenant(ctx, slices.Compact(work), func(turn context.Context, tenant string) error {
		if !api.SBOMPreview.Tenants[tenant] {
			return nil
		}
		return api.RDB.DB(rdb.WithAuditActor(turn, "import recovery")).Transaction(func(tx *gorm.DB) error {
			if err := controljournal.LockCaptureFence(tx); err != nil {
				return err
			}
			if err := lockTenantArtifacts(turn, tx); err != nil {
				return err
			}
			if err := api.expireFeed(tx); err != nil {
				return err
			}
			return sweepFeedBatch(tx)
		})
	})
	return err
}
