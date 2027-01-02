// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"encoding/json"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/storehold"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	maxEvents = 100
	maxBytes  = 256 << 10
)

type attempt struct {
	Batch
	receiver   Destination
	sequence   int64
	generation int64
	revision   int64
	fence      int64
	failures   int
}

// Size the exact wire projection on the pinned connection. Only IDs leave
// this transaction. A retained event can only shrink between attempts.
func (b *Batch) selectPending(tx *gorm.DB) error {
	if err := tx.Raw("SELECT event_id FROM audit_stream_pending ORDER BY event_id LIMIT ?", maxEvents).Scan(&b.IDs).Error; err != nil || len(b.IDs) == 0 {
		return err
	}
	out, err := b.read(tx)
	if err != nil {
		return err
	}
	base, err := json.Marshal(newEnvelope(b.Incarnation))
	if err != nil {
		return err
	}
	size := len(base)
	for i, e := range out.Events {
		raw, err := json.Marshal(e)
		if err != nil {
			return err
		}
		if i > 0 {
			size++ // comma
		}
		size += len(raw)
		if size > maxBytes {
			b.IDs = b.IDs[:i]
			break
		}
	}
	if len(b.IDs) == 0 {
		return ErrBatch
	}
	return nil
}

// PostgreSQL's one-dimensional bigint[] literal has braces around the
// same unsigned decimal list as JSON. Never store a rendered envelope.
func (b Batch) literal() string {
	raw, _ := json.Marshal(b.IDs)
	return "{" + string(raw[1:len(raw)-1]) + "}"
}

func retryAt(now time.Time, failures int) time.Time {
	delay := storehold.Jitter(time.Second << min(failures, 9))
	return now.Add(min(delay, 5*time.Minute))
}

type deliveryState struct {
	Singleton                               bool
	Generation, Revision, Sequence, Attempt int64
	Failures                                int
	Destination, Incarnation                string
	BatchIDs                                *string
	LeaseUntil, RetryAt                     *time.Time
}

func (deliveryState) TableName() string { return "audit_stream_state" }

const eligible = `singleton AND revision > 0 AND tested_revision = revision AND started_at IS NOT NULL
	AND stopped_at IS NULL AND incarnation <> ''`

func (w Worker) claim(db *gorm.DB) (*attempt, error) {
	var s deliveryState
	var a *attempt
	var selectionErr error
	err := db.Transaction(func(tx *gorm.DB) error {
		row := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(eligible).Find(&s)
		if row.Error != nil || row.RowsAffected == 0 {
			return row.Error
		}
		now, err := rdb.WallNow(tx, w.now)
		if err != nil || (s.LeaseUntil != nil && now.Before(*s.LeaseUntil)) || (s.RetryAt != nil && now.Before(*s.RetryAt)) {
			return err
		}
		next := &attempt{Batch: Batch{Incarnation: s.Incarnation}, generation: s.Generation,
			revision: s.Revision, sequence: s.Sequence, fence: s.Attempt + 1, failures: s.Failures}
		if json.Unmarshal([]byte(s.Destination), &next.receiver) != nil {
			return ErrDestination
		}
		next.IncludeActors = next.receiver.IncludeActors
		if s.BatchIDs == nil {
			if selectionErr = next.selectPending(tx); selectionErr != nil {
				// Even an oversized first event must not cause a tight loop.
				return tx.Exec("UPDATE audit_stream_state SET failures = failures + 1, last_failure = 'selection', retry_at = ? WHERE singleton",
					retryAt(now, s.Failures)).Error
			}
			if len(next.IDs) == 0 {
				return nil
			}
		} else {
			raw := *s.BatchIDs
			if len(raw) < 3 || json.Unmarshal([]byte("["+raw[1:len(raw)-1]+"]"), &next.IDs) != nil || len(next.IDs) == 0 ||
				len(next.IDs) > maxEvents || next.literal() != raw {
				return ErrBatch
			}
		}
		a = next
		return tx.Exec(`UPDATE audit_stream_state SET batch_ids = ?, attempt = ?, lease_until = ?, retry_at = NULL
			WHERE singleton`, a.literal(), a.fence, now.Add(30*time.Second)).Error
	})
	if err != nil {
		return nil, err
	}
	return a, selectionErr
}

const authority = eligible + ` AND generation = ? AND revision = ?
	AND incarnation = ? AND sequence = ? AND attempt = ? AND batch_ids = ? AND lease_until > ?`

func (a *attempt) args(db *gorm.DB, now func() time.Time) []any {
	return []any{a.generation, a.revision, a.Incarnation, a.sequence, a.fence, a.literal(), rdb.WallNowExpr(db, now)}
}

// Losing a reply (including the COMMIT reply) must leave either the whole
// selection or none of it. A stale worker cannot even delay its successor.
func (w Worker) finish(db *gorm.DB, a *attempt, failure error) error {
	return db.Transaction(func(tx *gorm.DB) error {
		// A concurrent control edit can hold the row past expiry. Acquire
		// it before evaluating the conditional write's wall clock.
		if err := tx.Select("singleton").Clauses(clause.Locking{Strength: "UPDATE"}).Take(&deliveryState{}).Error; err != nil {
			return err
		}
		args := a.args(tx, w.now)
		if failure != nil {
			now, err := rdb.WallNow(tx, w.now)
			if err != nil {
				return err
			}
			saved := tx.Exec(`UPDATE audit_stream_state SET lease_until = NULL, failures = failures + 1,
				last_failure = ?, retry_at = ? WHERE `+authority, append([]any{failureClass(failure), retryAt(now, a.failures)}, args...)...)
			if saved.Error == nil && saved.RowsAffected == 0 {
				return ErrStale
			}
			return saved.Error
		}
		const advance = `UPDATE audit_stream_state SET sequence = sequence + 1, batch_ids = NULL,
			accepted_at = ?, last_failure = NULL, lease_until = NULL, failures = 0, retry_at = NULL WHERE ` + authority
		args = append([]any{rdb.WallNowExpr(tx, w.now)}, args...)
		const remove = "DELETE FROM audit_stream_pending WHERE event_id IN ?"
		var result *gorm.DB
		if tx.Dialector.Name() == "sqlite" {
			// SQLite fixtures lack writable CTEs.
			if saved := tx.Exec(advance, args...); saved.Error != nil {
				return saved.Error
			} else if saved.RowsAffected == 0 {
				return ErrStale
			}
			result = tx.Exec(remove, a.IDs)
		} else {
			result = tx.Exec("WITH accepted AS ("+advance+" RETURNING singleton) "+remove+
				" AND EXISTS (SELECT 1 FROM accepted)", append(args, a.IDs)...)
		}
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != int64(len(a.IDs)) {
			return ErrStale
		}
		return nil
	})
}
