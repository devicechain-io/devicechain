// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// maxNoteRunes bounds a note's text, in characters; the column holds the same number.
const maxNoteRunes = 500

// maxNotesPerDashboard bounds the notes stored for one dashboard.
const maxNotesPerDashboard = 1000

// ErrNoteLimit refuses only creation; existing notes stay readable, editable and deletable.
var ErrNoteLimit = &noteLimitError{}

type noteLimitError struct{}

func (*noteLimitError) Error() string {
	return fmt.Sprintf("dashboard has reached the limit of %d notes; delete old notes to add another", maxNotesPerDashboard)
}

func (*noteLimitError) Extensions() map[string]any {
	return map[string]any{"code": "DASHBOARD_NOTE_LIMIT"}
}

func invalidNote(format string, args ...any) error {
	return integrity.NewRefusal(integrity.ClassInvalid, fmt.Sprintf(format, args...))
}

// NoteRights is what the caller may do with notes. The zero value may do nothing.
type NoteRights struct {
	// Author is the caller's sign-in name when they may write notes, and empty when they may not.
	Author string
	// Manager may delete anybody's note.
	Manager bool
}

func (r NoteRights) CanDelete(n *DashboardNote) bool {
	return r.Manager || (r.Author != "" && n.Author == r.Author)
}

// NoteRightsOf decides who writes notes: a signed-in person of the whole tenant who can read
// dashboards and holds dashboard:write or alarm:write, the authority of the people who work with
// what the charts show. dashboard:read alone does not, because every member holds it and a note is
// text the whole tenant reads. An assistant's token never does, and neither does a member limited
// to part of the tenant, whose text the other customers of a shared dashboard would see. The error
// says why the caller has no rights.
func NoteRightsOf(ctx context.Context) (NoteRights, error) {
	if err := auth.Authorize(ctx, auth.DashboardRead); err != nil {
		return NoteRights{}, err
	}
	if err := auth.AuthorizeAny(ctx, auth.DashboardWrite, auth.AlarmWrite); err != nil {
		return NoteRights{}, err
	}
	claims, _ := auth.ClaimsFromContext(ctx)
	if claims.TokenType != auth.TokenTypeAccess || auth.IsAgentOrigin(claims) {
		return NoteRights{}, auth.ErrForbidden
	}
	author := claims.Email
	if author == "" {
		author = claims.Username
	}
	if author == "" {
		return NoteRights{}, auth.ErrForbidden
	}
	return NoteRights{Author: author, Manager: auth.Authorize(ctx, auth.DashboardWrite) == nil}, nil
}

// noteText is the stored form of a note's text: one line of plain text. Control characters and
// bidirectional overrides are refused, since they could make a note read as something else.
func noteText(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", invalidNote("a note needs text")
	}
	if n := utf8.RuneCountInString(text); n > maxNoteRunes {
		return "", limit.Exceeded("note characters", n, maxNoteRunes)
	}
	if !utf8.ValidString(text) || strings.ContainsFunc(text, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029'
	}) {
		return "", invalidNote("a note is one line of plain text: line breaks and control characters are not allowed")
	}
	return text, nil
}

// noteTime parses an RFC 3339 time to the precision the database stores.
func noteTime(field, raw string) (time.Time, error) {
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, invalidNote("%s must be an RFC 3339 timestamp", field)
	}
	if at.Unix() < 0 {
		return time.Time{}, invalidNote("%s must not be before 1970", field)
	}
	return at.UTC().Truncate(time.Microsecond), nil
}

func checkNoteRange(start time.Time, end *time.Time) error {
	if end != nil && !end.After(start) {
		return invalidNote("endsAt must be after startsAt")
	}
	return nil
}

// noteDashboard finds the dashboard without its definition. gorm.ErrRecordNotFound also answers a
// member limited to part of the tenant for a dashboard not shared with it or never published.
func (api *Api) noteDashboard(ctx context.Context, token string) (uint, error) {
	var dash Dashboard
	query := api.RDB.DB(ctx).Select("id").Where("token = ?", token)
	if _, scoped := auth.ScopeFromContext(ctx); scoped {
		query = query.Where("published_version IS NOT NULL")
	}
	if err := query.First(&dash).Error; err != nil {
		return 0, err
	}
	return dash.ID, nil
}

// CreateDashboardNote pins a note to a time on the dashboard's charts.
func (api *Api) CreateDashboardNote(ctx context.Context, request *DashboardNoteCreateRequest) (*DashboardNote, error) {
	rights, err := NoteRightsOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := api.refuseDeletedTenant(ctx); err != nil {
		return nil, err
	}
	note := &DashboardNote{ID: uuid.NewString(), Author: rights.Author}
	if note.Body, err = noteText(request.Text); err != nil {
		return nil, err
	}
	if note.StartsAt, err = noteTime("startsAt", request.StartsAt); err != nil {
		return nil, err
	}
	if request.EndsAt != nil {
		end, err := noteTime("endsAt", *request.EndsAt)
		if err != nil {
			return nil, err
		}
		note.EndsAt = &end
	}
	if err := checkNoteRange(note.StartsAt, note.EndsAt); err != nil {
		return nil, err
	}
	if note.DashboardID, err = api.noteDashboard(ctx, request.DashboardToken); err != nil {
		return nil, err
	}

	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// The dashboard row serializes writers for the count, and holds off a delete.
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
			Where("id = ?", note.DashboardID).First(&Dashboard{}).Error; err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&DashboardNote{}).Where("dashboard_id = ?", note.DashboardID).Count(&count).Error; err != nil {
			return err
		}
		if count >= api.noteCap() {
			return ErrNoteLimit
		}
		return tx.Create(note).Error
	})
	if err != nil {
		return nil, err
	}
	return note, nil
}

func (api *Api) noteCap() int64 {
	if api.noteLimit != 0 {
		return api.noteLimit
	}
	return maxNotesPerDashboard
}

// DeleteDashboardNote deletes the caller's own note, or anybody's for a dashboard manager. It
// reports false when there is no such note.
func (api *Api) DeleteDashboardNote(ctx context.Context, id string) (bool, error) {
	rights, err := NoteRightsOf(ctx)
	if err != nil {
		return false, err
	}
	query := api.RDB.DB(ctx).Where("id = ?", id)
	if !rights.Manager {
		query = query.Where("author = ?", rights.Author)
	}
	res := query.Delete(&DashboardNote{})
	if res.Error != nil || res.RowsAffected > 0 {
		return res.Error == nil, res.Error
	}
	var others int64
	if err := api.RDB.DB(ctx).Model(&DashboardNote{}).Where("id = ?", id).Count(&others).Error; err != nil {
		return false, err
	}
	if others > 0 {
		return false, auth.ErrForbidden
	}
	return false, nil
}

// DashboardNotes returns one page of a dashboard's notes that touch the asked time range, newest
// first. gorm.ErrRecordNotFound when the caller can see no such dashboard.
//
// 🔴 A MEMBER LIMITED TO PART OF THE TENANT READS ONLY NOTES THAT NAME NO DEVICE. The dashboard
// may be shared with several customers, and nothing here knows whose device a note is about.
func (api *Api) DashboardNotes(ctx context.Context, search DashboardNoteSearchCriteria) (*DashboardNoteSearchResults, error) {
	var from, to *time.Time
	for _, side := range []struct {
		field string
		raw   *string
		out   **time.Time
	}{{"from", search.From, &from}, {"to", search.To, &to}} {
		if side.raw == nil {
			continue
		}
		at, err := noteTime(side.field, *side.raw)
		if err != nil {
			return nil, err
		}
		*side.out = &at
	}
	dashboardID, err := api.noteDashboard(ctx, search.DashboardToken)
	if err != nil {
		return nil, err
	}
	_, scoped := auth.ScopeFromContext(ctx)

	out := &DashboardNoteSearchResults{Results: make([]DashboardNote, 0)}
	out.Pagination, err = api.RDB.FindPage(ctx, &DashboardNote{}, func(q *gorm.DB) *gorm.DB {
		q = q.Where("dashboard_id = ?", dashboardID)
		if scoped {
			q = q.Where("device_id IS NULL")
		}
		if from != nil {
			q = q.Where("COALESCE(ends_at, starts_at) >= ?", *from)
		}
		if to != nil {
			q = q.Where("starts_at <= ?", *to)
		}
		return q
	}, search.Pagination, &out.Results)
	if err != nil {
		return nil, err
	}
	return out, nil
}
