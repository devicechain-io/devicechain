// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"math"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ApplyDeviceDeleted removes only the deleted incarnation's live projection.
func (api *Api) ApplyDeviceDeleted(ctx context.Context, deviceToken string, incarnation uint64, deletedTime time.Time) (bool, error) {
	if deviceToken == "" || deletedTime.IsZero() {
		return false, nil
	}
	var deleted bool
	err := api.deviceTransaction(ctx, deviceToken, func(tx *gorm.DB) error {
		row, parent, err := lockOrClaimDevice(tx, deviceToken)
		if err != nil {
			return err
		}
		// The deleted incarnation's pending ownership goes with it, whatever its live view.
		if incarnation != 0 && incarnation <= math.MaxInt64 {
			if err := tx.Where("device_token = ? AND incarnation = ?", deviceToken, int64(incarnation)).
				Delete(&PendingOwnership{}).Error; err != nil {
				return err
			}
		}
		if parent {
			if row.Incarnation.Valid {
				// Sequence allocation can precede another device's entire lifetime.
				// Only an exact match identifies the deleted device.
				if incarnation == 0 || row.Incarnation.Int64 < 0 || uint64(row.Incarnation.Int64) != incarnation {
					return nil
				}
			} else if row.CreatedAt.After(deletedTime) {
				return nil
			}
		}
		deleted, err = deleteLiveProjection(tx, deviceToken, parent, deletedTime)
		return err
	})
	return deleted && err == nil, err
}

// lockOrClaimDevice locks the device's live view, or, when it has none, holds its key for the
// rest of the transaction the way an ownership fact does: a blank row inserted and deleted in
// this transaction, so a concurrent first report waits for it and nothing is committed. Every
// writer of the device then meets device_states first, which keeps the lock order
// device_states, pending_ownerships, children even for a deletion that finds no parent: a
// first report's reset deletes children before it settles the pending fact, and a deletion
// that took the pending fact first would otherwise wait on those children in a cycle.
func lockOrClaimDevice(tx *gorm.DB, deviceToken string) (DeviceState, bool, error) {
	tx = tx.Unscoped().Session(&gorm.Session{}) // a soft-deleted row holds the key too
	row, err := lockDeviceState(tx, deviceToken)
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return row, err == nil, err
	}
	return claimDeviceKey(tx, blankDeviceState(deviceToken))
}

func lockDeviceState(tx *gorm.DB, deviceToken string) (DeviceState, error) {
	var row DeviceState
	err := deviceStateQuery(tx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("device_token = ?", deviceToken).First(&row).Error
	return row, err
}

// claimDeviceKey claims the device's key with blank, or locks the row that already holds it
// and reports true. A conflicting insert does not lock the existing row, so another
// pod deleting the device can remove it before the locked read; the insert is then tried again. The attempts are bounded so that sustained churn cannot hold the
// transaction open; past them the caller gets ErrRecordNotFound and leaves the message for
// redelivery.
func claimDeviceKey(tx *gorm.DB, blank *DeviceState) (DeviceState, bool, error) {
	const maxAttempts = 3
	for range maxAttempts {
		claim := *blank
		insert := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "device_token"}},
			DoNothing: true,
		}).Create(&claim)
		if insert.Error != nil {
			return DeviceState{}, false, insert.Error
		}
		if insert.RowsAffected != 0 {
			err := tx.Unscoped().Where("id = ?", claim.ID).Delete(&DeviceState{}).Error
			return DeviceState{}, false, err
		}
		row, err := lockDeviceState(tx, blank.DeviceToken)
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return row, err == nil, err
		}
	}
	return DeviceState{}, false, gorm.ErrRecordNotFound
}

// deleteLiveProjection is called after locking the parent, in the same order as batch writers.
// Without a parent, only children last written before the fact may be removed.
func deleteLiveProjection(tx *gorm.DB, token string, parent bool, cutoff time.Time) (bool, error) {
	var n int64
	if parent {
		res := tx.Unscoped().Where("device_token = ?", token).Delete(&DeviceState{})
		if res.Error != nil {
			return false, res.Error
		}
		n += res.RowsAffected
	}
	children, err := deleteProjectionChildren(tx, token, parent, cutoff)
	return n+children > 0, err
}

func deleteProjectionChildren(tx *gorm.DB, token string, parent bool, cutoff time.Time) (int64, error) {
	var n int64
	for _, child := range []any{&LatestMeasurement{}, &LatestMeasurementText{}, &LatestLocation{}, &DroppedMeasurement{}} {
		q := tx.Unscoped().Where("device_token = ?", token)
		if !parent {
			q = q.Where("created_at <= ? AND updated_at <= ?", cutoff, cutoff)
			if _, text := child.(*LatestMeasurementText); text {
				// Unchanged text keeps its old timestamps even when the main row
				// advances. Never erase a sibling a reading is served from (see
				// servingReading). Lock candidates before checking references in the next statement:
				// after waiting for a writer, that check must see its committed main
				// row. A writer waiting on us will insert its sibling after we commit.
				order := "tenant_id ASC, name ASC"
				if tx.Dialector.Name() == "postgres" {
					order = `tenant_id COLLATE "C" ASC, name COLLATE "C" ASC`
				}
				var locked []LatestMeasurementText
				if err := q.Session(&gorm.Session{}).Select("name").Order(order).
					Clauses(clause.Locking{Strength: "UPDATE"}).Find(&locked).Error; err != nil {
					return n, err
				}
				q = q.Where("NOT EXISTS (?)", servingReading(tx))
			}
		}
		res := q.Delete(child)
		if res.Error != nil {
			return n, res.Error
		}
		n += res.RowsAffected
	}
	return n, nil
}

// servingReading is the reading a latest_measurement_texts row is served for, correlated with
// that row: a main row of the same tenant, device and name with no number, NO INLINE TEXT, and
// the sibling's own digest. That is exactly the condition under which a reader serves the
// sibling — hydrateLatestText (and the frozen v1.12 copy of it) hydrates only a row whose
// inline text and value are NULL, and only from a sibling whose digest equals the row's — so
// every sibling deletion that can race a writer keeps a sibling while, and only while, some
// reader may serve it. A sibling whose reading is gone, numeric, inline, or names another
// digest is served by nobody.
//
// Why it is not looser (any NULL-value row with a non-empty digest, as before): a pod of an
// earlier release replaces a reading without clearing that digest. v1.10 does not know the
// column and leaves this writer's digest under its own inline text; v1.12 writes inline text
// with a plain SHA-256. Readers serve that inline text, so a looser test would keep the old
// sibling for as long as the reading stays as the old pod left it.
//
// Why it cannot delete a sibling a reader may still serve:
//   - this writer never commits a long reading that still carries inline text: it clears the
//     inline copy before the main upsert and writes the sibling it names in the SAME
//     transaction, after that upsert (upsertLatestMeasurements), so no committed state holds
//     an off-row main row whose sibling lacks its digest, or an inline copy beside an
//     off-row digest. The deleters' reference check is a statement of its own, after their
//     lock, so it judges committed rows only, and the lock protocol on each deleter covers
//     the writer that is mid-transaction;
//   - during a rolling upgrade the old pods never serve a sibling this test releases: v1.10
//     never reads the sibling table, and v1.12 runs the same serving condition. Their own
//     sibling deletions test the looser predicate, which keeps a superset of what this keeps,
//     so mixed releases never delete more than either release alone.
//
// "No digest" stays an empty test too: a short reading's cleared digest is bound as an empty
// byte string, which SQLite stores as an empty blob rather than NULL, and it equals no sibling
// digest, which is always a full HMAC.
func servingReading(tx *gorm.DB) *gorm.DB {
	return tx.Unscoped().Model(&LatestMeasurement{}).Select("1").
		Where("latest_measurements.tenant_id = latest_measurement_texts.tenant_id" +
			" AND latest_measurements.device_token = latest_measurement_texts.device_token" +
			" AND latest_measurements.name = latest_measurement_texts.name" +
			" AND latest_measurements.value IS NULL AND latest_measurements.text_value IS NULL" +
			" AND latest_measurements.text_digest = latest_measurement_texts.text_digest")
}

// unreferencedTextBatch is the most siblings one reconciliation transaction locks. It is
// also the most names one device's delete binds, so it stays within MaxLookupKeys.
const unreferencedTextBatch = 500

// ReconcileUnreferencedTexts deletes, within the context's tenant, every long-text sibling
// that no reading is served from (see servingReading), and reports how many it deleted.
//
// It is the sibling table's garbage collection. The writer stores long text off-row and
// never deletes a sibling itself, so a reading that turns short or numeric leaves its sibling
// unreferenced, and so does a replacement by a pod that predates the writer (it writes inline
// text, leaving a digest behind that no reader follows), and a device deleted by a pod that
// predates the sibling (it deletes
// the parent row and every child it knows of, but not latest_measurement_texts). The orphan
// sweep pages device_states, so a sibling whose parent is gone is invisible to it; this pass
// pages the sibling table instead. A sibling that outlived its reading in any other way (a
// replacement device never reported that name) is just as unservable and goes the same way.
// Each transaction handles at most unreferencedTextBatch siblings, and a pass that finds
// nothing deletes nothing, so it is bounded per transaction and idempotent.
//
// It keeps the parentless deletion's two-statement protocol: candidates are locked first,
// and the reference check is a SEPARATE later statement, so it sees a writer that committed
// while the lock was being taken (one READ COMMITTED statement would judge every candidate
// by the snapshot it started with). A writer upserts its main row and then its sibling, so:
//   - a writer that already holds the sibling: the lock read skips it (SKIP LOCKED), and a
//     later pass sees the committed reference;
//   - a writer that reaches the sibling after it is locked waits, and its ON CONFLICT
//     inserts afresh once this transaction's delete commits; its main row is uncommitted,
//     so the check here cannot see it and the sibling it is about to rewrite is deleted
//     harmlessly.
//
// The lock read never waits, so this pass cannot be a party to a deadlock with writers or
// with a device deletion, whatever order they take sibling locks in.
func (api *Api) ReconcileUnreferencedTexts(ctx context.Context) (int64, error) {
	if api.AffinityMutationsEnabled() {
		return api.reconcileAffinityTexts(ctx)
	}
	var total int64
	for {
		var locked, deleted int64
		err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
			var candidates []LatestMeasurementText
			if err := tx.Unscoped().Model(&LatestMeasurementText{}).Select("device_token", "name").
				Where("NOT EXISTS (?)", servingReading(tx)).Order("device_token ASC, name ASC").Limit(unreferencedTextBatch).
				Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Find(&candidates).Error; err != nil {
				return err
			}
			locked = int64(len(candidates))
			byDevice := map[string][]string{}
			var order []string
			for _, c := range candidates {
				if _, seen := byDevice[c.DeviceToken]; !seen {
					order = append(order, c.DeviceToken)
				}
				byDevice[c.DeviceToken] = append(byDevice[c.DeviceToken], c.Name)
			}
			for _, token := range order {
				res := tx.Unscoped().Where("device_token = ? AND name IN ?", token, byDevice[token]).
					Where("NOT EXISTS (?)", servingReading(tx)).Delete(&LatestMeasurementText{})
				if res.Error != nil {
					return res.Error
				}
				deleted += res.RowsAffected
			}
			return nil
		})
		total += deleted
		// Stop on a short batch, or when nothing locked was deletable (every candidate gained
		// a reference meanwhile): neither can make progress by asking again now.
		if err != nil || locked < unreferencedTextBatch || deleted == 0 {
			return total, err
		}
	}
}

// OrphanPage walks all projections, including soft-deleted rows, within the context's tenant.
func (api *Api) OrphanPage(ctx context.Context, after uint, limit int) ([]DeviceState, error) {
	var rows []DeviceState
	err := deviceStateQuery(api.RDB.DB(ctx)).Unscoped().Where("id > ?", after).Order("id ASC").Limit(limit).Find(&rows).Error
	return rows, err
}

// ReconcileDeviceState rechecks the scanned row under lock before deleting or stamping it.
// The authority answer postdates the scan, and the ID/incarnation guard proves the locked
// row still has the scanned identity (its contents may have moved on). Stamps only move up
// and device-management never undeletes, so a stamp the answer does not name is orphaned.
// IDs are not commit-ordered: their size says nothing about age, so a smaller answer is
// acted on like any other. No further authority lookup is needed while holding the lock.
// A NULL (pre-incarnation) row has no stamp to compare: a replacement's events fold into
// it in place, and a fresh answer would delete it by created_at just as a stale one does,
// so the stale answer loses nothing a current one would keep.
func (api *Api) ReconcileDeviceState(ctx context.Context, scanned DeviceState, liveID int64, createdAt time.Time) (deleted, stamped bool, err error) {
	return api.ReconcileDeviceStateAndOwners(ctx, scanned, liveID, createdAt, Owners{})
}

// ReconcileDeviceStateAndOwners also repairs missed transfers under the same
// row lock, without creating a projection for a deleted or replaced device.
func (api *Api) ReconcileDeviceStateAndOwners(ctx context.Context, scanned DeviceState, liveID int64, createdAt time.Time, owners Owners) (deleted, stamped bool, err error) {
	err = api.deviceTransaction(ctx, scanned.DeviceToken, func(tx *gorm.DB) error {
		var row DeviceState
		e := deviceStateQuery(tx).Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).Where("device_token = ?", scanned.DeviceToken).First(&row).Error
		if errors.Is(e, gorm.ErrRecordNotFound) {
			return nil
		}
		if e != nil {
			return e
		}
		if row.ID != scanned.ID || row.Incarnation.Valid != scanned.Incarnation.Valid || row.Incarnation.Int64 != scanned.Incarnation.Int64 {
			return nil
		}
		if liveID == 0 || (row.Incarnation.Valid && row.Incarnation.Int64 != liveID) || (!row.Incarnation.Valid && row.CreatedAt.Before(createdAt)) {
			deleted, e = deleteLiveProjection(tx, row.DeviceToken, true, time.Time{})
			return e
		}
		if !row.Incarnation.Valid {
			res := tx.Unscoped().Model(&DeviceState{}).Where("id = ? AND incarnation IS NULL", row.ID).UpdateColumn("incarnation", liveID)
			stamped = res.RowsAffected > 0
			if res.Error != nil {
				return res.Error
			}
		}
		return reconcileOwners(tx, scanned, row, owners)
	})
	if err != nil {
		deleted, stamped = false, false
	}
	return
}
