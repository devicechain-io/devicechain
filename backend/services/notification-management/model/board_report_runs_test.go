// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boardreport"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// scheduled is ana's report, due at due, to ana, eva and zoe, who are members. The runner's clock is
// *clock, which starts at due.
type scheduled struct {
	*testing.T
	api    *Api
	peers  *fakeReportPeers
	base   context.Context
	ana    context.Context
	runner *BoardReportRunner
	clock  time.Time
	due    time.Time
}

func schedule7(t *testing.T) *scheduled {
	t.Helper()
	api, peers, base := reportsFixture(t)
	// The migration's, which AutoMigrate does not make: they are what keeps a firing one run.
	for _, index := range []string{
		`CREATE UNIQUE INDEX uix_board_report_runs_firing ON board_report_runs (tenant_id, report_id, scheduled_for)`,
		`CREATE UNIQUE INDEX uix_board_report_deliveries_run_email ON board_report_deliveries (tenant_id, run_id, email)`,
	} {
		require.NoError(t, api.RDB.DB(base).Exec(index).Error)
	}
	s := &scheduled{T: t, api: api, peers: peers, base: base, ana: person(base, "acme", "ana@x.io"), runner: NewBoardReportRunner(api)}
	peers.members = map[string]bool{"ana@x.io": true, "eva@x.io": true, "zoe@x.io": true}
	report := aReport("daily", "ana@x.io", "eva@x.io", "zoe@x.io")
	report.Cron = "0 7 * * *"
	saved, err := api.SaveBoardReport(s.ana, report)
	require.NoError(t, err)
	require.NotNil(t, saved.NextFireAt)
	s.due = saved.NextFireAt.UTC()
	s.clock = s.due
	s.runner.now = func() time.Time { return s.clock }
	return s
}

func (s *scheduled) saveCSV(attach bool, recipients ...string) *BoardReport {
	s.Helper()
	current, err := s.api.BoardReport(s.ana, "daily")
	require.NoError(s, err)
	edit := aReport("daily", recipients...)
	edit.Cron = current.Cron
	edit.ExpectedUpdatedAt = dcgraphql.FormatTime(current.UpdatedAt)
	edit.AttachCSV = &attach
	saved, err := s.api.SaveBoardReport(s.ana, edit)
	require.NoError(s, err)
	return saved
}

func TestCSVRequiresThePlannedPermission(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		s := schedule7(t)
		s.saveCSV(enabled, "ana@x.io")
		s.peers.readErr = errors.New("try again")
		s.run()
		require.True(t, s.peers.was.End.Equal(s.due))
		require.Equal(t, enabled, s.peers.was.AttachCSV)

		// Even renewed consent applies only to future firings.
		s.saveCSV(true, "ana@x.io", "eva@x.io")
		s.peers.readErr = nil
		s.clock = s.due.Add(6 * time.Minute)
		s.run()
		require.Equal(t, []string{"ana"}, s.mailedTo())
		require.False(t, s.peers.was.AttachCSV, "retry of an earlier definition")
	}
}

func TestCSVNeedsCurrentConsent(t *testing.T) {
	s := schedule7(t)
	r := s.saveCSV(true, "ana@x.io")
	require.NoError(t, s.runner.plan(s.base))
	require.Equal(t, &r.Permission, s.runs()[0].CSVPermission)
	require.NoError(t, s.api.RDB.DB(s.base).Model(&BoardReport{}).Where("id = ?", r.ID).UpdateColumn("csv_permission", nil).Error)
	s.run()
	require.Equal(t, []string{"ana"}, s.mailedTo())
	require.False(t, s.peers.was.AttachCSV)
}

func TestCSVPlannedBeforeUpgrade(t *testing.T) {
	s := schedule7(t)
	s.saveCSV(true, "ana@x.io")
	require.NoError(t, s.runner.plan(s.base))
	run := s.runs()[0]
	require.NoError(t, s.api.RDB.DB(s.base).Model(&BoardReportRun{}).Where("id = ?", run.ID).UpdateColumn("csv_permission", nil).Error)
	s.run()
	require.Equal(t, []string{"ana"}, s.mailedTo())
	require.False(t, s.peers.was.AttachCSV)
}

func TestCSVLegacySave(t *testing.T) {
	s := schedule7(t)
	r := s.saveCSV(true, "ana@x.io")
	require.NoError(t, s.runner.plan(s.base))
	s.peers.live["legacy"] = "ana@x.io"
	require.NoError(t, rdb.UpdateIfUnmoved(s.api.RDB.DB(s.base), &BoardReport{ID: r.ID}, r.UpdatedAt,
		map[string]any{"permission": "legacy"}, ErrBoardReportMoved))
	s.run()
	require.Equal(t, []string{"ana"}, s.mailedTo())
	require.False(t, s.peers.was.AttachCSV)
	_, err := s.api.TestBoardReport(s.ana, "daily")
	require.NoError(t, err)
	require.False(t, s.peers.was.AttachCSV)
}

func TestCSVOnOwnerTest(t *testing.T) {
	s := schedule7(t)
	for _, enabled := range []bool{true, false} {
		s.saveCSV(enabled, "ana@x.io")
		_, err := s.api.TestBoardReport(s.ana, "daily")
		require.NoError(t, err)
		require.Equal(t, enabled, s.peers.was.AttachCSV)
	}
}

func (s *scheduled) run() {
	s.Helper()
	require.NoError(s, s.runner.Run(context.Background()))
}

func (s *scheduled) runs() []BoardReportRun {
	s.Helper()
	var out []BoardReportRun
	require.NoError(s, s.api.RDB.DB(s.base).Preload("Deliveries").Order("scheduled_for").Find(&out).Error)
	return out
}

// only reads the one run there is as "STATUS reason: person STATUS reason, ...".
func (s *scheduled) only() string {
	s.Helper()
	runs := s.runs()
	require.Len(s, runs, 1)
	return outcomeOf(runs[0])
}

func outcomeOf(run BoardReportRun) string {
	word := func(status string, reason *string) string {
		if reason != nil {
			return status + " " + *reason
		}
		return status
	}
	var mails []string
	for _, d := range run.Deliveries {
		mails = append(mails, strings.TrimSuffix(d.Email, "@x.io")+" "+word(d.Status, d.Reason))
	}
	return word(run.Status, run.Reason) + ": " + strings.Join(mails, ", ")
}

func (s *scheduled) mailedTo() (out []string) {
	for _, m := range s.peers.mailed {
		out = append(out, strings.TrimSuffix(strings.Fields(m)[1], "@x.io"))
	}
	return out
}

func TestADueReportIsSentOnceToEverybodyWhoMayHaveIt(t *testing.T) {
	s := schedule7(t)
	s.peers.members["eva@x.io"] = false
	s.clock = s.due.Add(-time.Second)
	s.run()
	require.Empty(t, s.runs(), "not before it is due")

	s.clock = s.due.Add(20 * time.Second)
	s.run()
	s.run()
	require.Equal(t, []string{"ana", "zoe"}, s.mailedTo())
	require.Equal(t, "SENT: ana SENT, eva SKIPPED NOT_A_MEMBER, zoe SENT", s.only())
	require.True(t, s.due.Equal(s.peers.was.End), "the period ends when the report was due, not when it is sent")
	require.False(t, s.peers.was.Test)
	require.Equal(t, [][]string{nil, {"ana@x.io", "eva@x.io", "zoe@x.io"}}, s.peers.asked, "asked to read, and again to send")
	require.Regexp(t, `^report-[a-z2-7]{26}$`, s.peers.ids[0])
	require.NotEqual(t, s.peers.ids[0], s.peers.ids[1])

	s.clock = s.due.AddDate(0, 0, 1).Add(2 * time.Hour) // also when the clocks changed that night
	s.run()
	require.Len(t, s.runs(), 2)
}

// Firing leaves the version of the report alone, or an edit in progress would be refused.
func TestAFiringDoesNotRefuseAnEdit(t *testing.T) {
	s := schedule7(t)
	read, err := s.api.BoardReport(s.ana, "daily")
	require.NoError(t, err)
	s.run()
	fired, err := s.api.BoardReport(s.ana, "daily")
	require.NoError(t, err)
	require.True(t, read.UpdatedAt.Equal(fired.UpdatedAt))
	require.True(t, fired.NextFireAt.After(s.clock))
	edit := aReport("daily", "ana@x.io")
	edit.Cron, edit.ExpectedUpdatedAt = "30 9 * * *", dcgraphql.FormatTime(read.UpdatedAt)
	saved, err := s.api.SaveBoardReport(s.ana, edit)
	require.NoError(t, err)
	require.True(t, saved.NextFireAt.After(time.Now()))
	require.Equal(t, 30, saved.NextFireAt.Minute(), "the new schedule counts from now")
}

// A mail server that refuses is tried four times over an hour, with the same message id.
func TestARefusedMailIsTriedAgainAndThenGivenUp(t *testing.T) {
	s := schedule7(t)
	calls := map[string]int{}
	s.peers.mail = func(to string) error {
		calls[to]++
		if to == "eva@x.io" && calls[to] < 3 || to == "zoe@x.io" {
			return errors.New("421 later")
		}
		return nil
	}
	s.run()
	require.Equal(t, "PENDING MAIL_NOT_ACCEPTED: ana SENT, eva PENDING MAIL_NOT_ACCEPTED, zoe PENDING MAIL_NOT_ACCEPTED", s.only())
	var stored BoardReportDelivery
	require.NoError(t, s.api.RDB.DB(s.base).Where("email = ?", "eva@x.io").Take(&stored).Error)
	s.clock = s.clock.Add(4 * time.Minute)
	s.run()
	require.Equal(t, 1, calls["zoe@x.io"], "not before its time")
	for range 200 {
		s.clock = s.clock.Add(time.Minute)
		s.run()
	}
	require.Equal(t, map[string]int{"ana@x.io": 1, "eva@x.io": 3, "zoe@x.io": 4}, calls)
	require.Equal(t, "PARTIAL MAIL_NOT_ACCEPTED: ana SENT, eva SENT, zoe FAILED MAIL_NOT_ACCEPTED", s.only())
	require.Equal(t, stored.MessageID, s.peers.ids[1])
	require.NotNil(t, s.runs()[0].FinishedAt)
}

// A mail that may have been taken is never sent again, whether the server did not answer or the
// pod died while it was handing it over.
func TestAMailThatMayHaveGoneIsNotSentAgain(t *testing.T) {
	s := schedule7(t)
	died := errors.New("the pod died")
	s.peers.mail = func(to string) error {
		switch to {
		case "ana@x.io":
			return errors.Join(errors.New("timeout"), ErrMailUnconfirmed)
		case "eva@x.io":
			panic(died)
		}
		return nil
	}
	require.PanicsWithValue(t, died, func() { _ = s.runner.Run(context.Background()) })
	require.Equal(t, "PENDING: ana UNKNOWN MAIL_NOT_CONFIRMED, eva SENDING, zoe PENDING", s.only())
	s.peers.mail = nil
	s.clock = s.clock.Add(10 * time.Minute)
	s.run()
	require.Equal(t, []string{"zoe"}, s.mailedTo())
	require.Equal(t, "PARTIAL MAIL_NOT_CONFIRMED: ana UNKNOWN MAIL_NOT_CONFIRMED, eva UNKNOWN MAIL_NOT_CONFIRMED, zoe SENT", s.only())
}

// The mails went out, but the store refused to say so. With somebody still waiting the run goes on and
// leaves them to the next attempt. A run that ends has none, and must not look as if nothing was sent.
func TestAMailWhoseOutcomeWasNotStoredIsNotKnown(t *testing.T) {
	s := schedule7(t)
	require.NoError(t, s.api.RDB.DB(s.base).Exec(`CREATE TRIGGER sent_is_not_stored BEFORE UPDATE ON board_report_deliveries
		WHEN NEW.status = 'SENT' BEGIN SELECT RAISE(ABORT, 'no'); END`).Error)
	s.peers.mail = func(to string) error {
		if to == "zoe@x.io" {
			return errors.New("421 later")
		}
		return nil
	}
	s.run()
	require.Equal(t, "PENDING MAIL_NOT_ACCEPTED: ana SENDING, eva SENDING, zoe PENDING MAIL_NOT_ACCEPTED", s.only())

	s.peers.mail = nil
	s.clock = s.clock.Add(10 * time.Minute)
	s.run()
	require.Equal(t, []string{"ana", "eva", "zoe"}, s.mailedTo())
	require.Equal(t, "FAILED MAIL_NOT_CONFIRMED: ana UNKNOWN MAIL_NOT_CONFIRMED, eva UNKNOWN MAIL_NOT_CONFIRMED, zoe UNKNOWN MAIL_NOT_CONFIRMED", s.only())
	require.NotNil(t, s.runs()[0].FinishedAt)
}

// Whatever changes between planning, reading and each mail, the latest answer decides.
func TestNothingIsSentOnAnEarlierAnswer(t *testing.T) {
	stop := func(s *scheduled, who string) {
		_, err := s.api.SetBoardReportDelivery(person(s.base, "acme", who), "daily", false)
		require.NoError(s, err)
	}
	for name, tc := range map[string]struct {
		compose func(*scheduled)
		mail    func(s *scheduled, to string)
		mailed  []string
		outcome string
	}{
		"the owner lost their rights while it was read": {
			compose: func(s *scheduled) { s.peers.refuse = []boardreport.Refusal{boardreport.RefusalRights} },
			outcome: "FAILED OWNER_NOT_ALLOWED: ana FAILED OWNER_NOT_ALLOWED, eva FAILED OWNER_NOT_ALLOWED, zoe FAILED OWNER_NOT_ALLOWED"},
		"the agreement ended between two mails": {
			mail: func(s *scheduled, to string) {
				s.clock = s.clock.Add(reportAnswerAge + time.Second)
				s.peers.live = map[string]string{}
			},
			mailed:  []string{"ana"},
			outcome: "PARTIAL AGREEMENT_ENDED: ana SENT, eva FAILED AGREEMENT_ENDED, zoe FAILED AGREEMENT_ENDED"},
		"somebody stopped it": {
			mail: func(s *scheduled, to string) {
				if to == "ana@x.io" {
					stop(s, "eva@x.io")
				}
			},
			mailed: []string{"ana", "zoe"}, outcome: "SENT: ana SENT, eva SKIPPED STOPPED, zoe SENT"},
		"it was paused": {
			mail: func(s *scheduled, to string) {
				_, err := s.api.PauseBoardReport(s.ana, "daily")
				require.NoError(s, err)
			},
			mailed: []string{"ana"}, outcome: "PENDING PAUSED: ana SENT, eva PENDING, zoe PENDING"},
		"it was saved again": {
			compose: func(s *scheduled) {
				read, err := s.api.BoardReport(s.ana, "daily")
				require.NoError(s, err)
				edit := aReport("daily", "ana@x.io")
				edit.ExpectedUpdatedAt = dcgraphql.FormatTime(read.UpdatedAt)
				_, err = s.api.SaveBoardReport(s.ana, edit)
				require.NoError(s, err)
				s.peers.live["permission-1"] = "still answered for"
			},
			outcome: "PENDING PAUSED: ana PENDING, eva PENDING, zoe PENDING"},
	} {
		t.Run(name, func(t *testing.T) {
			s := schedule7(t)
			if tc.compose != nil {
				s.peers.compose = func() { tc.compose(s) }
			}
			if tc.mail != nil {
				s.peers.mail = func(to string) error { tc.mail(s, to); return nil }
			}
			s.run()
			require.Equal(t, tc.mailed, s.mailedTo())
			require.Equal(t, tc.outcome, s.only())
		})
	}
}

// A report that is saved while it is being sent can come out due at the same instant again.
func TestAFiringIsSentOnceAlsoWhenItIsDueAgain(t *testing.T) {
	s := schedule7(t)
	s.run()
	require.Len(t, s.mailedTo(), 3)
	require.NoError(t, s.api.RDB.DB(s.base).Model(&BoardReport{}).Where("token = ?", "daily").
		UpdateColumns(map[string]any{"next_fire_at": s.due}).Error)
	s.run()
	require.Len(t, s.mailedTo(), 3)
	require.Equal(t, "SENT: ana SENT, eva SENT, zoe SENT", s.only())
}

// What the next attempt makes of a report that was changed during the one before.
func TestTheNextAttemptReadsTheReportAsItIsThen(t *testing.T) {
	s := schedule7(t)
	s.peers.readErr = errors.New("event-management did not answer")
	s.run()
	require.Equal(t, "PENDING NOT_READABLE_NOW: ana PENDING, eva PENDING, zoe PENDING", s.only())
	read, err := s.api.BoardReport(s.ana, "daily")
	require.NoError(t, err)
	edit := aReport("daily", "ana@x.io", "new@x.io")
	edit.ExpectedUpdatedAt = dcgraphql.FormatTime(read.UpdatedAt)
	_, err = s.api.SaveBoardReport(s.ana, edit)
	require.NoError(t, err)
	s.peers.readErr, s.clock = nil, s.clock.Add(6*time.Minute)
	s.run()
	require.Equal(t, "SENT: ana SENT, eva SKIPPED STOPPED, zoe SKIPPED STOPPED", s.only())

	paused := schedule7(t)
	paused.peers.readErr = errors.New("event-management did not answer")
	paused.run()
	_, err = paused.api.PauseBoardReport(paused.ana, "daily")
	require.NoError(t, err)
	paused.clock = paused.clock.Add(6 * time.Minute)
	paused.run()
	require.Equal(t, "SKIPPED PAUSED: ana SKIPPED PAUSED, eva SKIPPED PAUSED, zoe SKIPPED PAUSED", paused.only())
}

func TestTryingAgainWouldNotHelp(t *testing.T) {
	s := schedule7(t)
	s.peers.readErr = integrity.NewRefusal(integrity.ClassInvalid, "the dashboard is gone")
	s.run()
	require.Equal(t, "FAILED DASHBOARD_UNAVAILABLE: ana FAILED DASHBOARD_UNAVAILABLE, eva FAILED DASHBOARD_UNAVAILABLE, zoe FAILED DASHBOARD_UNAVAILABLE", s.only())
	require.Nil(t, s.runs()[0].NextAttemptAt)

	expired := schedule7(t)
	expired.peers.refuse = []boardreport.Refusal{boardreport.RefusalExpired}
	expired.run()
	require.True(t, strings.HasPrefix(expired.only(), "FAILED AGREEMENT_ENDED:"))
}

// After an outage only the newest firing is sent, and only while it is still news.
func TestAfterAnOutageOnlyTheNewestIsSent(t *testing.T) {
	for name, tc := range map[string]struct {
		after    time.Duration
		statuses []string
		late     []bool
	}{
		"half an hour": {30 * time.Minute, []string{ReportSent}, []bool{false, false, false}},
		"two hours":    {2 * time.Hour, []string{ReportSent}, []bool{true, true, true}},
		"13 hours":     {13 * time.Hour, []string{ReportMissed}, nil},
		"three days":   {75 * time.Hour, []string{ReportMissed, ReportMissed, ReportMissed, ReportSent}, []bool{true, true, true}},
	} {
		t.Run(name, func(t *testing.T) {
			s := schedule7(t)
			s.clock = s.due.Add(tc.after)
			s.run()
			var statuses []string
			for _, r := range s.runs() {
				statuses = append(statuses, r.Status)
			}
			require.Equal(t, tc.statuses, statuses)
			require.Equal(t, tc.late, s.peers.late)
		})
	}
	// Also a run that was planned in time and never got through.
	s := schedule7(t)
	s.peers.readErr = errors.New("down")
	s.run()
	s.clock = s.due.Add(13 * time.Hour)
	s.peers.readErr = nil
	s.run()
	require.True(t, strings.HasPrefix(s.only(), "MISSED TOO_LATE:"), s.only())
	require.Empty(t, s.peers.mailed)
}

// A pause, a tenant that is not listed and a save each start again from now.
func TestWhatDoesNotFire(t *testing.T) {
	s := schedule7(t)
	_, err := s.api.PauseBoardReport(s.ana, "daily")
	require.NoError(t, err)
	s.run()
	require.Empty(t, s.runs())

	off := schedule7(t)
	off.api.BoardReports.Tenants = map[string]bool{"globex": true, "acme": false}
	off.run()
	require.Empty(t, off.runs())

	old := schedule7(t) // saved before there was a schedule
	require.NoError(t, old.api.RDB.DB(old.base).Model(&BoardReport{}).Where("token = ?", "daily").UpdateColumns(map[string]any{"next_fire_at": nil}).Error)
	old.run()
	require.Empty(t, old.runs())
	read, err := old.api.BoardReport(old.ana, "daily")
	require.NoError(t, err)
	require.True(t, read.NextFireAt.After(old.clock))

	alone := schedule7(t) // everybody stopped it
	for _, who := range []string{"ana@x.io", "eva@x.io", "zoe@x.io"} {
		_, err := alone.api.SetBoardReportDelivery(person(alone.base, "acme", who), "daily", false)
		require.NoError(t, err)
	}
	alone.run()
	require.Equal(t, "SKIPPED STOPPED: ", alone.only())
	require.Empty(t, alone.peers.asked, "nothing is read for nobody")
}

// A report whose schedule can no longer be read does not hold up the tenant's others.
func TestOneBadScheduleDoesNotHoldUpTheRest(t *testing.T) {
	s := schedule7(t)
	bad := aReport("bad", "ana@x.io")
	_, err := s.api.SaveBoardReport(s.ana, bad)
	require.NoError(t, err)
	require.NoError(t, s.api.RDB.DB(s.base).Model(&BoardReport{}).Where("token = ?", "bad").
		UpdateColumns(map[string]any{"time_zone": "Mars/Olympus", "next_fire_at": s.due}).Error)
	require.ErrorContains(t, s.runner.Run(context.Background()), `planning board report "bad"`)
	require.Equal(t, []string{"ana", "eva", "zoe"}, s.mailedTo())
}

func TestHistoryIsPrunedAndGoesWithTheReport(t *testing.T) {
	s := schedule7(t)
	s.run()
	counts := func() (runs, mails int64) {
		require.NoError(t, s.api.RDB.DB(s.base).Model(&BoardReportRun{}).Count(&runs).Error)
		require.NoError(t, s.api.RDB.DB(s.base).Model(&BoardReportDelivery{}).Count(&mails).Error)
		return runs, mails
	}
	made := s.clock
	require.NoError(t, s.api.PruneBoardReportRuns(s.base, made))
	runs, mails := counts()
	require.Equal(t, []int64{1, 3}, []int64{runs, mails})
	require.NoError(t, s.api.PruneBoardReportRuns(s.base, made.Add(time.Second)))
	runs, mails = counts()
	require.Equal(t, []int64{0, 0}, []int64{runs, mails})

	s.clock = s.due.AddDate(0, 0, 1).Add(2 * time.Hour)
	s.run()
	_, err := s.api.DeleteBoardReport(s.ana, "daily")
	require.NoError(t, err)
	runs, mails = counts()
	require.Equal(t, []int64{0, 0}, []int64{runs, mails})
}

func TestNextFire(t *testing.T) {
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	for _, tc := range []struct{ cron, zone, after, want string }{
		{"0 7 * * *", "Europe/Madrid", "2026-12-26T05:59:59Z", "2026-12-26T06:00:00Z"},
		{"0 7 * * *", "Europe/Madrid", "2026-12-26T06:00:00Z", "2026-12-27T06:00:00Z"},
		{"30 2 * * *", "Europe/Madrid", "2027-03-27T12:00:00Z", "2027-03-28T01:00:00Z"}, // a time the change skips
		{"0 7 29 2 *", "Etc/UTC", "2026-12-26T00:00:00Z", "2028-01-30T00:00:00Z"},       // looked at again then
	} {
		got, err := nextFire(&BoardReport{Cron: tc.cron, TimeZone: tc.zone}, at(tc.after))
		require.NoError(t, err)
		require.Equal(t, tc.want, got.UTC().Format(time.RFC3339), tc)
	}
}

func TestTheHistoryIsForWhoeverManagesTheReport(t *testing.T) {
	s := schedule7(t)
	s.peers.members["eva@x.io"] = false
	s.run()
	s.clock = s.due.AddDate(0, 0, 1).Add(2 * time.Hour)
	s.run()
	ask := func(ctx context.Context, token string, size int) (*BoardReportRunSearchResults, error) {
		return s.api.BoardReportRuns(ctx, BoardReportRunSearchCriteria{ReportToken: token, Pagination: rdb.Pagination{PageNumber: 1, PageSize: int32(size)}})
	}
	another := &BoardReportRun{ReportID: s.runs()[0].ReportID + 1, ScheduledFor: s.clock.AddDate(1, 0, 0), Status: ReportSent}
	require.NoError(t, s.api.RDB.DB(s.base).Create(another).Error)
	page, err := ask(s.ana, "daily", 1)
	require.NoError(t, err)
	require.EqualValues(t, 2, page.Pagination.TotalRecords)
	require.Len(t, page.Results, 1)
	require.True(t, page.Results[0].ScheduledFor.After(s.due), "newest first")
	require.Equal(t, "SENT: ana SENT, eva SKIPPED NOT_A_MEMBER, zoe SENT", outcomeOf(page.Results[0]))
	_, err = ask(person(s.base, "acme", "root@x.io", auth.MemberWrite), "daily", 1)
	require.NoError(t, err)

	for name, ctx := range map[string]context.Context{
		"a recipient": person(s.base, "acme", "zoe@x.io"), "a stranger": person(s.base, "acme", "ben@x.io"),
		"another tenant": person(tenantCtx("globex"), "globex", "ana@x.io")} {
		_, err := ask(ctx, "daily", 1)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound, name)
	}
	// Who is a member is not shown to an owner who may not see it.
	claims, _ := auth.ClaimsFromContext(s.ana)
	claims.Authorities = []string{string(auth.DashboardRead)}
	page, err = ask(s.ana, "daily", 1)
	require.NoError(t, err)
	require.Equal(t, "SENT: ana SENT, eva SKIPPED, zoe SENT", outcomeOf(page.Results[0]))
}

func TestNextBoardReport(t *testing.T) {
	due := time.Date(2027, 6, 7, 7, 0, 0, 0, time.UTC)
	report := &BoardReport{Cron: "0 7 * * *", TimeZone: "Etc/UTC", NextFireAt: &due}
	require.Equal(t, &due, NextBoardReport(report))
	report.PausedAt = &due
	require.Nil(t, NextBoardReport(report))
	later := due.Add(time.Hour) // where a schedule that does not fire for a year is looked at again
	require.Nil(t, NextBoardReport(&BoardReport{Cron: "0 7 * * *", TimeZone: "Etc/UTC", NextFireAt: &later}))
	require.Nil(t, NextBoardReport(&BoardReport{Cron: "0 7 * * *", TimeZone: "Etc/UTC"}))
}
