// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-dashboard-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	util "github.com/devicechain-io/dc-microservice/graphql"
	gql "github.com/graph-gophers/graphql-go"
	"gorm.io/gorm"
)

// DashboardNoteResolver serves one note and what the caller may do with it.
type DashboardNoteResolver struct {
	M      model.DashboardNote
	rights model.NoteRights
	// scoped callers are other companies' people: they read the text, not who wrote it.
	scoped bool
}

func (r *DashboardNoteResolver) ID() gql.ID           { return gql.ID(r.M.ID) }
func (r *DashboardNoteResolver) Text() string         { return r.M.Body }
func (r *DashboardNoteResolver) StartsAt() string     { return *util.FormatTime(r.M.StartsAt.UTC()) }
func (r *DashboardNoteResolver) DeviceToken() *string { return r.M.DeviceToken }
func (r *DashboardNoteResolver) CreatedAt() string    { return *util.FormatTime(r.M.CreatedAt.UTC()) }
func (r *DashboardNoteResolver) UpdatedAt() string    { return *util.FormatTime(r.M.UpdatedAt.UTC()) }
func (r *DashboardNoteResolver) CanEdit() bool        { return r.rights.CanEdit(&r.M) }
func (r *DashboardNoteResolver) CanDelete() bool      { return r.rights.CanDelete(&r.M) }
func (r *DashboardNoteResolver) EndsAt() *string {
	if r.M.EndsAt == nil {
		return nil
	}
	return util.FormatTime(r.M.EndsAt.UTC())
}
func (r *DashboardNoteResolver) Author() *string {
	if r.scoped {
		return nil
	}
	return &r.M.Author
}

// DashboardNoteSearchResultsResolver serves a page of notes.
type DashboardNoteSearchResultsResolver struct {
	M      model.DashboardNoteSearchResults
	rights model.NoteRights
	scoped bool
	S      *SchemaResolver
	C      context.Context
}

func (r *DashboardNoteSearchResultsResolver) Results() []*DashboardNoteResolver {
	out := make([]*DashboardNoteResolver, 0, len(r.M.Results))
	for _, note := range r.M.Results {
		out = append(out, &DashboardNoteResolver{M: note, rights: r.rights, scoped: r.scoped})
	}
	return out
}

func (r *DashboardNoteSearchResultsResolver) Pagination() *SearchResultsPaginationResolver {
	return &SearchResultsPaginationResolver{M: r.M.Pagination, S: r.S, C: r.C}
}

func (r *DashboardNoteSearchResultsResolver) CanCreate() bool { return r.rights.Author != "" }

// DashboardNotes reads a dashboard's notes. The model narrows what a scoped member reads.
func (r *SchemaResolver) DashboardNotes(ctx context.Context, args struct {
	Criteria model.DashboardNoteSearchCriteria
}) (*DashboardNoteSearchResultsResolver, error) {
	scope, err := auth.AuthorizeScoped(ctx, auth.DashboardRead)
	if err != nil {
		return nil, err
	}
	found, err := r.GetApi(ctx).DashboardNotes(ctx, args.Criteria)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// A caller who may not write has no rights, which is an answer here and not a failure.
	rights, _ := model.NoteRightsOf(ctx)
	return &DashboardNoteSearchResultsResolver{M: *found, rights: rights, scoped: scope.IsScoped(), S: r, C: ctx}, nil
}

// CreateDashboardNote writes a note. The model enforces who may.
func (r *SchemaResolver) CreateDashboardNote(ctx context.Context, args struct {
	Request model.DashboardNoteCreateRequest
}) (*DashboardNoteResolver, error) {
	return written(ctx)(r.GetApi(ctx).CreateDashboardNote(ctx, &args.Request))
}

// UpdateDashboardNote changes the caller's own note. The model enforces who may.
func (r *SchemaResolver) UpdateDashboardNote(ctx context.Context, args struct {
	Id      gql.ID
	Request model.DashboardNoteUpdateRequest
}) (*DashboardNoteResolver, error) {
	return written(ctx)(r.GetApi(ctx).UpdateDashboardNote(ctx, string(args.Id), &args.Request))
}

// written serves the note a write returned, with the writer's rights on it.
func written(ctx context.Context) func(*model.DashboardNote, error) (*DashboardNoteResolver, error) {
	return func(note *model.DashboardNote, err error) (*DashboardNoteResolver, error) {
		if err != nil {
			return nil, err
		}
		rights, err := model.NoteRightsOf(ctx)
		return &DashboardNoteResolver{M: *note, rights: rights}, err
	}
}

// DeleteDashboardNote deletes a note. The model enforces who may.
func (r *SchemaResolver) DeleteDashboardNote(ctx context.Context, args struct{ Id gql.ID }) (bool, error) {
	return r.GetApi(ctx).DeleteDashboardNote(ctx, string(args.Id))
}
