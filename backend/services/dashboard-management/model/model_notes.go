// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// DashboardNote is a short text a person pinned to a time on a dashboard's charts. It belongs to
// the dashboard, not to its definition: publishing, rolling back and re-serving a version leave
// every note as it is.
//
// DeviceToken and DeviceID are both set or both nil. The id pins the device the author meant, so a
// device created later under a reused token does not inherit the note.
type DashboardNote struct {
	rdb.TenantScoped
	ID          string    `gorm:"primaryKey;size:36"`
	DashboardID uint      `gorm:"not null"`
	DeviceToken *string   `gorm:"size:128"`
	DeviceID    *int64    `gorm:"column:device_id"`
	StartsAt    time.Time `gorm:"not null"`
	// EndsAt is nil for a note about a moment.
	EndsAt *time.Time
	Body   string `gorm:"not null;size:500"`
	// Author is the sign-in name of the person who wrote it, and what "own" is decided by.
	Author    string    `gorm:"not null;size:256"`
	CreatedAt time.Time `gorm:"not null"`
	UpdatedAt time.Time `gorm:"not null"`
}

// DefaultOrder implements rdb.Sortable: the newest moment first, so a capped page keeps it.
func (DashboardNote) DefaultOrder() string {
	return "dashboard_notes.starts_at DESC, dashboard_notes.id ASC"
}

// ScopedBy admits a member limited to part of the tenant to the notes of a dashboard shared with
// it, read-only. DashboardNotes narrows them further, to notes that name no device.
func (DashboardNote) ScopedBy() rdb.ScopeRule { return rdb.AnchorTable(shareSet("DashboardID")) }

// DashboardNoteCreateRequest is the data required to create a note. Times are RFC 3339.
type DashboardNoteCreateRequest struct {
	DashboardToken string
	DeviceToken    *string
	StartsAt       string
	EndsAt         *string
	Text           string
}

// DashboardNoteUpdateRequest is a partial update: an omitted field is kept. Only endsAt can be
// cleared, which turns a range into a moment. The dashboard and the device cannot change.
type DashboardNoteUpdateRequest struct {
	StartsAt dcgraphql.OptionalString
	EndsAt   dcgraphql.OptionalString
	Text     dcgraphql.OptionalString
}

// DashboardNoteSearchCriteria selects a dashboard's notes. A nil From or To leaves that side open. With a
// DeviceToken the result is what that device's chart shows: the notes about the whole dashboard
// and those about the device.
type DashboardNoteSearchCriteria struct {
	rdb.Pagination
	DashboardToken string
	From, To       *string
	DeviceToken    *string
}

// DashboardNoteSearchResults is a page of notes plus its pagination info.
type DashboardNoteSearchResults struct {
	Results    []DashboardNote
	Pagination rdb.SearchResultsPagination
}
