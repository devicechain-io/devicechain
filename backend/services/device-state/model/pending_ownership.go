// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PendingOwnership is a device ownership-changed fact that arrived before the device's first
// report, kept until that report creates the device's live view (see ApplyDeviceOwnership).
// One row per device: a later fact for the same incarnation replaces it when its precedence
// is strictly later, and a fact for a later incarnation replaces it outright.
//
// It is a table of its own, not a row of device_states, because a device_states row is what
// every projection writer collides with on the device's key — including a writer of the
// previous release, which knows nothing about pending facts — and what every reader serves.
type PendingOwnership struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	// TenantId leads the unique index the fact's upsert arbitrates on: a device token is
	// unique only per tenant. Production never AutoMigrates this struct (the migration
	// creates the table from its own snapshot); the tags are for databases tests build.
	TenantId    string `gorm:"uniqueIndex:idx_pending_ownership_tenant_token,priority:1;not null;size:128"`
	DeviceToken string `gorm:"uniqueIndex:idx_pending_ownership_tenant_token,priority:2;not null;type:varchar(128)"`
	// Incarnation is the fact's device-management row id; NULL for an unstamped fact.
	Incarnation sql.NullInt64 `gorm:"type:bigint"`
	// ScopeAnchors and ScopeAnchorsAt are the stamp and its precedence, exactly as the fact
	// would have written them on the live view (DeviceState).
	ScopeAnchors   rdb.Anchors `gorm:"type:text[]"`
	ScopeAnchorsAt time.Time   `gorm:"not null"`
}

// AuditExempt: like the live view it is waiting for, this is a projection, not a record.
func (PendingOwnership) AuditExempt() bool { return true }

func pendingOwnershipTenant(r *PendingOwnership) *string { return &r.TenantId }

// pendingOwnershipUpsert stages a fact. The guard is ApplyDeviceOwnership's rule for an
// existing parent, plus one thing a parent cannot have: a fact for a LATER incarnation
// replaces a pending one, because no report of the earlier incarnation has arrived for it to
// belong to. A stamped fact also replaces an unstamped one (a producer that sent no
// incarnation): the unstamped fact names no device, so it cannot outrank one that does.
var pendingOwnershipUpsert = rdb.NewColumnUpsert(pendingOwnershipTenant, []string{"tenant_id", "device_token"},
	rdb.Upsert{
		Set: []rdb.Assignment{
			rdb.SetTo("incarnation", "excluded.incarnation"),
			rdb.SetTo("scope_anchors", "excluded.scope_anchors"),
			rdb.SetTo("scope_anchors_at", "excluded.scope_anchors_at"),
			rdb.SetTo("updated_at", "excluded.updated_at"),
		},
		Where: "excluded.incarnation > t.incarnation OR (t.incarnation IS NULL AND excluded.incarnation IS NOT NULL) " +
			"OR (excluded.incarnation IS NOT DISTINCT FROM t.incarnation AND excluded.scope_anchors_at > t.scope_anchors_at)",
	},
	rdb.TimeColumn("created_at", func(r *PendingOwnership) time.Time { return r.CreatedAt }),
	rdb.TimeColumn("updated_at", func(r *PendingOwnership) time.Time { return r.UpdatedAt }),
	rdb.TextColumn("device_token", func(r *PendingOwnership) string { return r.DeviceToken }),
	rdb.NullInt64Column("incarnation", func(r *PendingOwnership) *int64 {
		if !r.Incarnation.Valid {
			return nil
		}
		return &r.Incarnation.Int64
	}),
	rdb.AnchorsColumn("scope_anchors", func(r *PendingOwnership) rdb.Anchors { return r.ScopeAnchors }),
	rdb.TimeColumn("scope_anchors_at", func(r *PendingOwnership) time.Time { return r.ScopeAnchorsAt }),
)

// stagePendingOwnership keeps a fact for a device with no live view, and returns whether it
// was written. The caller holds the device's claim (ApplyDeviceOwnership).
func stagePendingOwnership(tx *gorm.DB, token string, inc sql.NullInt64, owners rdb.Anchors, at time.Time) (int64, error) {
	now := tx.NowFunc()
	return pendingOwnershipUpsert.Upsert(tx, []*PendingOwnership{{
		CreatedAt: now, UpdatedAt: now, DeviceToken: token,
		Incarnation: inc, ScopeAnchors: owners, ScopeAnchorsAt: at,
	}})
}

// settlePendingOwnership hands the pending facts of devices whose live view this transaction
// has just BEGUN — created it, or reset it to a new incarnation — to that view. began maps
// each such device to the incarnation its row will commit with. The caller holds every one of
// those rows' locks, and calls this after writing them and before writing their children,
// so the lock order stays (device_states, pending_ownerships, children).
//
// For each pending fact, by its incarnation against the row's (the event rule of
// foldIncarnations, read with the fact in the row's place):
//
//   - the same, or the fact carries none: the stamp is applied when its precedence is
//     strictly later, as applyOwners would, and the fact is done;
//   - the row's is later: the device was replaced, and the fact describes a device whose
//     reports will never arrive; it is done;
//   - the fact's is later, or the row's is unstamped: the row was begun by a stale event.
//     The fact waits for the reset that begins its own incarnation.
//
// No ordinary report pays for this: only a row the statement INSERTED or reset is passed in.
func settlePendingOwnership(tdb *gorm.DB, began map[string]sql.NullInt64) error {
	if len(began) == 0 {
		return nil
	}
	tokens := make([]string, 0, len(began))
	for tok := range began {
		tokens = append(tokens, tok)
	}
	slices.Sort(tokens)
	// A plain read, not FOR UPDATE: every other writer of these rows is already excluded.
	// A fact stages one only while it holds the device's claim, which a row this transaction
	// created or holds would have made it wait for; the sweep's pass settles one only under
	// the parent's lock, which this transaction holds. (A deletion with no parent to lock may
	// delete one meanwhile; this transaction's delete of it then finds nothing, and the stamp
	// it applied belongs to the same incarnation as the row it stamped.) The heartbeat path
	// takes no FOR UPDATE, and this keeps it that way.
	pending, err := rdb.LoadByKeyBatches(tokens, func(batch []string) ([]PendingOwnership, error) {
		var part []PendingOwnership
		return part, tdb.Where("device_token IN ?", batch).Order("device_token").Find(&part).Error
	})
	if err != nil {
		return err
	}
	var done []uint
	for _, p := range pending {
		row := began[p.DeviceToken]
		if p.Incarnation.Valid && (!row.Valid || row.Int64 < p.Incarnation.Int64) {
			continue
		}
		if !p.Incarnation.Valid || row == p.Incarnation {
			res := tdb.Model(&DeviceState{}).Where("device_token = ?", p.DeviceToken).
				Where("scope_anchors_at IS NULL OR scope_anchors_at < ?", p.ScopeAnchorsAt).
				UpdateColumns(map[string]any{"scope_anchors": ownerSet(p.ScopeAnchors),
					"scope_anchors_at": sql.NullTime{Time: p.ScopeAnchorsAt, Valid: true}})
			if res.Error != nil {
				return res.Error
			}
		}
		done = append(done, p.ID)
	}
	return rdb.ForEachKeyBatch(done, func(batch []uint) error {
		return tdb.Where("id IN ?", batch).Delete(&PendingOwnership{}).Error
	})
}

// pendingSettleBatch is the most pending facts one SettlePendingOwnership page reads.
const pendingSettleBatch = 500

// SettlePendingOwnership settles, within the context's tenant, every pending fact whose
// device already has a live view, and reports how many it settled. The writers settle a
// fact in the transaction that creates the view; this pass covers a view they did not
// create — one a writer of the previous release created during the rolling upgrade — and
// runs with the orphan sweep. Each device is settled in a transaction of its own that locks
// its row first, as a writer does.
func (api *Api) SettlePendingOwnership(ctx context.Context) (int, error) {
	db := api.RDB.DB(ctx)
	var after uint
	settled := 0
	for {
		var page []PendingOwnership
		parent := db.Session(&gorm.Session{NewDB: true}).Model(&DeviceState{}).Select("1").
			Where("device_states.tenant_id = pending_ownerships.tenant_id AND " +
				"device_states.device_token = pending_ownerships.device_token")
		if err := db.Model(&PendingOwnership{}).Select("id", "device_token").Where("id > ?", after).
			Where("EXISTS (?)", parent).Order("id ASC").Limit(pendingSettleBatch).Find(&page).Error; err != nil {
			return settled, err
		}
		for _, p := range page {
			err := api.deviceTransaction(ctx, p.DeviceToken, func(tx *gorm.DB) error {
				var row DeviceState
				err := deviceStateQuery(tx).Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("device_token = ?", p.DeviceToken).First(&row).Error
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				if err != nil {
					return err
				}
				return settlePendingOwnership(tx, map[string]sql.NullInt64{p.DeviceToken: row.Incarnation})
			})
			if errors.Is(err, ErrAffinityBucketUnowned) {
				continue
			}
			if err != nil {
				return settled, err
			}
			settled++
		}
		if len(page) < pendingSettleBatch {
			return settled, nil
		}
		after = page[len(page)-1].ID
	}
}

// PendingPage pages, within the context's tenant, every pending fact, for the orphan sweep to
// check against the authority. A fact with no live view may belong to a device deleted before
// it reported; one beside a live view may belong to an incarnation that view's device will never
// become (sequence IDs are not commit-ordered, so a deleted higher ID can follow a live lower one).
func (api *Api) PendingPage(ctx context.Context, after uint, limit int) ([]PendingOwnership, error) {
	var page []PendingOwnership
	err := api.RDB.DB(ctx).Where("id > ?", after).Order("id ASC").Limit(limit).Find(&page).Error
	return page, err
}

// DropOrphanedPendingOwnership deletes a scanned pending fact whose device the authority no
// longer has (liveID 0) or has as another incarnation, and reports whether it did. The fact
// is deleted only as it was scanned: one a later fact replaced since is left for the next
// pass, and one a first report took over is already gone. Like every other device mutation it
// runs in deviceTransaction, so with affinity on only the bucket's owner deletes; a pod that
// is not the owner gets ErrAffinityBucketUnowned.
func (api *Api) DropOrphanedPendingOwnership(ctx context.Context, scanned PendingOwnership, liveID int64) (bool, error) {
	if liveID != 0 && (!scanned.Incarnation.Valid || scanned.Incarnation.Int64 == liveID) {
		return false, nil
	}
	var dropped bool
	err := api.deviceTransaction(ctx, scanned.DeviceToken, func(tx *gorm.DB) error {
		q := tx.Where("id = ? AND scope_anchors_at = ?", scanned.ID, scanned.ScopeAnchorsAt)
		if scanned.Incarnation.Valid {
			q = q.Where("incarnation = ?", scanned.Incarnation.Int64)
		} else {
			q = q.Where("incarnation IS NULL")
		}
		res := q.Delete(&PendingOwnership{})
		dropped = res.RowsAffected > 0
		return res.Error
	})
	return dropped && err == nil, err
}
