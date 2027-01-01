// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/schedule"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// BoardReportRetention is how long a run and its deliveries are kept.
	BoardReportRetention = 90 * 24 * time.Hour
	// reportMissedAfter is how late a report is still sent. An older one says nothing new.
	reportMissedAfter = 12 * time.Hour
	// reportLateAfter is when the mail says that it is late.
	reportLateAfter = time.Hour
	// reportCatchUp bounds the missed firings one pass records after a long outage.
	reportCatchUp = 31 * 24 * time.Hour
	// reportRunTimeout bounds one attempt, so a mail server that hangs holds up the other reports
	// for no longer. The people left are tried again. It is inside the life of the token the board
	// is read with.
	reportRunTimeout = 4 * time.Minute
	// reportAnswerAge is how long user-management's answer, who may still read and receive the
	// report, is acted on before it is asked again.
	reportAnswerAge = 30 * time.Second
	// reportStoreTimeout bounds storing an outcome, which also happens while the pod stops.
	reportStoreTimeout = 10 * time.Second
)

// reportRetryAfter is the wait after each attempt that did not finish. After the last there is none.
var reportRetryAfter = []time.Duration{5 * time.Minute, 15 * time.Minute, 40 * time.Minute, 0}

// nextFire is when report fires next after the instant given. A schedule that does not fire for
// longer than one look ahead (29 February) is looked at again then.
func nextFire(report *BoardReport, after time.Time) (time.Time, error) {
	trigger, err := schedule.New(schedule.Spec{Kind: schedule.KindCron, Zone: report.TimeZone, Cron: report.Cron})
	if err != nil {
		return time.Time{}, err
	}
	from, until := after.Add(time.Nanosecond), after.Add(schedule.MaxRange)
	cycles, err := trigger.Cycles(from, until)
	if err != nil {
		return time.Time{}, err
	}
	if len(cycles) == 0 {
		return until.UTC(), nil
	}
	return cycles[0].At, nil
}

// NextBoardReport is when report is sent next, or nil if it is paused or not known: its schedule
// has not been looked at yet, or does not fire for more than a year.
func NextBoardReport(report *BoardReport) *time.Time {
	if report.PausedAt != nil || report.NextFireAt == nil {
		return nil
	}
	fires, err := firings(report, *report.NextFireAt, *report.NextFireAt)
	if err != nil || len(fires) == 0 {
		return nil
	}
	return report.NextFireAt
}

// BoardReportRuns pages what became of a report's firings, newest first, for whoever may pause and
// delete it. It names everybody on the list, so a mere recipient is told there is no such report.
// That somebody is not a member is left out for a caller who may not see who is.
func (api *Api) BoardReportRuns(ctx context.Context, criteria BoardReportRunSearchCriteria) (*BoardReportRunSearchResults, error) {
	caller, claims, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	report, err := api.findBoardReport(ctx, criteria.ReportToken)
	if err != nil {
		return nil, err
	}
	if report == nil || !caller.manages(report) {
		return nil, gorm.ErrRecordNotFound
	}
	var out BoardReportRunSearchResults
	out.Pagination, err = api.RDB.FindPage(ctx, &BoardReportRun{}, func(db *gorm.DB) *gorm.DB {
		return db.Where("report_id = ?", report.ID).
			Preload("Deliveries", func(db *gorm.DB) *gorm.DB { return db.Order("email") })
	}, criteria.Pagination, &out.Results)
	if err != nil {
		return nil, err
	}
	if !claims.HasAuthority(auth.MemberRead) {
		for i := range out.Results {
			run := &out.Results[i]
			run.Reason = withoutMembership(run.Reason)
			for j := range run.Deliveries {
				run.Deliveries[j].Reason = withoutMembership(run.Deliveries[j].Reason)
			}
		}
	}
	return &out, nil
}

func withoutMembership(reason *string) *string {
	if reason != nil && *reason == ReportReasonMember {
		return nil
	}
	return reason
}

// BoardReportRunner sends the reports that are due. Two may run at once without a mail being sent
// twice: a firing is one row, and so is each person's mail of it, claimed before it is sent.
type BoardReportRunner struct {
	api *Api
	now func() time.Time
}

// NewBoardReportRunner runs the reports of the tenants in api.BoardReports.
func NewBoardReportRunner(api *Api) *BoardReportRunner {
	return &BoardReportRunner{api: api, now: time.Now}
}

// Run plans the firings that are due and sends them, one report of each tenant after the other
// until none is left, so one tenant's slow mail server does not keep the others waiting for long.
func (r *BoardReportRunner) Run(ctx context.Context) error {
	policy := r.api.BoardReports
	if policy == nil {
		return nil
	}
	tenants := make([]string, 0, len(policy.Tenants))
	for tenant, on := range policy.Tenants {
		if on {
			tenants = append(tenants, tenant)
		}
	}
	slices.Sort(tenants)
	visited, failed := len(tenants), 0
	var last error
	for len(tenants) > 0 && ctx.Err() == nil {
		var again []string
		_, err := core.ForEachTenant(ctx, tenants, func(tctx context.Context, tenant string) error {
			ran, err := r.tenant(tctx, tenant)
			if err != nil {
				log.Error().Err(err).Str("tenant", tenant).Msg("Board reports could not be run.")
				failed, last = failed+1, err
			} else if ran {
				again = append(again, tenant)
			}
			return err
		})
		if err != nil && err == ctx.Err() {
			return err
		}
		tenants = again
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return core.PassResult(visited, failed, last)
}

// tenant plans what is due and runs one report. ran is whether there was one.
func (r *BoardReportRunner) tenant(ctx context.Context, tenant string) (ran bool, err error) {
	// A report that cannot be planned does not hold up the ones that are.
	planned := r.plan(ctx)
	var run BoardReportRun
	err = r.api.RDB.DB(ctx).Preload("Deliveries", func(db *gorm.DB) *gorm.DB { return db.Order("id") }).
		Where("status = ? AND next_attempt_at <= ?", ReportPending, r.now().UTC()).
		Order("next_attempt_at, id").Take(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, planned
	}
	if err != nil {
		return false, errors.Join(planned, err)
	}
	return true, errors.Join(planned, r.attempt(ctx, tenant, &run))
}

// plan turns the firings that are due into runs.
func (r *BoardReportRunner) plan(ctx context.Context) error {
	var due []BoardReport
	if err := r.api.RDB.DB(ctx).Where("paused_at IS NULL AND (next_fire_at IS NULL OR next_fire_at <= ?)", r.now().UTC()).
		Order("id").Find(&due).Error; err != nil {
		return err
	}
	var last error
	for i := range due {
		if err := r.planReport(ctx, due[i].ID); err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			last = fmt.Errorf("planning board report %q: %w", due[i].Token, err)
		}
	}
	return last
}

func (r *BoardReportRunner) planReport(ctx context.Context, id uint) error {
	return r.api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// Locked, so a save, a pause or a delete is either seen here or waits.
		report, err := rdb.LockPinned[BoardReport](tx, id, "UPDATE")
		if err != nil {
			return err
		}
		now := r.now().UTC()
		if report.PausedAt != nil || (report.NextFireAt != nil && report.NextFireAt.After(now)) {
			return nil
		}
		next, err := nextFire(report, now)
		if err != nil {
			return err
		}
		if report.NextFireAt != nil {
			fired, err := firings(report, *report.NextFireAt, now)
			if err != nil {
				return err
			}
			for i, at := range fired {
				// Of several only the newest is worth sending, and attempt sees whether it still is.
				if err := planRun(tx, report, at, now, i == len(fired)-1); err != nil {
					return err
				}
			}
		}
		// Not part of the report's version: a firing must not refuse an edit in progress.
		return tx.Model(report).UpdateColumns(map[string]any{"next_fire_at": next}).Error
	})
}

// firings lists when report fired between from and now, both included.
func firings(report *BoardReport, from, now time.Time) ([]time.Time, error) {
	trigger, err := schedule.New(schedule.Spec{Kind: schedule.KindCron, Zone: report.TimeZone, Cron: report.Cron})
	if err != nil {
		return nil, err
	}
	if oldest := now.Add(-reportCatchUp); from.Before(oldest) {
		from = oldest
	}
	cycles, err := trigger.Cycles(from, now.Add(time.Nanosecond))
	if err != nil {
		return nil, err
	}
	out := make([]time.Time, len(cycles))
	for i, c := range cycles {
		out[i] = c.At
	}
	return out, nil
}

// planRun stores one firing, and for one that is to be sent, a mail for each person on the list. A
// firing that is already stored is left as it is.
func planRun(tx *gorm.DB, report *BoardReport, at, now time.Time, send bool) error {
	run := &BoardReportRun{CreatedAt: now, ReportID: report.ID, ScheduledFor: at.UTC(), Status: ReportPending, NextAttemptAt: &now}
	if report.AttachCSV() {
		run.CSVPermission = report.CSVPermission
	}
	if !send {
		run.Status, run.Reason, run.NextAttemptAt, run.FinishedAt = ReportMissed, reasonOf(ReportReasonLate), nil, &now
	}
	stored := tx.Clauses(clause.OnConflict{DoNothing: true}).Omit(clause.Associations).Create(run)
	if stored.Error != nil || stored.RowsAffected == 0 || !send {
		return stored.Error
	}
	var people []BoardReportRecipient
	if err := tx.Where("report_id = ? AND stopped_at IS NULL AND removed_at IS NULL", report.ID).Order("email").Find(&people).Error; err != nil {
		return err
	}
	for _, person := range people {
		if err := tx.Create(&BoardReportDelivery{RunID: run.ID, Email: person.Email, Status: ReportPending,
			MessageID: "report-" + strings.ToLower(rand.Text())}).Error; err != nil {
			return err
		}
	}
	return nil
}

// attempt tries to finish run. An error is one of this service's own store. Everything else that
// goes wrong is written into the run.
func (r *BoardReportRunner) attempt(ctx context.Context, tenant string, run *BoardReportRun) error {
	now := r.now().UTC()
	report, err := r.reportOf(ctx, run)
	if err != nil {
		return err
	}
	// Whatever the attempt before this one was sending when its pod died.
	if err := r.api.RDB.DB(ctx).Model(&BoardReportDelivery{}).Where("run_id = ? AND status = ?", run.ID, ReportSending).
		Updates(map[string]any{"status": ReportUnknown, "reason": ReportReasonUnconfirmed}).Error; err != nil {
		return err
	}
	switch {
	case report == nil || report.PausedAt != nil:
		return r.settle(ctx, run, ReportSkipped, ReportReasonPaused)
	case now.Sub(run.ScheduledFor) > reportMissedAfter:
		return r.settle(ctx, run, ReportMissed, ReportReasonLate)
	case !slices.ContainsFunc(run.Deliveries, func(d BoardReportDelivery) bool { return d.Status == ReportPending }):
		return r.settle(ctx, run, ReportSkipped, ReportReasonStopped) // nobody is waiting for it
	case int(run.Attempts) >= len(reportRetryAfter):
		return r.settle(ctx, run, ReportFailed, ReportReasonMail) // its last attempt was cut short
	}
	// Counted before it starts, and only by one of two runners that read the same row.
	retry := now.Add(max(reportRetryAfter[run.Attempts], reportRunTimeout))
	counted := r.api.RDB.DB(ctx).Model(&BoardReportRun{ID: run.ID}).
		Where("id = ? AND status = ? AND attempts = ?", run.ID, ReportPending, run.Attempts).
		Updates(map[string]any{"attempts": run.Attempts + 1, "next_attempt_at": retry})
	if counted.Error != nil || counted.RowsAffected == 0 {
		return counted.Error
	}
	run.Attempts++

	actx, cancel := context.WithTimeout(ctx, reportRunTimeout)
	defer cancel()
	reason, final := r.send(actx, tenant, report, run, now.Sub(run.ScheduledFor) > reportLateAfter)
	if ctx.Err() != nil {
		return ctx.Err() // the pod is stopping: another carries on from the stored rows
	}
	if final || int(run.Attempts) == len(reportRetryAfter) {
		return r.settle(ctx, run, ReportFailed, reason)
	}
	return r.settle(ctx, run, ReportPending, reason)
}

// send composes the report and mails it to everybody still waiting for it. reason is why somebody
// is, and final that trying again would not help.
func (r *BoardReportRunner) send(ctx context.Context, tenant string, report *BoardReport, run *BoardReportRun, late bool) (reason string, final bool) {
	policy := r.api.BoardReports
	read, err := policy.Permissions.Token(ctx, tenant, report.Permission, nil)
	if err != nil {
		log.Warn().Err(err).Str("report", report.Token).Msg("A board report's owner could not be checked.")
		return ReportReasonUnreachable, false
	}
	if read.Refusal != "" {
		return reasonFor(read.Refusal), true
	}
	attachCSV := report.AttachCSV() && run.CSVPermission != nil && *run.CSVPermission == report.Permission
	email, err := policy.Sender.Compose(ctx, report, read.Token, ReportOccasion{End: run.ScheduledFor, Late: late, AttachCSV: attachCSV})
	if err != nil {
		var refusal *integrity.Refusal
		if errors.As(err, &refusal) || errors.Is(err, auth.ErrForbidden) {
			return ReportReasonDashboard, true
		}
		return ReportReasonUnreachable, false
	}
	waiting := map[string]bool{}
	for _, d := range run.Deliveries {
		if d.Status == ReportPending {
			waiting[d.Email] = true
		}
	}
	var asked time.Time
	var may []string
	for i := range run.Deliveries {
		d := &run.Deliveries[i]
		if d.Status != ReportPending {
			continue
		}
		if ctx.Err() != nil {
			return ReportReasonMail, false // the mails before this one took all the time there was
		}
		if asked.IsZero() || r.now().Sub(asked) > reportAnswerAge {
			asked = r.now()
			now, err := policy.Permissions.Token(ctx, tenant, report.Permission, sortedKeys(waiting))
			if err != nil {
				log.Warn().Err(err).Str("report", report.Token).Msg("A board report's owner could not be checked.")
				return ReportReasonUnreachable, false
			}
			if now.Refusal != "" {
				return reasonFor(now.Refusal), true
			}
			may = now.Recipients
		}
		delete(waiting, d.Email)
		if !slices.Contains(may, d.Email) {
			if err := r.mark(ctx, d, ReportPending, ReportSkipped, ReportReasonMember); err != nil {
				return ReportReasonUnreachable, false
			}
			continue
		}
		claimed, err := r.claim(ctx, tenant, report, d)
		if err != nil {
			log.Error().Err(err).Str("report", report.Token).Msg("A board report's mail could not be claimed.")
			return ReportReasonUnreachable, false
		}
		if !claimed {
			current, err := r.reportOf(ctx, run)
			if err != nil {
				return ReportReasonUnreachable, false
			}
			if current == nil || current.PausedAt != nil || current.Permission != report.Permission {
				return ReportReasonPaused, false // saved again or paused meanwhile: the next attempt reads it as it is then
			}
			if err := r.mark(ctx, d, ReportPending, ReportSkipped, ReportReasonStopped); err != nil {
				return ReportReasonUnreachable, false
			}
			continue
		}
		email.MessageID = d.MessageID
		err = policy.Sender.Mail(ctx, report.Channel, d.Email, email)
		status, why := ReportSent, ""
		switch {
		case errors.Is(err, ErrMailUnconfirmed):
			status, why = ReportUnknown, ReportReasonUnconfirmed
		case err != nil:
			status, why = ReportPending, ReportReasonMail
			reason = why
		}
		if err != nil {
			log.Warn().Err(err).Str("report", report.Token).Msg("A board report's mail was not accepted.")
		}
		if err := r.mark(ctx, d, ReportSending, status, why); err != nil {
			// It stays SENDING, which the next attempt, or settle if there is none, turns into not known.
			// It is never sent again.
			log.Error().Err(err).Str("report", report.Token).Msg("The outcome of a board report's mail could not be stored.")
		}
	}
	return reason, false
}

// claim marks a mail as being sent, if at this moment the report is still the one composed, is not
// paused, and the person is still on its list and has not stopped it.
func (r *BoardReportRunner) claim(ctx context.Context, tenant string, report *BoardReport, d *BoardReportDelivery) (bool, error) {
	fresh := r.api.RDB.DB(ctx).Session(&gorm.Session{NewDB: true})
	result := r.api.RDB.DB(ctx).Model(&BoardReportDelivery{ID: d.ID}).Where("id = ? AND status = ?", d.ID, ReportPending).
		Where("EXISTS (?)", fresh.Model(&BoardReport{}).Select("1").
			Where("tenant_id = ? AND id = ? AND permission = ? AND paused_at IS NULL", tenant, report.ID, report.Permission)).
		Where("EXISTS (?)", fresh.Model(&BoardReportRecipient{}).Select("1").
			Where("tenant_id = ? AND report_id = ? AND email = ? AND stopped_at IS NULL AND removed_at IS NULL", tenant, report.ID, d.Email)).
		Updates(map[string]any{"status": ReportSending, "attempted_at": r.now().UTC()})
	return result.RowsAffected == 1, result.Error
}

// mark stores what became of a mail. It is stored also when the pod is stopping: the mail has gone.
func (r *BoardReportRunner) mark(ctx context.Context, d *BoardReportDelivery, from, to, reason string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reportStoreTimeout)
	defer cancel()
	return r.api.RDB.DB(ctx).Model(&BoardReportDelivery{ID: d.ID}).Where("id = ? AND status = ?", d.ID, from).
		Updates(map[string]any{"status": to, "reason": reasonOf(reason)}).Error
}

// settle ends an attempt. Mails nobody will try again take the run's outcome, given in otherwise;
// with ReportPending there they wait for the next attempt. A run that ends here has no next attempt
// to say what became of a mail still marked as being sent, so that is said here.
func (r *BoardReportRunner) settle(ctx context.Context, run *BoardReportRun, otherwise, reason string) error {
	return r.api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if otherwise != ReportPending {
			if err := tx.Model(&BoardReportDelivery{}).Where("run_id = ? AND status = ?", run.ID, ReportPending).
				Updates(map[string]any{"status": otherwise, "reason": reasonOf(reason)}).Error; err != nil {
				return err
			}
		}
		var mails []BoardReportDelivery
		if err := tx.Where("run_id = ?", run.ID).Find(&mails).Error; err != nil {
			return err
		}
		if !slices.ContainsFunc(mails, func(d BoardReportDelivery) bool { return d.Status == ReportPending }) {
			if err := tx.Model(&BoardReportDelivery{}).Where("run_id = ? AND status = ?", run.ID, ReportSending).
				Updates(map[string]any{"status": ReportUnknown, "reason": ReportReasonUnconfirmed}).Error; err != nil {
				return err
			}
			for i := range mails {
				if mails[i].Status == ReportSending {
					mails[i].Status, mails[i].Reason = ReportUnknown, reasonOf(ReportReasonUnconfirmed)
				}
			}
		}
		status, why := runOutcome(mails, reason)
		changes := map[string]any{"status": status, "reason": reasonOf(why)}
		if status != ReportPending {
			changes["next_attempt_at"], changes["finished_at"] = nil, r.now().UTC()
		}
		return tx.Model(&BoardReportRun{ID: run.ID}).Where("id = ? AND status = ?", run.ID, ReportPending).Updates(changes).Error
	})
}

// runOutcome sums up a run from its mails, and from the reason somebody is still waiting. A run
// without mails is one everybody had stopped.
func runOutcome(mails []BoardReportDelivery, waiting string) (status, reason string) {
	count, first := map[string]int{}, map[string]string{ReportSkipped: ReportReasonStopped}
	for _, m := range mails {
		if count[m.Status]++; count[m.Status] == 1 && m.Reason != nil {
			first[m.Status] = *m.Reason
		}
	}
	switch {
	case count[ReportPending] > 0:
		return ReportPending, waiting
	case count[ReportFailed]+count[ReportUnknown] > 0:
		status, reason = ReportFailed, cmp.Or(first[ReportFailed], first[ReportUnknown])
	case count[ReportMissed] > 0:
		status, reason = ReportMissed, first[ReportMissed]
	case count[ReportSent] > 0:
		return ReportSent, ""
	default:
		return ReportSkipped, first[ReportSkipped]
	}
	if count[ReportSent] > 0 {
		status = ReportPartial
	}
	return status, reason
}

// reportOf reads the report of a run as it is now, with its channel, or nil if it was deleted.
func (r *BoardReportRunner) reportOf(ctx context.Context, run *BoardReportRun) (*BoardReport, error) {
	var report BoardReport
	err := r.api.RDB.DB(ctx).Preload("Channel").Where("id = ?", run.ReportID).Take(&report).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &report, nil
}

func reasonOf(reason string) *string {
	if reason == "" {
		return nil
	}
	return &reason
}

// reasonFor says why user-management gives no token, as the history shows it.
func reasonFor(refusal boardreport.Refusal) string {
	switch refusal {
	case boardreport.RefusalNotEnabled:
		return ReportReasonDisabled
	case boardreport.RefusalExpired, boardreport.RefusalSignIn, boardreport.RefusalScope,
		boardreport.RefusalNotFound, boardreport.RefusalRevoked:
		return ReportReasonAgreement
	}
	return ReportReasonOwner
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}

// PruneBoardReportRuns removes the tenant's runs planned before the instant given.
func (api *Api) PruneBoardReportRuns(ctx context.Context, before time.Time) error {
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		return deleteReportRuns(tx, tx.Model(&BoardReportRun{}).Select("id").Where("created_at < ?", before.UTC()))
	})
}

// deleteReportRuns removes the runs ids selects, and their mails.
func deleteReportRuns(tx, ids *gorm.DB) error {
	if err := tx.Where("run_id IN (?)", ids).Delete(&BoardReportDelivery{}).Error; err != nil {
		return err
	}
	return tx.Where("id IN (?)", ids).Delete(&BoardReportRun{}).Error
}
