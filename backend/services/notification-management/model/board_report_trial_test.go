// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boardreport"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// testedReport is a report of ana's to ana, ben (who stopped it), eva and stranger. Eva is a member.
func testedReport(t *testing.T) (*Api, *fakeReportPeers, context.Context, context.Context) {
	t.Helper()
	api, peers, base := reportsFixture(t)
	ana := person(base, "acme", "ana@x.io")
	_, err := api.SaveBoardReport(ana, aReport("weekly", "ana@x.io", "ben@x.io", "eva@x.io", "stranger@x.io"))
	require.NoError(t, err)
	_, err = api.SetBoardReportDelivery(person(base, "acme", "ben@x.io"), "weekly", false)
	require.NoError(t, err)
	peers.members = map[string]bool{"ana@x.io": true, "ben@x.io": true, "eva@x.io": true}
	return api, peers, base, ana
}

func TestATestGoesToTheOwnerAloneAndNamesWhoWouldGetNothing(t *testing.T) {
	api, peers, _, ana := testedReport(t)
	before, err := api.BoardReport(ana, "weekly")
	require.NoError(t, err)

	got, err := api.TestBoardReport(ana, "weekly")
	require.NoError(t, err)
	require.Equal(t, &BoardReportTest{SentTo: "ana@x.io", Withheld: []string{"stranger@x.io"}}, got)
	require.Equal(t, []string{"mail ana@x.io " + before.Name + " read with report-token-of-ana@x.io test=true"}, peers.mailed)
	require.Equal(t, [][]string{nil, {"ana@x.io", "eva@x.io", "stranger@x.io"}}, peers.asked, "asked to read, and again to send")

	after, err := api.BoardReport(ana, "weekly")
	require.NoError(t, err)
	require.True(t, before.UpdatedAt.Equal(after.UpdatedAt), "a test must not refuse an edit in progress")

	// Who is a member is not shown to somebody who may not see it.
	claims, _ := auth.ClaimsFromContext(ana)
	claims.Authorities = []string{string(auth.DashboardRead), string(auth.ReportWrite)}
	got, err = api.TestBoardReport(ana, "weekly")
	require.NoError(t, err)
	require.Nil(t, got.Withheld)
}

func TestOnlyTheOwnerTestsAReport(t *testing.T) {
	api, peers, base, ana := testedReport(t)
	_, err := api.TestBoardReport(person(base, "acme", "root@x.io", auth.AuthorityAll), "weekly")
	require.ErrorContains(t, err, "only the report's owner")
	_, err = api.TestBoardReport(person(base, "acme", "eva@x.io"), "weekly")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.TestBoardReport(ana, "none")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	claims, _ := auth.ClaimsFromContext(ana)
	claims.ClientId = "an-agent"
	_, err = api.TestBoardReport(ana, "weekly")
	require.ErrorIs(t, err, auth.ErrForbidden)
	claims.ClientId = ""
	api.BoardReports.Tenants = map[string]bool{"globex": true}
	_, err = api.TestBoardReport(ana, "weekly")
	require.ErrorIs(t, err, ErrBoardReportsDisabled)
	require.Empty(t, peers.asked)
	require.Empty(t, peers.mailed)
}

// Nothing is sent when the owner's standing, the report or the channel changed while it was read.
func TestATestSendsNothingAfterAChangeMeanwhile(t *testing.T) {
	for name, tc := range map[string]struct {
		arrange func(t *testing.T, api *Api, peers *fakeReportPeers, ana context.Context)
		says    string
	}{
		"refused before reading": {func(_ *testing.T, _ *Api, p *fakeReportPeers, _ context.Context) {
			p.refuse = []boardreport.Refusal{boardreport.RefusalExpired}
		}, "save the report again"},
		"refused after reading": {func(_ *testing.T, _ *Api, p *fakeReportPeers, _ context.Context) {
			p.refuse = []boardreport.Refusal{"", boardreport.RefusalScope}
		}, "may see changed"},
		"deleted meanwhile": {func(t *testing.T, api *Api, p *fakeReportPeers, ana context.Context) {
			p.compose = func() {
				_, err := api.DeleteBoardReport(ana, "weekly")
				require.NoError(t, err)
			}
		}, "board report"},
		"saved again meanwhile": {func(t *testing.T, api *Api, p *fakeReportPeers, ana context.Context) {
			p.compose = func() {
				now, err := api.BoardReport(ana, "weekly")
				require.NoError(t, err)
				edit := aReport("weekly", "ana@x.io")
				edit.ExpectedUpdatedAt = dcgraphql.FormatTime(now.UpdatedAt)
				_, err = api.SaveBoardReport(ana, edit)
				require.NoError(t, err)
			}
		}, "board report"},
		"the mail server refused": {func(_ *testing.T, _ *Api, p *fakeReportPeers, _ context.Context) {
			p.mailErr = errors.New("535 bad login for svc@mail.internal")
		}, "handed to the mail server"},
		"the channel became unusable": {func(_ *testing.T, _ *Api, p *fakeReportPeers, _ context.Context) {
			p.mailErr = ReportChannelUsable(nil)
		}, "enabled smtp channel"},
	} {
		t.Run(name, func(t *testing.T) {
			api, peers, _, ana := testedReport(t)
			tc.arrange(t, api, peers, ana)
			_, err := api.TestBoardReport(ana, "weekly")
			require.ErrorContains(t, err, tc.says)
			require.NotContains(t, err.Error(), "mail.internal")
			require.Empty(t, peers.mailed)
		})
	}
}

func TestTestsAreLimitedPerHour(t *testing.T) {
	api, peers, base, ana := testedReport(t)
	peers.mailErr = errors.New("down")
	for range MaxBoardReportTests {
		_, err := api.TestBoardReport(ana, "weekly")
		require.ErrorContains(t, err, "mail server")
	}
	peers.mailErr = nil
	_, err := api.TestBoardReport(ana, "weekly")
	require.ErrorContains(t, err, "5 times an hour", "a failed test counts")
	require.Empty(t, peers.mailed)

	require.NoError(t, api.RDB.DB(base).Model(&BoardReport{}).Where("token = ?", "weekly").
		UpdateColumns(map[string]any{"test_window": time.Now().UTC().Add(-boardReportTestWindow - time.Second)}).Error)
	_, err = api.TestBoardReport(ana, "weekly")
	require.NoError(t, err)
	require.Len(t, peers.mailed, 1)
}
