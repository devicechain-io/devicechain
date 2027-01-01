// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"html"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/emailaddr"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/schedule"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ReportPermissions records and ends a person's agreement that a report is read with their rights.
type ReportPermissions interface {
	Create(ctx context.Context, tenant, ownerToken string) (boardreport.Permission, error)
	Revoke(ctx context.Context, tenant, id string) error
	// Token asks for a short-lived token carrying what the owner may read now, and which of
	// recipients may be sent it. A refusal is part of the answer.
	Token(ctx context.Context, tenant, id string, recipients []string) (boardreport.Token, error)
}

// ReportSender composes a report and mails it.
type ReportSender interface {
	// Compose reads the board with bearer over the period that ends at occasion.End. Nothing is sent.
	Compose(ctx context.Context, report *BoardReport, bearer string, occasion ReportOccasion) (ReportEmail, error)
	Mail(ctx context.Context, channel *NotificationChannel, to string, email ReportEmail) error
}

// ReportOccasion is why a report is composed.
type ReportOccasion struct {
	End       time.Time // of the period it covers
	Test      bool      // sent to its owner by hand
	Late      bool      // sent well after it was due
	AttachCSV bool
}

// ReportEmail is a composed report, the same content as text and as HTML. MessageID is the local
// part of the mail's id; a mail without one is given a new one.
type ReportEmail struct {
	Subject, Text, HTML, MessageID string
	// PDF is the report with its charts, to be attached under PDFName. Empty for none.
	PDF     []byte
	PDFName string
	CSV     []ReportCSVFile
}

// ReportCSVFile holds one generated widget attachment.
type ReportCSVFile struct {
	Name string
	Data []byte
}

// OmitCSV explains an all-or-nothing refusal in both forms of the rendered mail.
func (email *ReportEmail) OmitCSV(reason string) {
	email.CSV = nil
	note := "No CSV files are attached because " + reason + "."
	email.Text += "\n" + note + "\n"
	body, rest, closed := strings.Cut(email.HTML, "</body>")
	email.HTML = body + "<p>" + html.EscapeString(note) + "</p>\n"
	if closed {
		email.HTML += "</body>" + rest
	}
}

// PublishedBoards reads a dashboard's published version with a member's own token. A dashboard the
// member may not see, or that is not published, is nil.
type PublishedBoards interface {
	Published(ctx context.Context, bearer, dashboard string) (*PublishedBoard, error)
}

// PublishedBoard identifies the dashboard behind a token.
type PublishedBoard struct{ ID int64 }

// BoardReportPolicy enables board reports for the tenants it names. Nil is off.
type BoardReportPolicy struct {
	Tenants     map[string]bool
	Permissions ReportPermissions
	Boards      PublishedBoards
	Sender      ReportSender
}

// reportCaller is the member acting on a report.
type reportCaller struct {
	tenant, email string
	// admin may see, pause and delete every report of the tenant, and take one over: it holds both
	// member:write and report:write.
	admin bool
}

func callerOf(ctx context.Context) (reportCaller, *auth.Claims, error) {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok {
		return reportCaller{}, nil, auth.ErrUnauthenticated
	}
	return reportCaller{tenant: claims.Tenant, email: claims.Email,
		admin: claims.HasAuthority(auth.MemberWrite) && claims.HasAuthority(auth.ReportWrite)}, claims, nil
}

// changing is callerOf for an operation that writes. An owner stopping their own report needs only
// dashboard:read (they may have lost report:write since), so a token cut
// down to reading, held by an AI agent, an application or the report sender itself, is refused here.
func changing(ctx context.Context) (reportCaller, *auth.Claims, error) {
	caller, claims, err := callerOf(ctx)
	if err == nil && (claims.TokenType != auth.TokenTypeAccess || auth.IsAgentOrigin(claims)) {
		err = auth.ErrForbidden
	}
	return caller, claims, err
}

func (c reportCaller) manages(r *BoardReport) bool {
	return c.admin || (c.email != "" && r.Owner == c.email)
}

// BoardReportsEnabled reports whether the operator enabled reports for the caller's tenant.
func (api *Api) BoardReportsEnabled(ctx context.Context) bool {
	caller, _, err := callerOf(ctx)
	return err == nil && api.BoardReports != nil && api.BoardReports.Tenants[caller.tenant]
}

// ManagesBoardReport reports whether the caller may pause and delete the report.
func ManagesBoardReport(ctx context.Context, r *BoardReport) bool {
	caller, _, err := callerOf(ctx)
	return err == nil && caller.manages(r)
}

func invalidReport(format string, args ...any) error {
	return integrity.NewRefusal(integrity.ClassInvalid, fmt.Sprintf(format, args...))
}

// onceADay is a cron expression with one minute and one hour, so it fires at most once a day.
var onceADay = regexp.MustCompile(`^\s*\d{1,2}\s+\d{1,2}\s`)

// SaveBoardReport creates the report named by the request's token, or replaces its definition when
// the caller presents the version they read. The caller becomes its owner: their agreement is
// recorded again each time, so saving also renews it and ends a pause. Only the owner, or an
// administrator (reportCaller), may replace a report.
func (api *Api) SaveBoardReport(ctx context.Context, request *BoardReportSaveRequest) (*BoardReport, error) {
	caller, claims, err := changing(ctx)
	if err != nil {
		return nil, err
	}
	policy := api.BoardReports
	if policy == nil || !policy.Tenants[caller.tenant] {
		return nil, ErrBoardReportsDisabled
	}
	bearer, ok := auth.BearerFromContext(ctx)
	if !ok || caller.email == "" {
		return nil, invalidReport("a board report belongs to a person who is signed in")
	}
	recipients, err := reportDefinition(request, caller.email, claims.HasAuthority(auth.MemberRead))
	if err != nil {
		return nil, err
	}
	existing, err := api.findBoardReport(ctx, request.Token)
	if err != nil {
		return nil, err
	}
	if err := maySave(existing, request, caller); err != nil {
		return nil, err
	}
	channel, err := reportChannel(api.RDB.DB(ctx), request.ChannelToken)
	if err != nil {
		return nil, err
	}
	board, err := policy.Boards.Published(ctx, bearer, request.DashboardToken)
	if err != nil {
		return nil, err
	}
	if board == nil {
		return nil, invalidReport("the dashboard does not exist, is not published or is not yours to open")
	}
	permission, err := policy.Permissions.Create(ctx, caller.tenant, bearer)
	if err != nil {
		return nil, err
	}
	if permission.Refusal != "" {
		return nil, permissionRefused(permission.Refusal)
	}
	report := &BoardReport{TokenReference: rdb.TokenReference{Token: request.Token}, Name: strings.TrimSpace(request.Name),
		DashboardID: board.ID, DashboardToken: request.DashboardToken, ChannelID: channel.ID,
		Owner: caller.email, Permission: permission.ID, PermissionExpiresAt: permission.ExpiresAt,
		Cron: request.Cron, TimeZone: request.TimeZone, WindowDays: int16(request.WindowDays)}
	if request.AttachCSV != nil && *request.AttachCSV {
		report.CSVPermission = &report.Permission
	}
	// From now on: a firing between an earlier save, or a pause, and this one is not caught up.
	next, err := nextFire(report, time.Now())
	if err != nil {
		return nil, err
	}
	report.NextFireAt = &next
	var replaced string // the agreement the report had, which this save supersedes
	if existing != nil {
		replaced = existing.Permission
	}
	write := func() error {
		return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
			// The delete of a channel takes this row FOR UPDATE before it looks for reports.
			if locked, err := reportChannel(tx.Clauses(clause.Locking{Strength: "SHARE"}), request.ChannelToken); err != nil {
				return err
			} else if locked.ID != channel.ID {
				return invalidReport("the channel was replaced while the report was being saved; try again")
			}
			if existing == nil {
				if report.Slot, err = freeReportSlot(tx); err != nil {
					return err
				}
				if err := tx.Omit(clause.Associations).Create(report).Error; err != nil {
					return err
				}
			} else {
				report.ID = existing.ID
				if err := rdb.UpdateIfUnmoved(tx, existing, existing.UpdatedAt, map[string]any{
					"name": report.Name, "dashboard_id": report.DashboardID, "dashboard_token": report.DashboardToken,
					"channel_id": report.ChannelID, "owner": report.Owner, "permission": report.Permission,
					"csv_permission":        report.CSVPermission,
					"permission_expires_at": report.PermissionExpiresAt, "cron": report.Cron, "time_zone": report.TimeZone,
					"window_days": report.WindowDays, "next_fire_at": next, "paused_at": nil, "pause_reason": nil,
				}, ErrBoardReportMoved); err != nil {
					return err
				}
			}
			return replaceRecipients(tx, report.ID, recipients)
		})
	}
	err = write()
	// Another save took the slot this one picked. The caller is not told "already exists" for that:
	// it is tried again, and refused as taken only when the token is.
	for try := 0; existing == nil && conflict.Is(err); try++ {
		taken, findErr := api.findBoardReport(ctx, request.Token)
		switch {
		case findErr != nil:
			err = findErr
		case taken != nil:
			err = reportExists(request.Token)
		case try == MaxBoardReports:
			err = errors.New("too many board reports were being saved at once; try again")
		default:
			err = write()
			continue
		}
		break
	}
	if err != nil {
		api.endPermission(ctx, caller.tenant, permission.ID)
		return nil, err
	}
	api.endPermission(ctx, caller.tenant, replaced)
	return api.BoardReport(ctx, request.Token)
}

func reportExists(token string) error {
	return conflict.Errorf("a board report with token %q already exists", token)
}

// maySave decides whether caller may write the report the request names.
func maySave(existing *BoardReport, request *BoardReportSaveRequest, caller reportCaller) error {
	switch {
	case existing == nil && request.ExpectedUpdatedAt != nil:
		return ErrBoardReportMoved // deleted since it was read
	case existing == nil:
		return nil
	case !caller.manages(existing):
		return auth.ErrForbidden
	case request.ExpectedUpdatedAt == nil:
		return reportExists(request.Token)
	}
	return rdb.RefuseIfMoved(existing.UpdatedAt, request.ExpectedUpdatedAt, ErrBoardReportMoved)
}

// reportDefinition validates everything a request carries that needs no lookup, and returns its
// recipients without repeats. Naming anybody but yourself needs member:read, because the answer
// shows who is a member.
func reportDefinition(request *BoardReportSaveRequest, self string, mayName bool) ([]string, error) {
	if name := strings.TrimSpace(request.Name); name == "" || len(name) > 256 {
		return nil, invalidReport("a report needs a name of at most 256 bytes")
	}
	if !slices.Contains([]int32{1, 7, 31}, request.WindowDays) {
		return nil, invalidReport("windowDays must be 1, 7 or 31")
	}
	if len(request.Cron) > 128 || !onceADay.MatchString(request.Cron) {
		return nil, invalidReport("a report is sent at most once a day: the cron expression must name one minute and one hour")
	}
	if _, err := schedule.New(schedule.Spec{Kind: schedule.KindCron, Zone: request.TimeZone, Cron: request.Cron}); err != nil {
		return nil, invalidReport("%v", err)
	}
	var recipients []string
	for _, raw := range request.Recipients {
		// The form user-management keeps a member's address in, so the two can be compared.
		email, err := emailaddr.Canonical(raw)
		if err != nil || len(email) > 320 || strings.ContainsAny(email, "\r\n\t <>,;") {
			return nil, invalidReport("%q is not an email address", raw)
		}
		if email != self && !mayName {
			return nil, invalidReport("sending a report to other people needs the authority member:read")
		}
		if !slices.Contains(recipients, email) {
			recipients = append(recipients, email)
		}
	}
	if len(recipients) == 0 || len(recipients) > MaxBoardReportRecipients {
		return nil, invalidReport("a report needs 1 to %d recipients", MaxBoardReportRecipients)
	}
	return recipients, nil
}

// reportChannel reads the channel a report is to be sent through: an enabled SMTP channel with an
// encrypted connection.
func reportChannel(db *gorm.DB, token string) (*NotificationChannel, error) {
	var channel NotificationChannel
	err := db.Where("token = ?", token).Take(&channel).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, invalidReport("no notification channel has the token %q", token)
	}
	if err != nil {
		return nil, err
	}
	if err := ReportChannelUsable(&channel); err != nil {
		return nil, err
	}
	return &channel, nil
}

// ReportChannelUsable refuses a channel a report may not be sent through. Nil is one that was
// deleted or switched off.
func ReportChannelUsable(channel *NotificationChannel) error {
	if channel == nil || channel.ChannelType != ChannelTypeSMTP || !channel.Enabled {
		return invalidReport("a report is sent through an enabled smtp channel")
	}
	config, err := ParseSMTPConfig(channel.Token, dcgraphql.MetadataStr(channel.Config))
	if err != nil {
		return invalidReport("%v", err)
	}
	if config.Security == smtpSecurityNone {
		return invalidReport("a report is not sent over an unencrypted connection: set the channel's security to starttls or tls")
	}
	return nil
}

// freeReportSlot returns the lowest slot no report of the tenant holds. Two saves that pick the
// same one are separated by the unique index, and the later tries again.
func freeReportSlot(tx *gorm.DB) (int16, error) {
	var taken []int16
	if err := tx.Model(&BoardReport{}).Pluck("slot", &taken).Error; err != nil {
		return 0, err
	}
	for slot := int16(1); slot <= MaxBoardReports; slot++ {
		if !slices.Contains(taken, slot) {
			return slot, nil
		}
	}
	return 0, invalidReport("this tenant has the most board reports it may have (%d); delete one first", MaxBoardReports)
}

// replaceRecipients makes emails the report's list, keeping whether each person stopped it.
func replaceRecipients(tx *gorm.DB, report uint, emails []string) error {
	var rows []BoardReportRecipient
	// Locked, so a person who stops the report meanwhile is not dropped with their choice.
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("report_id = ?", report).Find(&rows).Error; err != nil {
		return err
	}
	known := map[string]bool{}
	for i := range rows {
		row := &rows[i]
		known[row.Email] = true
		listed := slices.Contains(emails, row.Email)
		var err error
		switch {
		case listed && row.RemovedAt != nil:
			err = tx.Model(row).Updates(map[string]any{"removed_at": nil}).Error
		case !listed && row.StoppedAt == nil:
			err = tx.Delete(row).Error
		case !listed && row.RemovedAt == nil:
			err = tx.Model(row).Updates(map[string]any{"removed_at": time.Now().UTC()}).Error
		}
		if err != nil {
			return err
		}
	}
	for _, email := range emails {
		if !known[email] {
			if err := tx.Create(&BoardReportRecipient{ReportID: report, Email: email}).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func permissionRefused(reason boardreport.Refusal) error {
	switch reason {
	case boardreport.RefusalNotEnabled:
		return ErrBoardReportsDisabled
	case boardreport.RefusalCaller:
		return invalidReport("a board report belongs to a person who is signed in: a service account, an AI agent or an operator acting in the tenant cannot save one. Sign in again and retry")
	case boardreport.RefusalRights:
		return auth.ErrForbidden
	}
	return invalidReport("user-management did not accept you as this report's owner (%s)", reason)
}

// endPermission ends an agreement nothing uses any more. Best-effort: its id lived only in the
// report, so an agreement this fails to end is unreachable and lapses by itself.
func (api *Api) endPermission(ctx context.Context, tenant, id string) {
	if id == "" || api.BoardReports == nil || api.BoardReports.Permissions == nil {
		return
	}
	if err := api.BoardReports.Permissions.Revoke(context.WithoutCancel(ctx), tenant, id); err != nil {
		log.Warn().Err(err).Msg("A board report's permission could not be ended; it lapses by itself.")
	}
}

func reportPreloads(db *gorm.DB) *gorm.DB {
	return db.Preload("Channel").Preload("Recipients", func(db *gorm.DB) *gorm.DB {
		return db.Where("removed_at IS NULL").Order("email")
	})
}

func (api *Api) findBoardReport(ctx context.Context, token string) (*BoardReport, error) {
	var report BoardReport
	err := reportPreloads(api.RDB.DB(ctx)).Where("token = ?", token).Take(&report).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &report, nil
}

// visible keeps the reports caller owns, receives or administers.
func (c reportCaller) visible(db *gorm.DB) *gorm.DB {
	if c.admin {
		return db
	}
	received := db.Session(&gorm.Session{NewDB: true}).Model(&BoardReportRecipient{}).Select("report_id").
		Where("tenant_id = ? AND email = ? AND removed_at IS NULL", c.tenant, c.email)
	return db.Where("owner = ? OR id IN (?)", c.email, received)
}

// trim leaves a mere recipient their own entry of the list, never the other addresses.
func (c reportCaller) trim(r *BoardReport) {
	if !c.manages(r) {
		r.Recipients = slices.DeleteFunc(r.Recipients, func(p BoardReportRecipient) bool { return p.Email != c.email })
	}
}

// BoardReport reads one report the caller may see, or nil.
func (api *Api) BoardReport(ctx context.Context, token string) (*BoardReport, error) {
	caller, _, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	report, err := api.findBoardReport(ctx, token)
	if err != nil || report == nil {
		return nil, err
	}
	caller.trim(report)
	if !caller.manages(report) && len(report.Recipients) == 0 {
		return nil, nil
	}
	return report, nil
}

// SearchBoardReports pages the reports the caller may see.
func (api *Api) SearchBoardReports(ctx context.Context, criteria BoardReportSearchCriteria) (*BoardReportSearchResults, error) {
	caller, _, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	var results []BoardReport
	page, err := api.RDB.FindPage(ctx, &BoardReport{}, func(db *gorm.DB) *gorm.DB {
		db = caller.visible(reportPreloads(db))
		if criteria.DashboardToken != nil {
			db = db.Where("dashboard_token = ?", *criteria.DashboardToken)
		}
		return db
	}, criteria.Pagination, &results)
	if err != nil {
		return nil, err
	}
	for i := range results {
		caller.trim(&results[i])
	}
	return &BoardReportSearchResults{Results: results, Pagination: page}, nil
}

// managed reads a report its caller may pause or delete. One they may not is as if it did not exist.
func (api *Api) managed(ctx context.Context, token string) (*BoardReport, reportCaller, error) {
	caller, _, err := changing(ctx)
	if err != nil {
		return nil, caller, err
	}
	report, err := api.findBoardReport(ctx, token)
	if err == nil && (report == nil || !caller.manages(report)) {
		err = gorm.ErrRecordNotFound
	}
	return report, caller, err
}

// PauseBoardReport stops a report for everybody until somebody saves it again. It needs no
// tenant switch: taking something away never depends on the feature being on.
func (api *Api) PauseBoardReport(ctx context.Context, token string) (*BoardReport, error) {
	report, caller, err := api.managed(ctx, token)
	if err != nil {
		return nil, err
	}
	if report.PausedAt == nil {
		reason := BoardReportPausedByAdmin
		if report.Owner == caller.email {
			reason = BoardReportPausedByOwner
		}
		if err := rdb.UpdateLoaded(api.RDB.DB(ctx), report, report.UpdatedAt,
			map[string]any{"paused_at": time.Now().UTC(), "pause_reason": reason}); err != nil {
			return nil, err
		}
	}
	return api.BoardReport(ctx, token)
}

// DeleteBoardReport removes a report and ends its owner's agreement.
func (api *Api) DeleteBoardReport(ctx context.Context, token string) (bool, error) {
	report, caller, err := api.managed(ctx, token)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var ended string
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		current, err := rdb.LockPinned[BoardReport](tx.Where("token = ?", token), report.ID, "UPDATE")
		if err != nil {
			return err
		}
		ended = current.Permission
		if err := deleteReportRuns(tx, tx.Model(&BoardReportRun{}).Select("id").Where("report_id = ?", current.ID)); err != nil {
			return err
		}
		if err := tx.Where("report_id = ?", current.ID).Delete(&BoardReportRecipient{}).Error; err != nil {
			return err
		}
		return tx.Omit(clause.Associations).Delete(current).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	api.endPermission(ctx, caller.tenant, ended)
	return true, nil
}

// SetBoardReportDelivery stops or resumes a report for the caller alone. Only they can change it
// back: the owner's save keeps it.
func (api *Api) SetBoardReportDelivery(ctx context.Context, token string, receive bool) (*BoardReport, error) {
	caller, _, err := changing(ctx)
	if err != nil {
		return nil, err
	}
	report, err := api.findBoardReport(ctx, token)
	if err != nil {
		return nil, err
	}
	if report != nil {
		for i := range report.Recipients {
			row := &report.Recipients[i]
			if row.Email != caller.email {
				continue
			}
			if (row.StoppedAt == nil) != receive {
				var stopped any
				if !receive {
					stopped = time.Now().UTC()
				}
				result := api.RDB.DB(ctx).Model(row).Updates(map[string]any{"stopped_at": stopped})
				if result.Error != nil {
					return nil, result.Error
				}
				if result.RowsAffected == 0 {
					break // taken off the list meanwhile
				}
			}
			return api.BoardReport(ctx, token)
		}
	}
	return nil, gorm.ErrRecordNotFound
}
