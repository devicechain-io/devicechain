// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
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

// ErrNoteDevicesUnverifiable refuses a note about a device, and a read for one, when
// device-management cannot be asked which device the token names.
var ErrNoteDevicesUnverifiable = errors.New("notes about a device are not available: devices cannot be looked up, " +
	"because the device-management endpoint or service secret is not configured")

// DeviceIdentifier asks device-management which device a token names now. found is false when it
// names none; an error means the answer could not be obtained.
type DeviceIdentifier interface {
	DeviceID(ctx context.Context, tenant, token string) (id int64, found bool, err error)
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

func (r NoteRights) CanEdit(n *DashboardNote) bool   { return r.Author != "" && n.Author == r.Author }
func (r NoteRights) CanDelete(n *DashboardNote) bool { return r.Manager || r.CanEdit(n) }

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

func (api *Api) noteDevice(ctx context.Context, token string) (int64, bool, error) {
	if api.NoteDevices == nil {
		return 0, false, ErrNoteDevicesUnverifiable
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return 0, false, core.ErrNoTenant
	}
	id, found, err := api.NoteDevices.DeviceID(ctx, tenant, token)
	if err != nil {
		return 0, false, fmt.Errorf("the device could not be checked: %w", err)
	}
	return id, found, nil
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
	if request.DeviceToken != nil {
		// The lookup runs under this service's own token, so it says nothing about the author.
		if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
			return nil, err
		}
		id, found, err := api.noteDevice(ctx, *request.DeviceToken)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, fmt.Errorf("%w: device %q does not exist", gorm.ErrRecordNotFound, *request.DeviceToken)
		}
		note.DeviceToken, note.DeviceID = request.DeviceToken, &id
	}

	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// The dashboard row serializes writers for the count, and holds off a delete. By id: the
		// token may name another dashboard since the device was looked up.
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

// UpdateDashboardNote changes the caller's own note. Another person's note is refused, for a
// dashboard manager too: the text stands under its author's name.
func (api *Api) UpdateDashboardNote(ctx context.Context, id string, request *DashboardNoteUpdateRequest) (*DashboardNote, error) {
	rights, err := NoteRightsOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := api.refuseDeletedTenant(ctx); err != nil {
		return nil, err
	}
	var note DashboardNote
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(&note).Error; err != nil {
			return err
		}
		if !rights.CanEdit(&note) {
			return auth.ErrForbidden
		}
		changes, err := request.changes(&note)
		if err != nil || len(changes) == 0 {
			return err
		}
		return tx.Model(&note).Where("author = ?", rights.Author).Updates(changes).Error
	})
	if err != nil {
		return nil, err
	}
	return &note, nil
}

// changes folds the request onto the stored note and returns the columns it names.
func (r *DashboardNoteUpdateRequest) changes(note *DashboardNote) (map[string]any, error) {
	changes := map[string]any{}
	start, end := note.StartsAt, note.EndsAt
	if r.Text.Set {
		raw, err := r.Text.ApplyToRequired("text", note.Body)
		if err != nil {
			return nil, err
		}
		if changes["body"], err = noteText(raw); err != nil {
			return nil, err
		}
	}
	if r.StartsAt.Set {
		raw, err := r.StartsAt.ApplyToRequired("startsAt", "")
		if err != nil {
			return nil, err
		}
		if start, err = noteTime("startsAt", raw); err != nil {
			return nil, err
		}
		changes["starts_at"] = start
	}
	if r.EndsAt.Set {
		end = nil
		if r.EndsAt.Value != nil {
			at, err := noteTime("endsAt", *r.EndsAt.Value)
			if err != nil {
				return nil, err
			}
			end = &at
		}
		stored := sql.NullTime{}
		if end != nil {
			stored = sql.NullTime{Time: *end, Valid: true}
		}
		changes["ends_at"] = stored
	}
	return changes, checkNoteRange(start, end)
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
	deviceID := int64(0)
	if !scoped && search.DeviceToken != nil {
		if deviceID, err = api.notedDevice(ctx, dashboardID, *search.DeviceToken); err != nil {
			return nil, err
		}
	}

	out := &DashboardNoteSearchResults{Results: make([]DashboardNote, 0)}
	out.Pagination, err = api.RDB.FindPage(ctx, &DashboardNote{}, func(q *gorm.DB) *gorm.DB {
		q = q.Where("dashboard_id = ?", dashboardID)
		switch {
		case scoped || (search.DeviceToken != nil && deviceID == 0):
			q = q.Where("device_id IS NULL")
		case search.DeviceToken != nil:
			q = q.Where("(device_id IS NULL OR device_id = ?)", deviceID)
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

// notedDevice is the id of the device the token names now, or 0 when it names none. A dashboard
// without a note about any device needs no lookup, so its charts never depend on one.
func (api *Api) notedDevice(ctx context.Context, dashboardID uint, token string) (int64, error) {
	var about int64
	if err := api.RDB.DB(ctx).Model(&DashboardNote{}).
		Where("dashboard_id = ? AND device_id IS NOT NULL", dashboardID).Count(&about).Error; err != nil {
		return 0, err
	}
	if about == 0 {
		return 0, nil
	}
	id, _, err := api.noteDevice(ctx, token)
	return id, err
}
