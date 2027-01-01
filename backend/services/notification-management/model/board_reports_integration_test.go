// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"crypto/rand"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-notification-management/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func reportsPostgres(t *testing.T) (*Api, *lockedReportPeers, context.Context, string) {
	t.Helper()
	api, ctx := channelPostgres(t)
	tenant := "reports-" + rand.Text()
	ctx = core.WithTenant(ctx, tenant)
	reportChannelFixture(t, api, ctx, "mail")
	peers := &lockedReportPeers{fakeReportPeers: enableReports(t, api, tenant)}
	api.BoardReports.Permissions = peers
	return api, peers, ctx, tenant
}

type lockedReportPeers struct {
	mu sync.Mutex
	*fakeReportPeers
}

func (p *lockedReportPeers) Create(ctx context.Context, tenant, token string) (boardreport.Permission, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.fakeReportPeers.Create(ctx, tenant, token)
}

func (p *lockedReportPeers) Revoke(ctx context.Context, tenant, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.fakeReportPeers.Revoke(ctx, tenant, id)
}

func TestBoardReportCSVUpgradeOnPostgres(t *testing.T) {
	api, peers, base, tenant := reportsPostgres(t)
	peers.live["legacy-save"] = "ana@x.io"
	ana := person(base, tenant, "ana@x.io")
	req := aReport("weekly", "ana@x.io")
	req.AttachCSV = new(true)
	made, err := api.SaveBoardReport(ana, req)
	require.NoError(t, err)
	db := api.RDB.DB(base)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return planRun(tx, made, *made.NextFireAt, time.Now(), true)
	}))
	// A pre-upgrade planner omits the column, even for a newly saved report.
	old := &BoardReportRun{ReportID: made.ID, ScheduledFor: made.NextFireAt.Add(time.Hour), Status: ReportPending}
	require.NoError(t, db.Omit("CSVPermission").Create(old).Error)
	for range 2 {
		require.NoError(t, schema.NewBoardReportCSVSchema().Migrate(db))
	}
	var runs []BoardReportRun
	require.NoError(t, db.Where("report_id = ?", made.ID).Order("id").Find(&runs).Error)
	require.Len(t, runs, 2)
	require.Equal(t, &made.Permission, runs[0].CSVPermission)
	require.Nil(t, runs[1].CSVPermission)

	// The old save replaces the permission and leaves the unknown column alone.
	require.NoError(t, rdb.UpdateIfUnmoved(db, &BoardReport{ID: made.ID}, made.UpdatedAt,
		map[string]any{"permission": "legacy-save"}, ErrBoardReportMoved))
	current, err := api.BoardReport(ana, "weekly")
	require.NoError(t, err)
	require.Equal(t, &made.Permission, current.CSVPermission)
	require.False(t, current.AttachCSV())
	_, err = api.TestBoardReport(ana, "weekly")
	require.NoError(t, err)
	require.False(t, peers.was.AttachCSV)
	req.ExpectedUpdatedAt = dcgraphql.FormatTime(made.UpdatedAt)
	_, err = api.SaveBoardReport(ana, req)
	require.ErrorIs(t, err, ErrBoardReportMoved, "a stale opt-in must lose to the old writer")
}

// The whole life of a report on the schema the migration builds, which SQLite's is not.
func TestBoardReportLifeOnPostgres(t *testing.T) {
	api, peers, base, tenant := reportsPostgres(t)
	ana, ben := person(base, tenant, "ana@x.io"), person(base, tenant, "ben@x.io")
	made, err := api.SaveBoardReport(ana, aReport("weekly", "ana@x.io", "ben@x.io"))
	require.NoError(t, err)
	edit := aReport("weekly", "ben@x.io")
	edit.ExpectedUpdatedAt = dcgraphql.FormatTime(made.UpdatedAt)
	_, err = api.SaveBoardReport(ana, edit)
	require.NoError(t, err)
	page, err := api.SearchBoardReports(ben, BoardReportSearchCriteria{Pagination: rdb.Pagination{PageNumber: 1, PageSize: 5}})
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
	require.EqualValues(t, 1, page.Pagination.TotalRecords)
	_, err = api.SetBoardReportDelivery(ben, "weekly", false)
	require.NoError(t, err)
	gone, err := api.DeleteBoardReport(ana, "weekly")
	require.NoError(t, err)
	require.True(t, gone)
	require.Empty(t, peers.live)
}

// Many saves at once never pass the tenant's limit, and a refused one leaves no agreement.
func TestConcurrentSavesStayWithinTheTenantsLimit(t *testing.T) {
	api, peers, base, tenant := reportsPostgres(t)
	ana := person(base, tenant, "ana@x.io")
	for i := range MaxBoardReports - 1 {
		_, err := api.SaveBoardReport(ana, aReport(fmt.Sprintf("r%d", i), "ana@x.io"))
		require.NoError(t, err)
	}
	const racers = 8
	errs := make([]error, racers)
	open := make(chan struct{})
	var wg sync.WaitGroup
	for i := range racers {
		wg.Go(func() {
			<-open
			_, errs[i] = api.SaveBoardReport(ana, aReport(fmt.Sprintf("last%d", i), "ana@x.io"))
		})
	}
	close(open)
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
		}
	}
	require.Equal(t, 1, won, "%v", errs)
	var stored int64
	require.NoError(t, api.RDB.DB(base).Model(&BoardReport{}).Count(&stored).Error)
	require.EqualValues(t, MaxBoardReports, stored)
	require.Len(t, peers.live, MaxBoardReports)
}

// Two saves that pick the same slot: the index lets one through and the other takes the next. Only
// two saves of one token are told that it is taken.
func TestASlotIsHeldOnce(t *testing.T) {
	for name, first := range map[string]string{"another report": "first", "the same token": "second"} {
		t.Run(name, func(t *testing.T) {
			api, peers, base, tenant := reportsPostgres(t)
			ana := person(base, tenant, "ana@x.io")
			raced := false
			require.NoError(t, api.RDB.Database.Callback().Create().Before("gorm:create").Register("test:take_slot", func(tx *gorm.DB) {
				if _, ok := tx.Statement.Model.(*BoardReport); !ok || raced {
					return
				}
				raced = true
				_, err := api.SaveBoardReport(ana, aReport(first, "ana@x.io"))
				require.NoError(t, err)
			}))
			second, err := api.SaveBoardReport(ana, aReport("second", "ana@x.io"))
			require.True(t, raced)
			if first == "second" {
				var taken *conflict.Error
				require.ErrorAs(t, err, &taken)
				require.Len(t, peers.live, 1)
				return
			}
			require.NoError(t, err)
			require.EqualValues(t, 2, second.Slot)
			require.Len(t, second.Recipients, 1)
		})
	}
}

// A channel is not deleted from under a save that has already read it.
func TestChannelDeleteWaitsForASaveInFlight(t *testing.T) {
	api, _, base, tenant := reportsPostgres(t)
	ana := person(base, tenant, "ana@x.io")
	deleted := make(chan error, 1)
	var once sync.Once
	require.NoError(t, api.RDB.Database.Callback().Create().Before("gorm:create").Register("test:delete_channel", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*BoardReport); !ok {
			return
		}
		once.Do(func() {
			go func() {
				_, err := api.DeleteNotificationChannel(base, "mail")
				deleted <- err
			}()
			select {
			case err := <-deleted:
				tx.AddError(fmt.Errorf("the delete did not wait: %v", err))
			case <-time.After(500 * time.Millisecond):
			}
		})
	}))
	_, err := api.SaveBoardReport(ana, aReport("weekly", "ana@x.io"))
	require.NoError(t, err)
	require.ErrorIs(t, <-deleted, ErrChannelInUseByReport)
}

// Tests asked for at once never pass the hour's limit, and the schema's clock is the one that counts.
func TestConcurrentTestsStayWithinTheHoursLimit(t *testing.T) {
	api, _, base, tenant := reportsPostgres(t)
	ana := person(base, tenant, "ana@x.io")
	saved, err := api.SaveBoardReport(ana, aReport("weekly", "ana@x.io"))
	require.NoError(t, err)
	var wg sync.WaitGroup
	var mu sync.Mutex
	taken := 0
	for range 4 * MaxBoardReportTests {
		wg.Go(func() {
			if api.countReportTest(ana, saved) == nil {
				mu.Lock()
				taken++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	require.Equal(t, MaxBoardReportTests, taken)
}

// Two runners that work at the same time, as two replicas would if one lost the lock, plan a firing
// once and send each person one mail.
func TestTwoRunnersSendEachMailOnce(t *testing.T) {
	api, peers, base, tenant := reportsPostgres(t)
	ana := person(base, tenant, "ana@x.io")
	people := []string{"ana@x.io"}
	for i := range MaxBoardReportRecipients - 1 {
		people = append(people, fmt.Sprintf("p%d@x.io", i))
	}
	peers.members = map[string]bool{}
	for _, who := range people {
		peers.members[who] = true
	}
	saved, err := api.SaveBoardReport(ana, aReport("weekly", people...))
	require.NoError(t, err)
	sent := map[string]int{}
	var both sync.WaitGroup
	both.Add(2)
	api.BoardReports.Sender = &racingSender{peers: peers, both: &both, sent: sent}
	due := saved.NextFireAt.Add(time.Second)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			runner := NewBoardReportRunner(api)
			runner.now = func() time.Time { return due }
			var run BoardReportRun
			assert.NoError(t, runner.plan(base))
			assert.NoError(t, api.RDB.DB(base).Preload("Deliveries").Take(&run).Error)
			report, err := runner.reportOf(base, &run)
			assert.NoError(t, err)
			runner.send(base, tenant, report, &run, false)
		})
	}
	wg.Wait()
	require.Len(t, sent, len(people))
	for who, n := range sent {
		require.Equal(t, 1, n, who)
	}
	runner := NewBoardReportRunner(api)
	runner.now = func() time.Time { return due }
	require.NoError(t, runner.Run(context.Background()))
	var runs []BoardReportRun
	require.NoError(t, api.RDB.DB(base).Find(&runs).Error)
	require.Len(t, runs, 1)
	require.Equal(t, ReportSent, runs[0].Status)
	require.NoError(t, api.PruneBoardReportRuns(base, due.Add(time.Second)))
	require.NoError(t, api.RDB.DB(base).Find(&runs).Error)
	require.Empty(t, runs)
}

// racingSender lets nobody send before both runners have composed.
type racingSender struct {
	peers *lockedReportPeers
	both  *sync.WaitGroup
	sent  map[string]int
}

func (s *racingSender) Compose(context.Context, *BoardReport, string, ReportOccasion) (ReportEmail, error) {
	s.both.Done()
	s.both.Wait()
	return ReportEmail{}, nil
}

func (s *racingSender) Mail(_ context.Context, _ *NotificationChannel, to string, _ ReportEmail) error {
	s.peers.mu.Lock()
	defer s.peers.mu.Unlock()
	s.sent[to]++
	return nil
}

func (p *lockedReportPeers) Token(ctx context.Context, tenant, id string, recipients []string) (boardreport.Token, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.fakeReportPeers.Token(ctx, tenant, id, recipients)
}
