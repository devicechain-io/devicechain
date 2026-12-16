// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	dccore "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// rosterMonotonicGuard gates every DeviceRoster mutation on the lifecycle clock: apply the DO
// UPDATE only when the incoming fact is STRICTLY newer than the row's recorded LastEventAt. This
// is what makes the projection converge to the latest lifecycle event under any delivery order —
// a redelivered or lagging older upsert/delete for the same device is a no-op. "excluded" is the
// standard upsert alias for the proposed row on both postgres and sqlite. Strict "<" (not "<=")
// means a stale fact that ties the recorded time does not apply, so a redelivered create can
// never resurrect a same-instant tombstone; real create/re-type/delete times never tie.
var rosterMonotonicGuard = clause.Where{Exprs: []clause.Expression{
	clause.Expr{SQL: "device_rosters.last_event_at < excluded.last_event_at"},
}}

// DeviceRosterStore is the durable projection of the devices expected to report (ADR-051 slice
// 4c-2b). The roster consumer upserts each device-roster fact here BEFORE it acks the fact, and
// the engine's dead-man arming is rebuilt from WalkMembership at startup — so a never-reported device's
// absence arming survives a restart independent of the finite-retention roster fact stream.
// Unlike the rule projection it is live-mutable: Delete removes a decommissioned device's entry
// (driven by the entity-deleted fact) so its arming is cancelled rather than firing forever.
type DeviceRosterStore struct {
	rdb *rdb.RdbManager
}

// NewDeviceRosterStore wraps the rdb manager.
func NewDeviceRosterStore(r *rdb.RdbManager) *DeviceRosterStore {
	return &DeviceRosterStore{rdb: r}
}

// Upsert applies one device-roster (create/re-type) fact: it re-homes the device onto its profile
// and (re)marks it live, with LastEventAt set to the fact's ExpectedSince (the lifecycle time of
// this create/re-type). It inserts when absent and, on conflict, overwrites profile/expected-since
// and clears any tombstone — but ONLY when strictly newer than the recorded LastEventAt
// (rosterMonotonicGuard), so a stale redelivered/lagging fact is a no-op and a fact older than a
// tombstone cannot resurrect the device. Idempotent for an exact redelivery (equal LastEventAt is
// not "strictly newer", so the row is left as-is). ExpectedSince MUST be non-zero (the caller
// drops a zero-timed fact) or the guard could never advance.
func (s *DeviceRosterStore) Upsert(ctx context.Context, roster *DeviceRoster) error {
	roster.Deleted = false
	roster.LastEventAt = roster.ExpectedSince
	return s.rdb.DB(dccore.WithTenant(ctx, roster.Tenant)).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant"}, {Name: "device_token"}},
		DoUpdates: clause.AssignmentColumns([]string{"profile_token", "expected_since", "deleted", "last_event_at", "updated_at"}),
		Where:     rosterMonotonicGuard,
	}).Create(roster).Error
}

// Delete tombstones a device's roster entry (its device was deleted, ADR-044 entity-deleted),
// carrying the entity-deleted fact's DeletedTime as the lifecycle clock. It does NOT hard-delete:
// the row is retained as a tombstone (Deleted=true, LastEventAt=deletedTime) so a stale
// redelivered create/re-type older than the deletion cannot resurrect it. It upserts (a delete
// that races ahead of the device's own create fact — cross-stream reordering — lands a fresh
// tombstone), and applies only when strictly newer than the recorded LastEventAt: a stale
// redelivered delete therefore cannot erase a legitimately re-created (token-reused) device whose
// newer create already advanced the clock. Both key columns are matched so a repeated token across
// tenants is not over-deleted.
func (s *DeviceRosterStore) Delete(ctx context.Context, tenant, deviceToken string, deletedTime time.Time) error {
	tombstone := &DeviceRoster{
		Tenant:      tenant,
		DeviceToken: deviceToken,
		// ProfileToken/ExpectedSince are placeholders for the insert-a-fresh-tombstone case (a
		// delete applied before the device's create fact); they are never read on a tombstone
		// (LoadAll excludes it) and are not overwritten on the update branch.
		ExpectedSince: deletedTime,
		Deleted:       true,
		LastEventAt:   deletedTime,
	}
	return s.rdb.DB(dccore.WithTenant(ctx, tenant)).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant"}, {Name: "device_token"}},
		DoUpdates: clause.AssignmentColumns([]string{"deleted", "last_event_at", "updated_at"}),
		Where:     rosterMonotonicGuard,
	}).Create(tombstone).Error
}

// Load returns one device's roster row and whether it is currently LIVE (present AND not a
// tombstone). It is the authoritative post-merge read the roster/entity-deleted consumers use
// after persisting a fact (ADR-051 slice 4c-2b-2b): because the upsert is monotonic, a stale or
// racing fact is a no-op, so the consumer re-reads the resolved row to marshal the CURRENT
// membership onto the arming loop — the live path then matches exactly what startup reconciliation
// (WalkMembership) would arm, with no second, divergent ordering guard. live is false for a tombstoned or
// absent device (both mean "disarm"). A tombstone still returns the row so a caller could inspect
// it; the returned row's ProfileToken/ExpectedSince are meaningful only when live is true.
func (s *DeviceRosterStore) Load(ctx context.Context, tenant, deviceToken string) (roster DeviceRoster, live bool, err error) {
	var row DeviceRoster
	tx := s.rdb.DB(dccore.WithTenant(ctx, tenant)).Where("device_token = ?", deviceToken).Limit(1).Find(&row)
	if tx.Error != nil {
		return DeviceRoster{}, false, tx.Error
	}
	if tx.RowsAffected == 0 {
		return DeviceRoster{}, false, nil // no row at all: nothing to arm
	}
	return row, !row.Deleted, nil
}

// LoadAll returns every LIVE rostered device (tombstones excluded).
//
// 🔴 IT READS EVERY TENANT'S ROWS, declared with a system context: the engine is a
// per-Instance singleton spanning all tenants, so it has no
// tenant of its own to read under. Declared in sanctionedSystemContexts (backend/core/test).
func (s *DeviceRosterStore) LoadAll(ctx context.Context) ([]DeviceRoster, error) {
	var rosters []DeviceRoster
	if err := s.rdb.DB(dccore.WithSystemContext(ctx)).Where("deleted = ?", false).Find(&rosters).Error; err != nil {
		return nil, err
	}
	return rosters, nil
}

// Fleet scans can outlast the default five-second request snapshot. The term's
// earlier deadline or cancellation still wins.
const rosterSnapshotTimeout = 5 * time.Minute

// WalkLifecycle reads only this tenant's engine series, including tombstones.
// All batches see one cut. Missing rows are not evidence of deletion.
func (s *DeviceRosterStore) WalkLifecycle(ctx context.Context, tenant string, tokens []string, visit func(DeviceRoster)) error {
	return s.rdb.ReadSnapshot(dccore.WithTenant(ctx, tenant), rdb.SnapshotOptions{Timeout: rosterSnapshotTimeout}, func(_ context.Context, tx *gorm.DB) error {
		return rdb.ForEachKeyBatch(tokens, func(batch []string) error {
			var rows []DeviceRoster
			q := tx.Select("device_token", "deleted", "last_event_at").Where("tenant = ?", tenant)
			if err := rdb.FindByKeys(q, &rows, "device_token", batch); err != nil {
				return err
			}
			for _, row := range rows {
				visit(row)
			}
			return nil
		})
	})
}

// WalkMembership streams a single startup cut of both projections. The engine
// spans all tenants (sanctionedSystemContexts), and the worker routes each row
// before retaining it. Read profiles independently to include empty profiles.
func (s *DeviceRosterStore) WalkMembership(ctx context.Context, profiles *ProfileActiveStore, device func(DeviceRoster) error, active func(ProfileActive) error) error {
	return s.rdb.ReadSnapshot(dccore.WithSystemContext(ctx), rdb.SnapshotOptions{Timeout: rosterSnapshotTimeout}, func(ctx context.Context, tx *gorm.DB) error {
		rows, err := tx.Model(&DeviceRoster{}).Select("tenant", "device_token", "profile_token", "expected_since").
			Where("deleted = ?", false).Order("tenant, device_token").Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		var row DeviceRoster
		for rows.Next() {
			if err := rows.Scan(&row.Tenant, &row.DeviceToken, &row.ProfileToken, &row.ExpectedSince); err != nil {
				return err
			}
			if err := device(row); err != nil {
				return err
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}

		// DB verifies the profile store shares this snapshot's manager and authority.
		versions, err := profiles.rdb.DB(ctx).Model(&ProfileActive{}).
			Select("tenant", "profile_token", "active_version_token", "published_at").Rows()
		if err != nil {
			return err
		}
		defer versions.Close()
		var a ProfileActive
		for versions.Next() {
			if err := versions.Scan(&a.Tenant, &a.ProfileToken, &a.ActiveVersionToken, &a.PublishedAt); err != nil {
				return err
			}
			if err := active(a); err != nil {
				return err
			}
		}
		return versions.Err()
	})
}
