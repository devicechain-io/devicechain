// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func noteCtx(email string) context.Context {
	return auth.WithClaims(core.WithTenant(context.Background(), "t1"), &auth.Claims{TokenType: auth.TokenTypeAccess,
		Email: email, Authorities: []string{string(auth.DashboardRead), string(auth.DashboardWrite)}})
}

func noteBoard(t *testing.T, api *Api, token string) {
	t.Helper()
	_, err := api.CreateDashboard(noteCtx("ana"), &DashboardCreateRequest{Token: token, Definition: defA})
	require.NoError(t, err)
}

func addNote(t *testing.T, api *Api, board, text, start, end string) *DashboardNote {
	t.Helper()
	n, err := api.CreateDashboardNote(noteCtx("ana"), noteRequest(board, text, start, end))
	require.NoError(t, err)
	return n
}

func noteRequest(board, text, start, end string) *DashboardNoteCreateRequest {
	req := &DashboardNoteCreateRequest{DashboardToken: board, Text: text, StartsAt: start}
	if end != "" {
		req.EndsAt = &end
	}
	return req
}

func notesOf(t *testing.T, api *Api, search DashboardNoteSearchCriteria) []string {
	t.Helper()
	found, err := api.DashboardNotes(noteCtx("ana"), search)
	require.NoError(t, err)
	out := []string{}
	for _, n := range found.Results {
		out = append(out, n.Body)
	}
	return out
}

func TestNotesInARange(t *testing.T) { checkNotesInARange(t, newTestApi(t)) }

// A range returns every note that touches it, its edges included, latest first; an open side is
// unbounded, and the page is bounded with an exact total.
func checkNotesInARange(t *testing.T, api *Api) {
	noteBoard(t, api, "d1")
	addNote(t, api, "d1", "before", "2027-01-01T00:00:00Z", "")
	addNote(t, api, "d1", "into", "2027-01-01T01:00:00Z", "2027-01-01T03:00:00Z")
	addNote(t, api, "d1", "inside", "2027-01-01T04:00:00+01:00", "")
	addNote(t, api, "d1", "after", "2027-01-01T06:00:00Z", "")

	search := DashboardNoteSearchCriteria{DashboardToken: "d1", From: strp("2027-01-01T02:00:00Z"), To: strp("2027-01-01T04:00:00Z")}
	require.Equal(t, []string{"inside", "into"}, notesOf(t, api, search))
	search.To = nil
	require.Equal(t, []string{"after", "inside", "into"}, notesOf(t, api, search))
	search.From, search.To = nil, strp("2027-01-01T00:00:00Z")
	require.Equal(t, []string{"before"}, notesOf(t, api, search), "a note on the edge is in the range")

	found, err := api.DashboardNotes(noteCtx("ana"), DashboardNoteSearchCriteria{DashboardToken: "d1", Pagination: rdb.Pagination{PageNumber: 1, PageSize: 2}})
	require.NoError(t, err)
	require.Len(t, found.Results, 2)
	require.Equal(t, int32(4), found.Pagination.TotalRecords)
	require.Equal(t, "after", found.Results[0].Body)
}

func TestNoteTextAndTimesAreChecked(t *testing.T) {
	api := newTestApi(t)
	noteBoard(t, api, "d1")
	at := "2027-01-01T00:00:00Z"
	for name, req := range map[string]*DashboardNoteCreateRequest{
		"blank":         noteRequest("d1", " \t ", at, ""),
		"two lines":     noteRequest("d1", "a\nb", at, ""),
		"bidi override": noteRequest("d1", "a\u202eb", at, ""),
		"no start":      noteRequest("d1", "x", "yesterday", ""),
		"zero start":    noteRequest("d1", "x", "0001-01-01T00:00:00Z", ""),
		"empty range":   noteRequest("d1", "x", at, at),
	} {
		_, err := api.CreateDashboardNote(noteCtx("ana"), req)
		var refusal *integrity.Refusal
		require.ErrorAs(t, err, &refusal, name)
	}
	_, err := api.CreateDashboardNote(noteCtx("ana"), noteRequest("d1", strings.Repeat("é", 501), at, ""))
	_, limited := limit.As(err)
	require.True(t, limited, "%v", err)
	addNote(t, api, "d1", strings.Repeat("é", 500), at, "")

	require.Equal(t, "<b>x</b>", addNote(t, api, "d1", " <b>x</b> ", at, "").Body, "text is stored as written; whoever shows it escapes it")
}

func TestNotesAreCappedPerDashboard(t *testing.T) {
	api := newTestApi(t)
	api.noteLimit = 2
	noteBoard(t, api, "d1")
	noteBoard(t, api, "d2")
	at := "2027-01-01T00:00:00Z"
	first := addNote(t, api, "d1", "a", at, "")
	addNote(t, api, "d1", "b", at, "")
	_, err := api.CreateDashboardNote(noteCtx("ana"), noteRequest("d1", "c", at, ""))
	require.ErrorIs(t, err, ErrNoteLimit)
	addNote(t, api, "d2", "another board has its own", at, "")
	_, err = api.DeleteDashboardNote(noteCtx("ana"), first.ID)
	require.NoError(t, err)
	addNote(t, api, "d1", "c", at, "")
}

// Notes are the dashboard's, not the definition's: publishing, re-serving and rolling back leave
// them, and deleting the dashboard removes them, so a new dashboard under the token has none.
func TestNotesSurvivePublishAndRollbackAndLeaveWithTheDashboard(t *testing.T) {
	api := newTestApi(t)
	noteBoard(t, api, "d1")
	addNote(t, api, "d1", "pump replaced", "2027-01-01T00:00:00Z", "")
	ctx, all := noteCtx("ana"), DashboardNoteSearchCriteria{DashboardToken: "d1"}
	for range 2 {
		_, _, err := api.PublishDashboard(ctx, "d1", nil, nil, "ana", nil)
		require.NoError(t, err)
	}
	_, err := api.ActivateDashboardVersion(ctx, "d1", 1)
	require.NoError(t, err)
	_, err = api.RollbackDashboard(ctx, "d1", 1, nil)
	require.NoError(t, err)
	require.Equal(t, []string{"pump replaced"}, notesOf(t, api, all))

	_, err = api.DeleteDashboard(ctx, "d1")
	require.NoError(t, err)
	var left int64
	require.NoError(t, api.RDB.DB(ctx).Model(&DashboardNote{}).Count(&left).Error)
	require.Zero(t, left)
	noteBoard(t, api, "d1")
	require.Empty(t, notesOf(t, api, all))
}

func TestADeletedTenantWritesNoNotes(t *testing.T) {
	api := newTestApi(t)
	noteBoard(t, api, "d1")
	addNote(t, api, "d1", "a", "2027-01-01T00:00:00Z", "")
	api.TenantDeleted = func(string) bool { return true }
	var gone *TenantDeletedError
	_, err := api.CreateDashboardNote(noteCtx("ana"), noteRequest("d1", "b", "2027-01-01T00:00:00Z", ""))
	require.ErrorAs(t, err, &gone)
}

// A public share link shows no note and does not say the charts have any.
func TestAPublicShareLinkNeverShowsNotes(t *testing.T) {
	e := newShareEnv(t)
	e.publish(t, "tenant-a", "noted", strings.Replace(shareDefinition, `"markAlarms": true`, `"markNotes": true`, 1), "acme")
	_, err := e.api.CreateDashboardNote(e.admin("tenant-a"), noteRequest("noted", "pump replaced", "2027-01-01T00:00:00Z", ""))
	require.NoError(t, err)
	_, cred, err := e.api.CreateDashboardShareLink(e.admin("tenant-a"), "noted", "acme", 1, nil)
	require.NoError(t, err)
	answer := e.call(t, cred, dashboardBody())
	require.Contains(t, string(answer.body["data"]), "Valve", "the board itself is served")
	require.NotContains(t, string(answer.body["data"]), "pump replaced")
	require.NotContains(t, string(answer.body["data"]), "markNotes")
	// The link's credential opens no other document.
	require.Nil(t, e.call(t, cred, `{"query":"{ dashboardNotes(criteria: {dashboardToken: \"noted\", pageNumber: 1, pageSize: 1}) { canCreate } }"}`).body["data"])
}
