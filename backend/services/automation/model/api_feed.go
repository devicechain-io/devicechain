// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

const (
	feedReplay = 7 * 24 * time.Hour
	feedLease  = 24 * time.Hour
)

var feedReads = make(chan struct{}, 16)

type FeedPage struct {
	Edges        []FeedEdge
	NextCursor   string
	HasMore      bool
	CoverageFrom time.Time
	ExpiresAt    time.Time
	Snapshot     *FeedSnapshot
}

type FeedEdge struct {
	Cursor string
	Event  JournalEvent
}

type FeedSnapshot struct {
	Lifecycle string
	Epoch     int64
	Status    *ServedStatus
}

// ReadIntentFeed must be called after the plane's tenant-wide intent read guard.
func (api *Api) ReadIntentFeed(ctx context.Context, cursors *FeedCursors, token, after string, tail bool, first int) (*FeedPage, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	if first < 1 || first > maxJournalPageSize {
		return nil, fmt.Errorf("automation: journal page size must be between 1 and %d", maxJournalPageSize)
	}
	if tail && after != "" {
		return nil, errors.New("automation: start and after cannot be combined")
	}
	if cursors == nil {
		return nil, errors.New("automation: intent event cursors are unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	select {
	case feedReads <- struct{}{}:
		defer func() { <-feedReads }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	db := api.RDB.DB(ctx)
	var page *FeedPage
	err = db.Transaction(func(tx *gorm.DB) error {
		in, err := findIntent(tx, tenant, token)
		if err != nil {
			return err
		}
		page, err = readFeedPage(tx, cursors, tenant, in, after, tail, first)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	return page, nil
}

func readFeedPage(tx *gorm.DB, cursors *FeedCursors, tenant string, in *Intent, after string, tail bool, first int) (*FeedPage, error) {
	now, err := feedClock(tx)
	if err != nil {
		return nil, err
	}
	var retained sql.NullTime
	if err := tx.Model(&pruneQueueEntry{}).Select("journal_from").
		Where("tenant_id = ? AND intent_id = ?", tenant, in.ID).Scan(&retained).Error; err != nil {
		return nil, err
	}
	floor := now.Add(-feedReplay)
	if retained.Valid && retained.Time.After(floor) {
		floor = retained.Time.UTC()
	}
	cp := feedCheckpoint{Tenant: tenant, IntentID: in.ID, CoverageFrom: floor, ExpiresAt: now.Add(feedLease)}
	if after != "" {
		cp, err = cursors.open(after)
		if err != nil {
			return nil, err
		}
		if cp.Tenant != tenant || cp.IntentID != in.ID {
			return nil, ErrInvalidFeedCursor
		}
		if !now.Before(cp.ExpiresAt) || (retained.Valid && retained.Time.After(cp.CoverageFrom)) {
			return nil, ErrExpiredFeedCursor
		}
	}

	page := &FeedPage{Edges: []FeedEdge{}}
	query := journalProjectionSQL + " WHERE at >= ?"
	args := []any{tenant, in.ID, tenant, in.ID, cp.CoverageFrom}
	var rows []journalRow
	if tail {
		statuses, err := intentStatuses(tx, tenant, []*Intent{in})
		if err != nil {
			return nil, err
		}
		answer := statuses[in.ID]
		if answer.Err != nil {
			return nil, answer.Err
		}
		page.Snapshot = &FeedSnapshot{Lifecycle: in.Lifecycle, Epoch: in.Epoch, Status: answer.Status}
		const head = " ORDER BY epoch DESC, phase DESC, claim_gen DESC, source DESC, row_id DESC LIMIT 1"
		if err := tx.Raw(query+head, args...).Scan(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) > 0 {
			if _, err := rows[0].event(in.Token); err != nil {
				return nil, err
			}
			cp.Position = rows[0].JournalPosition
		}
	} else {
		pos := cp.Position
		query += " AND (" + journalSeekPredicate + ")"
		args = append(args, pos.Epoch, pos.Phase, pos.ClaimGen, pos.Source, pos.RowID, first+1)
		if err := tx.Raw(query+journalOrderSQL, args...).Scan(&rows).Error; err != nil {
			return nil, err
		}
		page.HasMore = len(rows) > first
		for i, row := range rows {
			event, err := row.event(in.Token)
			if err != nil {
				return nil, err
			}
			if i == first {
				break
			}
			cp.Position = event.Position
			cursor, err := cursors.seal(cp)
			if err != nil {
				return nil, err
			}
			page.Edges = append(page.Edges, FeedEdge{Event: event, Cursor: cursor})
		}
	}
	if !page.HasMore {
		if floor.After(cp.CoverageFrom) {
			cp.CoverageFrom = floor
		}
		cp.ExpiresAt = now.Add(feedLease)
	}
	page.CoverageFrom, page.ExpiresAt = cp.CoverageFrom, cp.ExpiresAt
	page.NextCursor, err = cursors.seal(cp)
	if err != nil {
		return nil, err
	}
	return page, nil
}

func feedClock(db *gorm.DB) (time.Time, error) {
	if db.Dialector.Name() == "sqlite" {
		var value string
		if err := db.Raw("SELECT strftime('%Y-%m-%dT%H:%M:%fZ', 'now')").Scan(&value).Error; err != nil {
			return time.Time{}, err
		}
		return time.Parse(time.RFC3339Nano, value)
	}
	var now time.Time
	err := db.Raw("SELECT clock_timestamp()").Scan(&now).Error
	return now.UTC(), err
}
