// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
)

const maxJournalPageSize = 100

// JournalPosition is the in-process seek key for one intent's journal.
// Phase puts the lifecycle transition ahead of evaluations in its epoch.
type JournalPosition struct {
	Epoch    int64
	Phase    int
	ClaimGen int64
	Source   int
	RowID    int64
}

type JournalStatusChange struct {
	State   intent.State
	Code    string
	Cleared bool
}

type JournalEvent struct {
	ID           string
	Token        string
	Kind         string
	At           time.Time
	Epoch        int64
	Version      *int32
	Code         string
	StatusChange *JournalStatusChange
	Position     JournalPosition
}

type JournalPage struct {
	Events  []JournalEvent
	HasMore bool
}

type journalRow struct {
	JournalPosition
	Kind    string
	At      time.Time
	Version sql.NullInt32
	Code    string
}

// Legacy evaluation rows have the same phase and claim generation as modern rows.
// Negative keys keep malformed nullable legacy positions visible for decoding.
const journalProjectionSQL = `
SELECT epoch, phase, claim_gen, source, row_id, kind, at, version, code
FROM (
	SELECT COALESCE(epoch, -1) AS epoch,
		CASE WHEN kind IN ('STATUS', 'OWNER_STANDING') THEN 1 ELSE 0 END AS phase,
		CASE WHEN kind IN ('STATUS', 'OWNER_STANDING') THEN COALESCE(claim_gen, -1) ELSE 0 END AS claim_gen,
		0 AS source, id AS row_id, kind, at, version, code
	FROM intent_events
	WHERE tenant_id = ? AND intent_id = ?
		AND kind IN ('CREATED', 'PUBLISHED', 'ROLLED_BACK', 'SUSPENDED', 'RESUMED', 'RETIRED', 'STATUS', 'OWNER_STANDING')
	UNION ALL
	SELECT epoch, 1 AS phase, claim_gen, 1 AS source, id AS row_id, kind, at, version, code
	FROM intent_evaluation_events
	WHERE tenant_id = ? AND intent_id = ? AND kind IN ('STATUS', 'OWNER_STANDING')
) AS journal`

const journalSeekPredicate = `
epoch < 0 OR row_id <= 0 OR (phase = 1 AND claim_gen <= 0)
	OR (epoch, phase, claim_gen, source, row_id) > (?, ?, ?, ?, ?)`

const journalOrderSQL = ` ORDER BY epoch, phase, claim_gen, source, row_id LIMIT ?`

// ReadJournal reads one intent's journal under the tenant in ctx. The caller
// must pass the intent read guard before calling this storage method.
func (api *Api) ReadJournal(ctx context.Context, token string, after *JournalPosition, first int) (*JournalPage, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	if first < 1 || first > maxJournalPageSize {
		return nil, fmt.Errorf("automation: journal page size must be between 1 and %d", maxJournalPageSize)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	db := api.RDB.DB(ctx)
	in, err := findIntent(db, tenant, token)
	if err != nil {
		return nil, err
	}
	query := journalProjectionSQL
	args := []any{tenant, in.ID, tenant, in.ID}
	if after != nil {
		query += " WHERE " + journalSeekPredicate
		args = append(args, after.Epoch, after.Phase, after.ClaimGen, after.Source, after.RowID)
	}
	var rows []journalRow
	if err := db.Raw(query+journalOrderSQL, append(args, first+1)...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	page := &JournalPage{
		Events:  make([]JournalEvent, 0, min(first, len(rows))),
		HasMore: len(rows) > first,
	}
	for i, row := range rows {
		event, err := row.event(in.Token)
		if err != nil {
			return nil, err
		}
		if i < first {
			page.Events = append(page.Events, event)
		}
	}
	return page, nil
}

func (row journalRow) event(token string) (JournalEvent, error) {
	if row.RowID <= 0 || row.Epoch < 0 || (row.Phase == 1 && row.ClaimGen <= 0) || row.At.IsZero() {
		return JournalEvent{}, fmt.Errorf("automation: invalid journal position for source %d row %d", row.Source, row.RowID)
	}
	event := JournalEvent{
		ID:       fmt.Sprintf("%d:%d", row.Source, row.RowID),
		Token:    token,
		Kind:     row.Kind,
		At:       row.At.UTC(),
		Epoch:    row.Epoch,
		Position: row.JournalPosition,
	}
	if row.Version.Valid {
		event.Version = &row.Version.Int32
	}
	switch row.Kind {
	case EventStatus:
		state, code, ok := parseStatusEventCode(row.Code)
		if !ok {
			return JournalEvent{}, fmt.Errorf("automation: invalid STATUS in journal event %s", event.ID)
		}
		event.StatusChange = &JournalStatusChange{State: state, Code: code, Cleared: row.Code == StatusCleared}
	case EventOwnerStanding:
		switch row.Code {
		case OwnerStandingQualifies, OwnerStandingNotQualified, OwnerStandingUnknown:
			event.Code = row.Code
		default:
			return JournalEvent{}, fmt.Errorf("automation: invalid OWNER_STANDING in journal event %s", event.ID)
		}
	}
	return event, nil
}
