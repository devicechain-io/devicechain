// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boardreport"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-notification-management/model"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

type reportPeers struct{}

func (reportPeers) Create(context.Context, string, string) (boardreport.Permission, error) {
	return boardreport.Permission{ID: "the-permission-id", ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (reportPeers) Revoke(context.Context, string, string) error { return nil }
func (reportPeers) Token(_ context.Context, _, _ string, recipients []string) (boardreport.Token, error) {
	return boardreport.Token{Token: "t", Recipients: recipients[:min(1, len(recipients))]}, nil
}
func (reportPeers) Compose(context.Context, *model.BoardReport, string, model.ReportOccasion) (model.ReportEmail, error) {
	return model.ReportEmail{}, nil
}
func (reportPeers) Mail(context.Context, *model.NotificationChannel, string, model.ReportEmail) error {
	return nil
}
func (reportPeers) Published(context.Context, string, string) (*model.PublishedBoard, error) {
	return &model.PublishedBoard{ID: 7}, nil
}

const reportFields = `{ token name createdAt updatedAt dashboardToken channelToken owner permissionExpiresAt
	recipients { email stopped } cron timeZone windowDays nextSendAt pausedAt pauseReason canManage }`

func reportWire(t *testing.T) (context.Context, *model.Api) {
	t.Helper()
	ctx := newWireCtx(t)
	api := apiOf(t, ctx)
	config := `{"host":"smtp.example.com","port":587,"from":"a@example.com"}`
	_, err := api.CreateNotificationChannel(ctx, &model.NotificationChannelCreateRequest{Token: "mail",
		ChannelType: model.ChannelTypeSMTP, Config: &config, Enabled: true})
	require.NoError(t, err)
	api.BoardReports = &model.BoardReportPolicy{Tenants: map[string]bool{"acme": true}, Permissions: reportPeers{}, Boards: reportPeers{}, Sender: reportPeers{}}
	return ctx, api
}

func as(ctx context.Context, email string, authorities ...auth.Authority) context.Context {
	claims := &auth.Claims{Tenant: "acme", Username: email, Email: email, TokenType: auth.TokenTypeAccess}
	for _, a := range authorities {
		claims.Authorities = append(claims.Authorities, string(a))
	}
	return auth.WithBearer(auth.WithClaims(ctx, claims), "bearer")
}

func execReport(ctx context.Context, document string, variables map[string]any) *gql.Response {
	return gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{}).Exec(ctx, document, "", variables)
}

const saveReportDoc = `mutation($request: BoardReportSaveRequest!) { report: saveBoardReport(request: $request) ` + reportFields + ` }`

func reportVariables() map[string]any {
	return map[string]any{"request": map[string]any{"token": "weekly", "name": "Plant week", "dashboardToken": "plant",
		"channelToken": "mail", "recipients": []any{"ana@x.io", "ben@x.io"}, "cron": "0 7 * * 1", "timeZone": "Europe/Madrid", "windowDays": 7}}
}

func TestBoardReportCSVOnTheWire(t *testing.T) {
	ctx, _ := reportWire(t)
	ana := as(ctx, "ana@x.io", auth.ReportWrite, auth.DashboardRead, auth.MemberRead)
	const save = `mutation($request: BoardReportSaveRequest!) {
		saveBoardReport(request: $request) { attachCsv updatedAt }
	}`
	var version string
	for _, value := range []any{"omit", true, nil, true, false, true, "omit"} {
		vars := reportVariables()
		req := vars["request"].(map[string]any)
		if version != "" {
			req["expectedUpdatedAt"] = version
		}
		if value != "omit" {
			req["attachCsv"] = value
		}
		got := execReport(ana, save, vars)
		requireNoErrors(t, got)
		var out struct{ SaveBoardReport map[string]any }
		require.NoError(t, json.Unmarshal(got.Data, &out))
		require.Equal(t, value == true, out.SaveBoardReport["attachCsv"], "input %v", value)
		version = out.SaveBoardReport["updatedAt"].(string)
	}
}

func TestBoardReportOnTheWire(t *testing.T) {
	ctx, api := reportWire(t)
	ana := as(ctx, "ana@x.io", auth.ReportWrite, auth.DashboardRead, auth.MemberRead)
	ben := as(ctx, "ben@x.io", auth.DashboardRead)

	saved := execReport(ana, saveReportDoc, reportVariables())
	requireNoErrors(t, saved)
	require.NotContains(t, string(saved.Data), "the-permission-id")
	var owner struct{ Report map[string]any }
	require.NoError(t, json.Unmarshal(saved.Data, &owner))
	require.Equal(t, "mail", owner.Report["channelToken"])
	require.Equal(t, true, owner.Report["canManage"])
	require.Len(t, owner.Report["recipients"], 2)
	require.Nil(t, owner.Report["pausedAt"])
	require.NotNil(t, owner.Report["nextSendAt"])
	tenants := api.BoardReports.Tenants
	api.BoardReports.Tenants = nil
	off := execReport(ana, `{ boardReport(token: "weekly") { nextSendAt } boardReports(criteria: {pageNumber: 1, pageSize: 1}) { enabled } }`, nil)
	requireNoErrors(t, off)
	require.JSONEq(t, `{"boardReport":{"nextSendAt":null},"boardReports":{"enabled":false}}`, string(off.Data))
	api.BoardReports.Tenants = tenants

	due := time.Date(2026, 12, 21, 6, 0, 0, 0, time.UTC)
	why := model.ReportReasonMember
	run := &model.BoardReportRun{ReportID: 1, ScheduledFor: due, Status: model.ReportSent, Attempts: 1, FinishedAt: &due}
	require.NoError(t, api.RDB.DB(ctx).Create(run).Error)
	for _, mail := range []*model.BoardReportDelivery{{Email: "ana@x.io", Status: model.ReportSent, AttemptedAt: &due}, {Email: "ben@x.io", Status: model.ReportSkipped, Reason: &why}} {
		mail.RunID, mail.MessageID = run.ID, "the-message-id"
		require.NoError(t, api.RDB.DB(ctx).Create(mail).Error)
	}
	const runsDoc = `{ boardReportRuns(criteria: {pageNumber: 1, pageSize: 10, reportToken: "weekly"}) {
		results { scheduledFor status reason attempts nextAttemptAt finishedAt deliveries { email status reason attemptedAt } } pagination { totalRecords } } }`
	history := execReport(ana, runsDoc, nil)
	requireNoErrors(t, history)
	require.JSONEq(t, `{"boardReportRuns":{"results":[{"scheduledFor":"2026-12-21T06:00:00Z","status":"SENT","reason":null,"attempts":1,"nextAttemptAt":null,
		"finishedAt":"2026-12-21T06:00:00Z","deliveries":[{"email":"ana@x.io","status":"SENT","reason":null,"attemptedAt":"2026-12-21T06:00:00Z"},
		{"email":"ben@x.io","status":"SKIPPED","reason":"NOT_A_MEMBER","attemptedAt":null}]}],"pagination":{"totalRecords":1}}}`, string(history.Data))
	hidden := execReport(ben, runsDoc, nil)
	require.Len(t, hidden.Errors, 1)
	require.NotContains(t, string(hidden.Data), "ana@x.io")

	stopped := execReport(ben, `mutation { report: setBoardReportDelivery(token: "weekly", receive: false) `+reportFields+` }`, nil)
	requireNoErrors(t, stopped)
	var recipient struct{ Report map[string]any }
	require.NoError(t, json.Unmarshal(stopped.Data, &recipient))
	require.Nil(t, recipient.Report["channelToken"])
	require.Equal(t, false, recipient.Report["canManage"])
	require.Equal(t, []any{map[string]any{"email": "ben@x.io", "stopped": true}}, recipient.Report["recipients"])

	listed := execReport(ben, `{ boardReports(criteria: {pageNumber: 1, pageSize: 10, dashboardToken: "plant"}) { enabled results `+reportFields+` pagination { totalRecords } } }`, nil)
	requireNoErrors(t, listed)
	require.Contains(t, string(listed.Data), `"totalRecords":1`)
	require.Contains(t, string(listed.Data), `"enabled":true`)
	require.NotContains(t, string(listed.Data), `"mail"`)
	require.Equal(t, 1, strings.Count(string(listed.Data), `"email"`), "a recipient sees no other address: %s", listed.Data)

	tested := execReport(ana, `mutation { testBoardReport(token: "weekly") { sentTo withheld } }`, nil)
	requireNoErrors(t, tested)
	require.JSONEq(t, `{"testBoardReport":{"sentTo":"ana@x.io","withheld":[]}}`, string(tested.Data), "ben stopped the report")

	paused := execReport(ana, `mutation { report: pauseBoardReport(token: "weekly") `+reportFields+` }`, nil)
	requireNoErrors(t, paused)
	require.Contains(t, string(paused.Data), `"pauseReason":"OWNER"`)
	require.Contains(t, string(paused.Data), `"nextSendAt":null`)
	deleted := execReport(ana, `mutation { deleteBoardReport(token: "weekly") }`, nil)
	requireNoErrors(t, deleted)
	require.JSONEq(t, `{"deleteBoardReport":true}`, string(deleted.Data))
	missing := execReport(ana, `{ boardReport(token: "weekly") { token } }`, nil)
	requireNoErrors(t, missing)
	require.JSONEq(t, `{"boardReport":null}`, string(missing.Data))
}

// Saving a report again ends a pause, also one an administrator set.
func TestSavingEndsAnAdministratorsPause(t *testing.T) {
	ctx, _ := reportWire(t)
	ana := as(ctx, "ana@x.io", auth.ReportWrite, auth.DashboardRead, auth.MemberRead)
	requireNoErrors(t, execReport(ana, saveReportDoc, reportVariables()))
	paused := execReport(as(ctx, "root@x.io", auth.AuthorityAll), `mutation { report: pauseBoardReport(token: "weekly") `+reportFields+` }`, nil)
	requireNoErrors(t, paused)
	var read struct{ Report map[string]any }
	require.NoError(t, json.Unmarshal(paused.Data, &read))
	require.Equal(t, "ADMINISTRATOR", read.Report["pauseReason"])

	again := reportVariables()
	again["request"].(map[string]any)["expectedUpdatedAt"] = read.Report["updatedAt"]
	saved := execReport(ana, saveReportDoc, again)
	requireNoErrors(t, saved)
	require.NoError(t, json.Unmarshal(saved.Data, &read))
	require.Nil(t, read.Report["pausedAt"])
	require.Nil(t, read.Report["pauseReason"])
}

// Each operation, reads included, asked without its authority, and by a member limited to a
// customer or a group who holds every authority.
func TestBoardReportAuthorities(t *testing.T) {
	ctx, api := reportWire(t)
	limited := func(anchor string) context.Context {
		caller := as(ctx, "ana@x.io", auth.AuthorityAll)
		claims, _ := auth.ClaimsFromContext(caller)
		claims.ScopeAnchors = []string{anchor}
		return caller
	}
	for document, variables := range map[string]map[string]any{
		saveReportDoc: reportVariables(),
		`{ boardReport(token: "weekly") { token } }`:                                                                 nil,
		`{ boardReports(criteria: {pageNumber: 1, pageSize: 10}) { results { token } } }`:                            nil,
		`{ boardReportRuns(criteria: {pageNumber: 1, pageSize: 10, reportToken: "weekly"}) { results { status } } }`: nil,
		`mutation { pauseBoardReport(token: "weekly") { token } }`:                                                   nil,
		`mutation { deleteBoardReport(token: "weekly") }`:                                                            nil,
		`mutation { testBoardReport(token: "weekly") { sentTo } }`:                                                   nil,
		`mutation { setBoardReportDelivery(token: "weekly", receive: false) { token } }`:                             nil,
	} {
		for name, caller := range map[string]context.Context{
			"without the authority": as(ctx, "ana@x.io", auth.NotificationWrite),
			"customer-limited":      limited("customer:acme"), "group-limited": limited("group:line-1")} {
			response := execReport(caller, document, variables)
			require.Len(t, response.Errors, 1, "%s: %s", name, document)
			require.Equal(t, "FORBIDDEN", response.Errors[0].Extensions["code"], "%s: %s", name, document)
			if name != "without the authority" {
				require.Equal(t, auth.ReasonScopeUnsupported, response.Errors[0].Extensions["reason"])
				require.Contains(t, response.Errors[0].Message, "board reports are only for members who can see the whole tenant", document)
			}
		}
	}
	// Sending a test takes more than seeing the report.
	reader := execReport(as(ctx, "ana@x.io", auth.DashboardRead), `mutation { testBoardReport(token: "weekly") { sentTo } }`, nil)
	require.Len(t, reader.Errors, 1)
	require.Equal(t, "FORBIDDEN", reader.Errors[0].Extensions["code"])
	api.BoardReports = nil
	off := execReport(as(ctx, "ana@x.io", auth.ReportWrite, auth.MemberRead), saveReportDoc, reportVariables())
	require.Len(t, off.Errors, 1)
	require.Equal(t, "BOARD_REPORTS_DISABLED", off.Errors[0].Extensions["code"])
}
