// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

func TestJournalReaderOnSQLite(t *testing.T) { journalReaderSuite(t, sqliteStorage) }

func journalReaderSuite(t *testing.T, open storageOpener) {
	st := open(t)
	api := st.api(newStoreSeam())
	ctx := tenantCtx(tenantA)
	in := mustPublish(t, api, tenantA, create(t, api, tenantA, "journal", spec{}))
	in, err := api.ReplaceDraft(ctx, in.Token, string(doc(spec{value: "43"})), in.DraftDigest.String, person)
	require.NoError(t, err)
	in = mustPublish(t, api, tenantA, in)
	id := int64(in.ID)
	late := mustAcquire(t, api, tenantA, id)
	in, err = api.Rollback(ctx, in.Token, 1, person)
	require.NoError(t, err)
	require.Equal(t, int64(3), in.Epoch)
	require.Equal(t, int32(3), in.PublishedVersion.Int32, "rollback publishes the earlier spec as a new version")

	done := outcome(intent.OutcomeDependencyFailure)
	done.Events = []CompletionEvent{{Kind: EventStatus, Code: "BLOCKED:" + intent.StatusNotActivated}}
	t.Run("old epoch completion cannot change the journal", func(t *testing.T) {
		before, err := api.ReadJournal(ctx, in.Token, nil, 100)
		require.NoError(t, err)
		moved, err := api.CompleteEvaluation(ctx, late, done)
		require.NoError(t, err)
		require.True(t, moved.EpochMoved)
		after, err := api.ReadJournal(ctx, in.Token, nil, 100)
		require.NoError(t, err)
		require.Equal(t, before, after)
	})
	c := mustAcquire(t, api, tenantA, id)
	completed, err := api.CompleteEvaluation(ctx, c, done)
	require.NoError(t, err)
	require.Zero(t, completed.PlanID, "a status transition can have no plan")

	at := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	require.NoError(t, st.raw("UPDATE intent_events SET at = ? WHERE intent_id = ?", at, id))
	require.NoError(t, st.raw("UPDATE intent_events SET at = ? WHERE intent_id = ? AND kind = ?",
		at.Add(time.Second), id, EventCreated))
	require.NoError(t, st.raw("UPDATE intent_evaluation_events SET at = ? WHERE intent_id = ?", at, id))
	const insertLegacy = `INSERT INTO intent_events
		(id, tenant_id, intent_id, at, kind, code, epoch, claim_gen, version) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`
	const insertEvaluation = `INSERT INTO intent_evaluation_events
		(id, tenant_id, intent_id, at, kind, code, epoch, claim_gen, version) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`

	// The two sequences can reuse an ID. Claim order within an epoch precedes row ID order.
	require.NoError(t, st.raw(insertLegacy, 100, tenantA, id, at, EventOwnerStanding, OwnerStandingUnknown, 1, 2, 1))
	require.NoError(t, st.raw(insertEvaluation, 100, tenantA, id, at, EventOwnerStanding, OwnerStandingQualifies, 1, 2, 1))
	require.NoError(t, st.raw(insertEvaluation, 99, tenantA, id, at, EventStatus, StatusCleared, 1, 3, 1))
	require.NoError(t, st.raw(insertLegacy, 101, tenantB, id, at, EventStatus, "SATISFIED", 1, 4, 1))
	require.NoError(t, st.raw(insertEvaluation, 101, tenantB, id, at, EventStatus, "SATISFIED", 1, 4, 1))
	foreign := create(t, api, tenantB, "foreign-journal", spec{})

	var page *JournalPage
	t.Run("both sources and cleared status", func(t *testing.T) {
		page, err = api.ReadJournal(ctx, in.Token, nil, 100)
		require.NoError(t, err)
		var ownerCodes []string
		var changes []JournalStatusChange
		for _, row := range page.Events {
			if row.Kind == EventOwnerStanding {
				ownerCodes = append(ownerCodes, row.Code)
			}
			if row.StatusChange != nil {
				changes = append(changes, *row.StatusChange)
			}
		}
		require.ElementsMatch(t, []string{OwnerStandingUnknown, OwnerStandingQualifies}, ownerCodes,
			"both journals must contribute their owner-standing rows")
		require.Contains(t, changes, JournalStatusChange{Cleared: true}, "CLEARED is an explicit status change")
	})
	t.Run("tenant predicates on both journals", func(t *testing.T) {
		rows, err := api.ReadJournal(ctx, in.Token, nil, 100)
		require.NoError(t, err)
		for _, row := range rows.Events {
			if row.StatusChange != nil {
				require.NotEqual(t, intent.StateSatisfied, row.StatusChange.State, "a foreign journal row reused this intent ID")
			}
		}
		_, foreignErr := api.ReadJournal(ctx, foreign.Token, nil, 1)
		_, absentErr := api.ReadJournal(tenantCtx("absent-tenant"), foreign.Token, nil, 1)
		require.Error(t, foreignErr)
		require.EqualError(t, absentErr, foreignErr.Error())
	})
	t.Run("every event is seekable with page size one", func(t *testing.T) {
		require.NotNil(t, page)
		want := []struct {
			kind    string
			epoch   int64
			version int32
			code    string
		}{
			{EventCreated, 0, 0, ""},
			{EventPublished, 1, 1, ""},
			{EventOwnerStanding, 1, 1, OwnerStandingUnknown},
			{EventOwnerStanding, 1, 1, OwnerStandingQualifies},
			{EventStatus, 1, 1, ""},
			{EventPublished, 2, 2, ""},
			{EventRolledBack, 3, 3, ""},
			{EventStatus, 3, 3, ""},
		}
		var after *JournalPosition
		ids := map[string]bool{}
		for i, expected := range want {
			p, err := api.ReadJournal(ctx, in.Token, after, 1)
			require.NoError(t, err)
			require.Len(t, p.Events, 1, "page %d", i)
			row := p.Events[0]
			require.Equal(t, expected.kind, row.Kind, "page %d", i)
			require.Equal(t, expected.epoch, row.Epoch, "page %d", i)
			require.Equal(t, expected.code, row.Code, "page %d", i)
			require.Equal(t, in.Token, row.Token)
			require.Same(t, time.UTC, row.At.Location())
			require.NotEmpty(t, row.ID)
			require.False(t, ids[row.ID], "feed-local ID %q was reused", row.ID)
			ids[row.ID] = true
			if expected.version == 0 {
				require.Nil(t, row.Version)
			} else {
				require.NotNil(t, row.Version)
				require.Equal(t, expected.version, *row.Version)
			}
			require.Equal(t, page.Events[i], row)
			require.Equal(t, i+1 < len(want), p.HasMore)
			after = &row.Position
		}
		empty, err := api.ReadJournal(ctx, in.Token, after, 1)
		require.NoError(t, err)
		require.Empty(t, empty.Events)
		require.False(t, empty.HasMore)
		require.Equal(t, at, page.Events[1].At)
		require.Equal(t, &JournalStatusChange{State: intent.StateBlocked, Code: intent.StatusNotActivated}, page.Events[7].StatusChange)
	})
	t.Run("invalid eligible payload fails the page", func(t *testing.T) {
		require.NoError(t, st.raw(insertEvaluation, 102, tenantA, id, at, EventStatus, "INVALID", 3, 5, 3))
		got, err := api.ReadJournal(ctx, in.Token, nil, 100)
		require.Error(t, err)
		require.Nil(t, got)
	})
}
