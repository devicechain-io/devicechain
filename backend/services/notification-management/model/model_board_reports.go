// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
)

const (
	// MaxBoardReports bounds a tenant's reports. Each holds one slot, 1 to this.
	MaxBoardReports = 20
	// MaxBoardReportRecipients bounds the people one report is sent to.
	MaxBoardReportRecipients = boardreport.MaxRecipients
)

// Why a report is paused. The set is served as a string and will grow.
const (
	BoardReportPausedByOwner = "OWNER"
	BoardReportPausedByAdmin = "ADMINISTRATOR"
)

var (
	// ErrBoardReportsDisabled refuses saving a report in a tenant the operator has not enabled
	// reports for. Reading, pausing, stopping and deleting still work there.
	ErrBoardReportsDisabled = &boardReportsDisabledError{}
	// ErrBoardReportMoved refuses a save made from an older copy of the report.
	ErrBoardReportMoved = rdb.NewStaleWriteError("board report")
	// ErrChannelInUseByReport refuses deleting a channel a report is sent through.
	ErrChannelInUseByReport = integrity.NewRefusal(integrity.ClassReference, "notification channel is still used by a board report and cannot be deleted")
)

type boardReportsDisabledError struct{}

func (*boardReportsDisabledError) Error() string {
	return "board reports are not enabled for this tenant"
}

func (*boardReportsDisabledError) Extensions() map[string]any {
	return map[string]any{"code": "BOARD_REPORTS_DISABLED"}
}

// BoardReport is a published dashboard emailed on a schedule (Preview), read with the rights its
// owner holds at the moment it is sent.
type BoardReport struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	// UpdatedAt is the version a save is checked against.
	UpdatedAt time.Time
	rdb.TenantScoped
	rdb.TokenReference
	Slot int16  `gorm:"not null"`
	Name string `gorm:"not null;size:256"`

	// The dashboard is pinned by id: one deleted and made again under the same token is another.
	DashboardID    int64  `gorm:"not null"`
	DashboardToken string `gorm:"not null;size:128"`
	ChannelID      uint   `gorm:"not null"`

	// Owner is the sign-in address of the member who last saved the report, and Permission the
	// record of their agreement in user-management (core/boardreport). It is never served.
	Owner               string    `gorm:"not null;size:320"`
	Permission          string    `gorm:"not null;size:36" json:"-"`
	PermissionExpiresAt time.Time `gorm:"not null"`
	// An older writer renews Permission without knowing about this column.
	CSVPermission *string `gorm:"size:36" json:"-"`

	Cron       string `gorm:"not null;size:128"`
	TimeZone   string `gorm:"not null;size:64"`
	WindowDays int16  `gorm:"not null"`

	// NextFireAt is the first firing nothing has been planned for (BoardReportRunner). Nil is a
	// report saved before there was a schedule to follow: it starts at the next pass.
	NextFireAt *time.Time

	PausedAt    *time.Time
	PauseReason *string `gorm:"size:32"`

	// The tests sent in the hour that began at TestWindow (MaxBoardReportTests). Not part of the
	// report's version: sending a test must not refuse an edit in progress.
	TestWindow *time.Time
	TestCount  int16 `gorm:"not null;default:0"`

	Channel    *NotificationChannel   `gorm:"foreignKey:ChannelID"`
	Recipients []BoardReportRecipient `gorm:"foreignKey:ReportID"`
}

// AttachCSV reports whether the owner opted in on this save.
func (r *BoardReport) AttachCSV() bool {
	return r.Permission != "" && r.CSVPermission != nil && *r.CSVPermission == r.Permission
}

// DefaultOrder implements rdb.Sortable: newest first, tiebroken on the row id.
func (BoardReport) DefaultOrder() string {
	return "board_reports.created_at DESC, board_reports.id DESC"
}

// BoardReportRecipient is one member a report is sent to. A person who stopped a report stays
// stopped when its owner takes them off the list and puts them back, so the row is kept.
type BoardReportRecipient struct {
	ID uint `gorm:"primarykey"`
	rdb.TenantScoped
	ReportID  uint   `gorm:"not null"`
	Email     string `gorm:"not null;size:320"`
	StoppedAt *time.Time
	RemovedAt *time.Time
}

// BoardReportSaveRequest is a report's whole definition.
type BoardReportSaveRequest struct {
	Token             string
	ExpectedUpdatedAt *string
	Name              string
	DashboardToken    string
	ChannelToken      string
	Recipients        []string
	Cron              string
	TimeZone          string
	WindowDays        int32
	AttachCSV         *bool
}

// BoardReportSearchCriteria pages and filters the reports a member may see.
type BoardReportSearchCriteria struct {
	rdb.Pagination
	DashboardToken *string
}

// BoardReportSearchResults is a page of reports.
type BoardReportSearchResults struct {
	Results    []BoardReport
	Pagination rdb.SearchResultsPagination
}
