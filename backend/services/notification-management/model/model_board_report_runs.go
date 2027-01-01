// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// What became of a run, or of one person's mail in it. A mail is never PARTIAL and a run never
// SENDING or UNKNOWN. The sets are served as strings and will grow.
const (
	ReportPending = "PENDING"
	// ReportSending is a mail being handed over. It is stored before the mail server is called, so a
	// pod that dies meanwhile leaves it behind, and the next pass knows not to send again.
	ReportSending = "SENDING"
	ReportSent    = "SENT"
	// ReportPartial is a run some people got and some did not, through a fault.
	ReportPartial = "PARTIAL"
	ReportFailed  = "FAILED"
	// ReportUnknown is a mail the server may or may not have taken. It is not sent again: a rare
	// missing mail, visible in the history, is better than one sent twice.
	ReportUnknown = "UNKNOWN"
	// ReportSkipped is a mail withheld by a rule, not a fault.
	ReportSkipped = "SKIPPED"
	// ReportMissed is a firing nothing was sent for because it was too long ago.
	ReportMissed = "MISSED"
)

// Why. Also served as strings.
const (
	ReportReasonOwner       = "OWNER_NOT_ALLOWED"     // the owner may no longer own a report
	ReportReasonAgreement   = "AGREEMENT_ENDED"       // the owner has to save the report again
	ReportReasonDisabled    = "REPORTS_DISABLED"      // the operator switched reports off
	ReportReasonDashboard   = "DASHBOARD_UNAVAILABLE" // gone, not published, or not the owner's to open
	ReportReasonUnreachable = "NOT_READABLE_NOW"      // another service did not answer
	ReportReasonMail        = "MAIL_NOT_ACCEPTED"     // the channel or its server refused
	ReportReasonUnconfirmed = "MAIL_NOT_CONFIRMED"    // the connection ended before the answer
	ReportReasonMember      = "NOT_A_MEMBER"          // not a current member who sees the whole tenant
	ReportReasonStopped     = "STOPPED"               // the person stopped it, or was taken off the list
	ReportReasonPaused      = "PAUSED"
	ReportReasonLate        = "TOO_LATE"
)

// ErrMailUnconfirmed marks a send whose message was handed over completely and never answered.
var ErrMailUnconfirmed = errors.New("the mail server did not confirm the message")

// BoardReportRun is one firing of a report.
type BoardReportRun struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	rdb.TenantScoped
	ReportID uint `gorm:"not null"`
	// CSVPermission pins the owner's consent at planning. Older planners leave it NULL.
	CSVPermission *string `gorm:"size:36" json:"-"`
	// ScheduledFor is when the schedule fired, and the end of the period the report covers.
	ScheduledFor time.Time `gorm:"not null"`
	Status       string    `gorm:"not null;size:16"`
	Reason       *string   `gorm:"size:32"`
	Attempts     int16     `gorm:"not null;default:0"`
	// NextAttemptAt is when a PENDING run is due; nil once it is settled.
	NextAttemptAt *time.Time
	FinishedAt    *time.Time

	Deliveries []BoardReportDelivery `gorm:"foreignKey:RunID"`
}

// DefaultOrder implements rdb.Sortable: the newest firing first, tiebroken on the row id.
func (BoardReportRun) DefaultOrder() string {
	return "board_report_runs.scheduled_for DESC, board_report_runs.id DESC"
}

// BoardReportRunSearchCriteria pages one report's runs.
type BoardReportRunSearchCriteria struct {
	rdb.Pagination
	ReportToken string
}

// BoardReportRunSearchResults is a page of runs.
type BoardReportRunSearchResults struct {
	Results    []BoardReportRun
	Pagination rdb.SearchResultsPagination
}

// BoardReportDelivery is one person's mail of a run.
type BoardReportDelivery struct {
	ID uint `gorm:"primarykey"`
	rdb.TenantScoped
	RunID  uint    `gorm:"not null"`
	Email  string  `gorm:"not null;size:320"`
	Status string  `gorm:"not null;size:16"`
	Reason *string `gorm:"size:32"`
	// MessageID is the same in every attempt, so a mail program can recognise a repeat.
	MessageID   string `gorm:"not null;size:64"`
	AttemptedAt *time.Time
}
