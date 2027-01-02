// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"context"
	"encoding/json"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

type Interval struct {
	StartedAt string
	StoppedAt *string
}

type Status struct {
	Destination
	Revision, Generation, Pending int64
	TestedRevision                *int64
	Incarnation, State            string
	AcceptedAt, RetryAt           *time.Time
	LastFailure                   *string
	OldestSeconds                 *float64
	Coverage                      []Interval
}

// Status never opens the signing slots. The active interval and history share
// one snapshot and one limit, even when a pause races this read.
func (m Manager) Status(ctx context.Context) (Status, error) {
	var s Status
	if !instanceScope(ctx) {
		return s, ErrDestination
	}
	err := rdb.ReadSnapshotDB(ctx, m.DB, rdb.SnapshotOptions{}, func(tx *gorm.DB) error {
		start := "started_at"
		age := "EXTRACT(EPOCH FROM (? - min(admitted_at)))"
		if tx.Name() == "sqlite" {
			// SQLite fixtures have no timestamptz decoder.
			start = "strftime('%Y-%m-%dT%H:%M:%fZ', started_at)"
			age = "unixepoch(?) - unixepoch(min(admitted_at))"
		}
		var raw, opened *string
		var paused bool
		query := `SELECT destination, revision, tested_revision, generation, incarnation,
			accepted_at, last_failure, retry_at, stopped_at IS NOT NULL, ` + start + `, pending, age
			FROM audit_stream_state CROSS JOIN (SELECT count(*) AS pending, ` + age + ` AS age
			FROM audit_stream_pending) backlog WHERE singleton`
		err := tx.Raw(query, rdb.WallNowExpr(tx, time.Now)).Row().Scan(&raw, &s.Revision, &s.TestedRevision,
			&s.Generation, &s.Incarnation, &s.AcceptedAt, &s.LastFailure, &s.RetryAt, &paused, &opened, &s.Pending, &s.OldestSeconds)
		if err != nil {
			return err
		}
		if raw != nil && (json.Unmarshal([]byte(*raw), &s.Destination) != nil || ValidateDestinationURL(s.URL) != nil) {
			return ErrDestination
		}
		s.State = "NOT_STARTED"
		if paused {
			s.State = "PAUSED"
		} else if opened != nil {
			s.State = "ACTIVE"
			s.Coverage = append(s.Coverage, Interval{StartedAt: *opened})
		}
		if s.OldestSeconds != nil {
			*s.OldestSeconds = max(0, *s.OldestSeconds)
		}
		var history []Interval
		limit := 50 - len(s.Coverage)
		if err := tx.Raw("SELECT started_at, stopped_at FROM audit_stream_coverage ORDER BY generation DESC LIMIT ?", limit).Scan(&history).Error; err != nil {
			return err
		}
		s.Coverage = append(s.Coverage, history...)
		return nil
	})
	return s, err
}
