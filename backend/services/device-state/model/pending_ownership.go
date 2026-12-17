// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PendingOwnership is a device ownership-changed fact that arrived before the device's first
// report, kept until that report creates the device's live view (see ApplyDeviceOwnership).
// One row per INCARNATION of a device, and a fact is only ever applied to a live view of that
// exact incarnation. Two incarnations of one token are never ordered against each other: their
// ids are not commit-ordered (the live device can hold the smaller one), so a number cannot say
// which was replaced. Only device-management can: its deletion fact removes the incarnation it
// names (ApplyDeviceDeleted), and the orphan sweep asks about every fact that remains
// (DropOrphanedPendingOwnership).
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
	// Incarnation is the fact's device-management row id. A fact that carries none names no
	// device and is never kept.
	Incarnation int64 `gorm:"uniqueIndex:idx_pending_ownership_tenant_token,priority:3;not null;type:bigint"`
	// ScopeAnchors and ScopeAnchorsAt are the stamp and its precedence, exactly as the fact
	// would have written them on the live view (DeviceState).
	ScopeAnchors   rdb.Anchors `gorm:"type:text[]"`
	ScopeAnchorsAt time.Time   `gorm:"not null"`
}

// AuditExempt: like the live view it is waiting for, this is a projection, not a record.
func (PendingOwnership) AuditExempt() bool { return true }

func pendingOwnershipTenant(r *PendingOwnership) *string { return &r.TenantId }

// pendingOwnershipUpsert stages a fact. It replaces the same incarnation's pending fact when its
// precedence is strictly later, which is ApplyDeviceOwnership's rule for a live view.
var pendingOwnershipUpsert = rdb.NewColumnUpsert(pendingOwnershipTenant, []string{"tenant_id", "device_token", "incarnation"},
	rdb.Upsert{
		Set: []rdb.Assignment{
			rdb.SetTo("scope_anchors", "excluded.scope_anchors"),
			rdb.SetTo("scope_anchors_at", "excluded.scope_anchors_at"),
			rdb.SetTo("updated_at", "excluded.updated_at"),
		},
		Where: "excluded.scope_anchors_at > t.scope_anchors_at",
	},
	rdb.TimeColumn("created_at", func(r *PendingOwnership) time.Time { return r.CreatedAt }),
	rdb.TimeColumn("updated_at", func(r *PendingOwnership) time.Time { return r.UpdatedAt }),
	rdb.TextColumn("device_token", func(r *PendingOwnership) string { return r.DeviceToken }),
	rdb.Int64Column("incarnation", func(r *PendingOwnership) int64 { return r.Incarnation }),
	rdb.AnchorsColumn("scope_anchors", func(r *PendingOwnership) rdb.Anchors { return r.ScopeAnchors }),
	rdb.TimeColumn("scope_anchors_at", func(r *PendingOwnership) time.Time { return r.ScopeAnchorsAt }),
)

// stagePendingOwnership keeps a fact for a device with no live view of its incarnation, and
// returns whether it was written. The caller holds the device's claim (ApplyDeviceOwnership).
//
// A fact read no later than the tenant's last completed erasure is refused with
// rdb.ErrTenantPurged. The consumer holds a fact in memory for as long as it cannot reach the
// database, which can outlast the whole erasure, and the ordinary fence no longer stands then.
// Without this, the fact would come back for a tenant that is gone, and nothing would remove it:
// the orphan sweep visits only tenants that exist.
//
// The erasure's end and the fact's time come from different clocks, so an ownership change made
// within their skew of a re-created tenant's start can be refused too; the orphan sweep then
// stamps that device's live view from the authority (reconcileOwners).
func stagePendingOwnership(tx *gorm.DB, token string, inc int64, owners rdb.Anchors, at time.Time) (int64, error) {
	tenant, ok := core.TenantFromContext(tx.Statement.Context)
	if !ok {
		return 0, errors.New("staging a pending ownership fact needs a tenant in context")
	}
	if _, err := controljournal.EvidenceIncarnation(tx, tenant, at.Add(-ownershipSettle)); err != nil {
		return 0, err
	}
	now := tx.NowFunc()
	return pendingOwnershipUpsert.Upsert(tx, []*PendingOwnership{{
		CreatedAt: now, UpdatedAt: now, DeviceToken: token,
		Incarnation: inc, ScopeAnchors: owners, ScopeAnchorsAt: at,
	}})
}

// settlePendingOwnership hands pending facts to live views, and returns how many it settled.
// began maps each device to the incarnation its row commits with: the devices whose view this
// transaction has just BEGUN (created, or reset to a new incarnation), or the one the sweep's
// pass holds. The caller holds every one of those rows' locks, and calls this after writing
// them and before writing their children, so the lock order stays (device_states,
// pending_ownerships, children).
//
// Only a fact of exactly the row's incarnation is taken: its stamp is applied when its
// precedence is strictly later, as applyOwners would, and the fact is done. Every other fact
// stays, whichever number is larger: one of them may be the live device's.
//
// No ordinary report pays for this: only a row the statement INSERTED or reset is passed in.
// Those pay one read, and one update and one delete more when it finds anything, however many
// devices the batch began.
func settlePendingOwnership(tdb *gorm.DB, began map[string]sql.NullInt64) (int, error) {
	if len(began) == 0 {
		return 0, nil
	}
	tokens := make([]string, 0, len(began))
	for tok := range began {
		tokens = append(tokens, tok)
	}
	slices.Sort(tokens)
	// A plain read, not FOR UPDATE: a fact stages one only while it holds the device's claim,
	// which a row this transaction created or holds makes it wait for. Only a sweep's delete,
	// of a fact the authority disowned, can take one meanwhile; the update then finds no fact
	// to apply and the delete no row. The heartbeat path takes no FOR UPDATE, and this keeps
	// it that way.
	pending, err := rdb.LoadByKeyBatches(tokens, func(batch []string) ([]PendingOwnership, error) {
		var part []PendingOwnership
		return part, tdb.Select("id", "device_token", "incarnation").
			Where("device_token IN ?", batch).Find(&part).Error
	})
	if err != nil {
		return 0, err
	}
	var ids []uint
	var owners []string
	for _, p := range pending {
		if row := began[p.DeviceToken]; row.Valid && row.Int64 == p.Incarnation {
			ids, owners = append(ids, p.ID), append(owners, p.DeviceToken)
		}
	}
	for start := 0; start < len(ids); start += rdb.MaxLookupKeys {
		end := min(start+rdb.MaxLookupKeys, len(ids))
		if err := applyPendingOwnership(tdb, owners[start:end], ids[start:end]); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// applyPendingOwnership stamps the live views of tokens from the pending facts ids, in one
// statement, and deletes those facts in another.
func applyPendingOwnership(tdb *gorm.DB, tokens []string, ids []uint) error {
	fact := func(column string) *gorm.DB {
		return tdb.Session(&gorm.Session{NewDB: true}).Model(&PendingOwnership{}).Select(column).
			Where("pending_ownerships.id IN ?", ids).
			Where("pending_ownerships.tenant_id = device_states.tenant_id" +
				" AND pending_ownerships.device_token = device_states.device_token" +
				" AND pending_ownerships.incarnation = device_states.incarnation" +
				" AND (device_states.scope_anchors_at IS NULL" +
				" OR device_states.scope_anchors_at < pending_ownerships.scope_anchors_at)")
	}
	if err := tdb.Model(&DeviceState{}).Where("device_token IN ?", tokens).Where("EXISTS (?)", fact("1")).
		UpdateColumns(map[string]any{"scope_anchors": fact("pending_ownerships.scope_anchors"),
			"scope_anchors_at": fact("pending_ownerships.scope_anchors_at")}).Error; err != nil {
		return err
	}
	return tdb.Where("id IN ?", ids).Delete(&PendingOwnership{}).Error
}

// pendingSettleBatch is the most pending facts one SettlePendingOwnership page reads.
const pendingSettleBatch = 500

// SettlePendingOwnership settles, within the context's tenant, every pending fact whose device
// already has a live view of the fact's own incarnation, and reports how many it settled. The writers settle a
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
				"device_states.device_token = pending_ownerships.device_token AND " +
				"device_states.incarnation = pending_ownerships.incarnation")
		if err := db.Model(&PendingOwnership{}).Select("id", "device_token").Where("id > ?", after).
			Where("EXISTS (?)", parent).Order("id ASC").Limit(pendingSettleBatch).Find(&page).Error; err != nil {
			return settled, err
		}
		for _, p := range page {
			var n int
			err := api.deviceTransaction(ctx, p.DeviceToken, func(tx *gorm.DB) error {
				n = 0
				var row DeviceState
				err := deviceStateQuery(tx).Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("device_token = ?", p.DeviceToken).First(&row).Error
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				if err != nil {
					return err
				}
				n, err = settlePendingOwnership(tx, map[string]sql.NullInt64{p.DeviceToken: row.Incarnation})
				return err
			})
			if errors.Is(err, ErrAffinityBucketUnowned) {
				continue
			}
			if err != nil {
				return settled, err
			}
			settled += n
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
	if scanned.Incarnation == liveID {
		return false, nil
	}
	var dropped bool
	err := api.deviceTransaction(ctx, scanned.DeviceToken, func(tx *gorm.DB) error {
		res := tx.Where("id = ? AND scope_anchors_at = ?", scanned.ID, scanned.ScopeAnchorsAt).Delete(&PendingOwnership{})
		dropped = res.RowsAffected > 0
		return res.Error
	})
	return dropped && err == nil, err
}
