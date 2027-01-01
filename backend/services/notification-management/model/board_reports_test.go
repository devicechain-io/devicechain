// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/conflict"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// fakeReportPeers stands in for user-management and dashboard-management.
type fakeReportPeers struct {
	live    map[string]string // permission -> the bearer it was recorded for
	made    int
	refusal boardreport.Refusal
	boards  map[string]int64 // "bearer/dashboard" -> id
	err     error

	asked   [][]string            // the recipients of each token request
	refuse  []boardreport.Refusal // the answer to each token request, in order; none left is a token
	members map[string]bool       // who may receive a report
	compose func()                // runs while a report is composed
	readErr error
	mail    func(to string) error // answers for the mail server, before mailErr
	mailErr error
	ids     []string // the message id of each accepted mail
	late    []bool   // and whether it said that it was late
	was     ReportOccasion
	mailed  []string // "channel address subject"
}

func (f *fakeReportPeers) Token(_ context.Context, _, id string, recipients []string) (boardreport.Token, error) {
	f.asked = append(f.asked, recipients)
	if len(f.refuse) > 0 {
		reason := f.refuse[0]
		f.refuse = f.refuse[1:]
		if reason != "" {
			return boardreport.Token{Refusal: reason}, nil
		}
	}
	if f.live[id] == "" {
		return boardreport.Token{Refusal: boardreport.RefusalRevoked}, nil
	}
	may := slices.DeleteFunc(slices.Clone(recipients), func(who string) bool { return !f.members[who] })
	return boardreport.Token{Token: "report-token-of-" + f.live[id], Recipients: may}, nil
}

func (f *fakeReportPeers) Compose(_ context.Context, r *BoardReport, bearer string, occasion ReportOccasion) (ReportEmail, error) {
	if f.compose != nil {
		f.compose()
	}
	f.was = occasion
	if f.readErr != nil {
		return ReportEmail{}, f.readErr
	}
	return ReportEmail{Subject: fmt.Sprintf("%s read with %s test=%t", r.Name, bearer, occasion.Test)}, nil
}

func (f *fakeReportPeers) Mail(_ context.Context, channel *NotificationChannel, to string, email ReportEmail) error {
	if f.mail != nil {
		if err := f.mail(to); err != nil {
			return err
		}
	}
	if f.mailErr == nil {
		f.ids, f.late = append(f.ids, email.MessageID), append(f.late, f.was.Late)
		f.mailed = append(f.mailed, channel.Token+" "+to+" "+email.Subject)
	}
	return f.mailErr
}

func (f *fakeReportPeers) Create(_ context.Context, _, ownerToken string) (boardreport.Permission, error) {
	if f.err != nil || f.refusal != "" {
		return boardreport.Permission{Refusal: f.refusal}, f.err
	}
	f.made++
	id := fmt.Sprintf("permission-%d", f.made)
	f.live[id] = ownerToken
	return boardreport.Permission{ID: id, ExpiresAt: time.Now().Add(boardreport.PermissionTTL)}, nil
}

func (f *fakeReportPeers) Revoke(_ context.Context, _, id string) error {
	delete(f.live, id)
	return nil
}

func (f *fakeReportPeers) Published(_ context.Context, bearer, dashboard string) (*PublishedBoard, error) {
	if id, ok := f.boards[bearer+"/"+dashboard]; ok {
		return &PublishedBoard{ID: id}, nil
	}
	return nil, nil
}

func enableReports(t *testing.T, api *Api, tenants ...string) *fakeReportPeers {
	t.Helper()
	peers := &fakeReportPeers{live: map[string]string{}, boards: map[string]int64{}}
	for _, who := range []string{"ana@x.io", "ben@x.io", "root@x.io"} {
		peers.boards[who+"/plant"] = 7
	}
	policy := &BoardReportPolicy{Tenants: map[string]bool{}, Permissions: peers, Boards: peers, Sender: peers}
	for _, tenant := range tenants {
		policy.Tenants[tenant] = true
	}
	api.BoardReports = policy
	return peers
}

// person signs who in to tenant. Their bearer is their address.
func person(base context.Context, tenant, who string, more ...auth.Authority) context.Context {
	claims := &auth.Claims{Tenant: tenant, Username: who, Email: who, TokenType: auth.TokenTypeAccess,
		Authorities: []string{string(auth.DashboardRead), string(auth.ReportWrite), string(auth.MemberRead)}}
	for _, a := range more {
		claims.Authorities = append(claims.Authorities, string(a))
	}
	return auth.WithBearer(auth.WithClaims(base, claims), who)
}

func reportChannelFixture(t *testing.T, api *Api, ctx context.Context, token string) {
	t.Helper()
	_, err := api.CreateNotificationChannel(ctx, &NotificationChannelCreateRequest{Token: token, ChannelType: ChannelTypeSMTP,
		Config: strPtr(`{"host":"smtp.example.com","port":587,"from":"a@example.com"}`), Enabled: true})
	require.NoError(t, err)
}

// A recipient is kept in the form user-management keeps a member's address in, whichever way the
// owner typed it, so the member finds the report and can stop it.
func TestRecipientsAreKeptInTheirCanonicalForm(t *testing.T) {
	api, _, base := reportsFixture(t)
	const eva = "eva@xn--bcher-kva.example"
	saved, err := api.SaveBoardReport(person(base, "acme", "ana@x.io"),
		aReport("weekly", "Eva@BÜCHER.example", "eva@bücher.example.", eva))
	require.NoError(t, err)
	require.Equal(t, []string{eva}, emailsOf(saved))
	stopped, err := api.SetBoardReportDelivery(person(base, "acme", eva), "weekly", false)
	require.NoError(t, err)
	require.NotNil(t, stopped.Recipients[0].StoppedAt)
}

func aReport(token string, recipients ...string) *BoardReportSaveRequest {
	return &BoardReportSaveRequest{Token: token, Name: "Plant week", DashboardToken: "plant", ChannelToken: "mail",
		Recipients: recipients, Cron: "0 7 * * 1", TimeZone: "Europe/Madrid", WindowDays: 7}
}

func reportsFixture(t *testing.T) (*Api, *fakeReportPeers, context.Context) {
	t.Helper()
	api := newTestApi(t)
	base := tenantCtx("acme")
	reportChannelFixture(t, api, base, "mail")
	return api, enableReports(t, api, "acme"), base
}

func emailsOf(r *BoardReport) (out []string) {
	for _, p := range r.Recipients {
		out = append(out, p.Email)
	}
	return out
}

func TestCSVSaveWithoutConsent(t *testing.T) {
	api, _, base := reportsFixture(t)
	ana := person(base, "acme", "ana@x.io")
	req := aReport("weekly", "ana@x.io")
	req.AttachCSV = new(true)
	made, err := api.SaveBoardReport(ana, req)
	require.NoError(t, err)
	require.Equal(t, &made.Permission, made.CSVPermission)
	req.ExpectedUpdatedAt = dcgraphql.FormatTime(made.UpdatedAt)
	req.AttachCSV = nil
	saved, err := api.SaveBoardReport(ana, req)
	require.NoError(t, err)
	require.Nil(t, saved.CSVPermission)
}

func TestCSVRecipientChange(t *testing.T) {
	api, _, base := reportsFixture(t)
	ana := person(base, "acme", "ana@x.io")
	req := aReport("weekly", "ana@x.io")
	req.AttachCSV = new(true)
	made, err := api.SaveBoardReport(ana, req)
	require.NoError(t, err)
	edit := aReport("weekly", "ben@x.io")
	edit.ExpectedUpdatedAt = dcgraphql.FormatTime(made.UpdatedAt)
	saved, err := api.SaveBoardReport(ana, edit)
	require.NoError(t, err)
	require.Equal(t, []string{"ben@x.io"}, emailsOf(saved))
	require.Nil(t, saved.CSVPermission)
	req.ExpectedUpdatedAt = edit.ExpectedUpdatedAt
	_, err = api.SaveBoardReport(ana, req)
	require.ErrorIs(t, err, ErrBoardReportMoved)
	current, err := api.BoardReport(ana, "weekly")
	require.NoError(t, err)
	require.Nil(t, current.CSVPermission)
}

func TestCSVSameTokenOtherTenant(t *testing.T) {
	api, _, base := reportsFixture(t)
	other := tenantCtx("globex")
	reportChannelFixture(t, api, other, "mail")
	api.BoardReports.Tenants["globex"] = true
	ben := person(other, "globex", "ben@x.io")
	untouched, err := api.SaveBoardReport(ben, aReport("weekly", "ben@x.io"))
	require.NoError(t, err)
	ana := person(base, "acme", "ana@x.io")
	req := aReport("weekly", "ana@x.io")
	made, err := api.SaveBoardReport(ana, req)
	require.NoError(t, err)
	req.ExpectedUpdatedAt, req.AttachCSV = dcgraphql.FormatTime(made.UpdatedAt), new(true)
	edited, err := api.SaveBoardReport(ana, req)
	require.NoError(t, err)
	require.Equal(t, &edited.Permission, edited.CSVPermission)
	got, err := api.BoardReport(ben, "weekly")
	require.NoError(t, err)
	require.Nil(t, got.CSVPermission)
	require.Equal(t, untouched.Permission, got.Permission)
}

func TestSaveBoardReportCreatesAndReplaces(t *testing.T) {
	api, peers, base := reportsFixture(t)
	ana := person(base, "acme", "ana@x.io")

	made, err := api.SaveBoardReport(ana, aReport("weekly", " Ben@X.io", "ana@x.io", "ben@x.io"))
	require.NoError(t, err)
	require.Equal(t, "ana@x.io", made.Owner)
	require.Equal(t, int64(7), made.DashboardID)
	require.Equal(t, []string{"ana@x.io", "ben@x.io"}, emailsOf(made))
	require.Equal(t, map[string]string{"permission-1": "ana@x.io"}, peers.live)

	// The same token without the version it was read at is a second report, not an edit.
	_, err = api.SaveBoardReport(ana, aReport("weekly", "ana@x.io"))
	var taken *conflict.Error
	require.ErrorAs(t, err, &taken)

	_, err = api.PauseBoardReport(ana, "weekly")
	require.NoError(t, err)
	stale := aReport("weekly", "ana@x.io")
	stale.ExpectedUpdatedAt = dcgraphql.FormatTime(made.UpdatedAt)
	_, err = api.SaveBoardReport(ana, stale)
	require.ErrorIs(t, err, ErrBoardReportMoved)
	require.Len(t, peers.live, 1, "a refused save must not leave an agreement behind")

	read, err := api.BoardReport(ana, "weekly")
	require.NoError(t, err)
	require.Equal(t, BoardReportPausedByOwner, *read.PauseReason)
	edit := aReport("weekly", "ana@x.io")
	edit.Name, edit.ExpectedUpdatedAt = "Renamed", dcgraphql.FormatTime(read.UpdatedAt)
	saved, err := api.SaveBoardReport(ana, edit)
	require.NoError(t, err)
	require.Equal(t, "Renamed", saved.Name)
	require.Nil(t, saved.PausedAt)
	require.Nil(t, saved.PauseReason)
	require.Equal(t, []string{"ana@x.io"}, emailsOf(saved))
	require.Equal(t, map[string]string{saved.Permission: "ana@x.io"}, peers.live, "the old agreement ends, the new one stays")

	gone, err := api.DeleteBoardReport(ana, "weekly")
	require.NoError(t, err)
	require.True(t, gone)
	require.Empty(t, peers.live)
	var left int64
	require.NoError(t, api.RDB.DB(base).Model(&BoardReportRecipient{}).Count(&left).Error)
	require.Zero(t, left)
	edit.ExpectedUpdatedAt = dcgraphql.FormatTime(saved.UpdatedAt)
	_, err = api.SaveBoardReport(ana, edit)
	require.ErrorIs(t, err, ErrBoardReportMoved, "an edit of a deleted report must not create it again")
}

func TestSaveBoardReportRefusals(t *testing.T) {
	api, peers, base := reportsFixture(t)
	for token, config := range map[string]string{"plain": `{"host":"smtp.example.com","port":25,"from":"a@example.com","security":"none"}`, "off": `{"host":"smtp.example.com","port":587,"from":"a@example.com"}`} {
		_, err := api.CreateNotificationChannel(base, &NotificationChannelCreateRequest{Token: token, ChannelType: ChannelTypeSMTP, Config: &config, Enabled: token != "off"})
		require.NoError(t, err)
	}
	createChannel(t, api, base, "hook", ChannelTypeWebhook, strPtr(anonymousWebhookConfig), nil)
	ana := person(base, "acme", "ana@x.io")
	many := make([]string, MaxBoardReportRecipients+1)
	for i := range many {
		many[i] = fmt.Sprintf("p%d@x.io", i)
	}
	for name, change := range map[string]func(*BoardReportSaveRequest){
		"no name":             func(r *BoardReportSaveRequest) { r.Name = "  " },
		"every minute":        func(r *BoardReportSaveRequest) { r.Cron = "* 7 * * *" },
		"every hour":          func(r *BoardReportSaveRequest) { r.Cron = "0 * * * *" },
		"two hours":           func(r *BoardReportSaveRequest) { r.Cron = "0 7,8 * * *" },
		"hour range":          func(r *BoardReportSaveRequest) { r.Cron = "0 7-9 * * *" },
		"minute step":         func(r *BoardReportSaveRequest) { r.Cron = "0/5 7 * * *" },
		"not a time":          func(r *BoardReportSaveRequest) { r.Cron = "0 99 * * *" },
		"unknown zone":        func(r *BoardReportSaveRequest) { r.TimeZone = "Mars/Base" },
		"window":              func(r *BoardReportSaveRequest) { r.WindowDays = 365 },
		"nobody":              func(r *BoardReportSaveRequest) { r.Recipients = nil },
		"too many":            func(r *BoardReportSaveRequest) { r.Recipients = many },
		"not an address":      func(r *BoardReportSaveRequest) { r.Recipients = []string{"ana"} },
		"header injection":    func(r *BoardReportSaveRequest) { r.Recipients = []string{"a@x.io\r\nBcc: b@y.io"} },
		"two addresses":       func(r *BoardReportSaveRequest) { r.Recipients = []string{"a@x.io,b@y.io"} },
		"no channel":          func(r *BoardReportSaveRequest) { r.ChannelToken = "none" },
		"webhook channel":     func(r *BoardReportSaveRequest) { r.ChannelToken = "hook" },
		"disabled channel":    func(r *BoardReportSaveRequest) { r.ChannelToken = "off" },
		"unencrypted channel": func(r *BoardReportSaveRequest) { r.ChannelToken = "plain" },
		"not their dashboard": func(r *BoardReportSaveRequest) { r.DashboardToken = "secret" },
	} {
		t.Run(name, func(t *testing.T) {
			request := aReport("weekly", "ana@x.io")
			change(request)
			_, err := api.SaveBoardReport(ana, request)
			var refusal *integrity.Refusal
			require.ErrorAs(t, err, &refusal)
			require.Zero(t, peers.made, "nothing may be recorded for a report that is refused")
		})
	}

	// Naming somebody else shows who is a member.
	alone := person(base, "acme", "ana@x.io")
	claims, _ := auth.ClaimsFromContext(alone)
	claims.Authorities = []string{string(auth.DashboardRead), string(auth.ReportWrite)}
	_, err := api.SaveBoardReport(alone, aReport("weekly", "ben@x.io"))
	require.ErrorContains(t, err, "member:read")
	_, err = api.SaveBoardReport(alone, aReport("alone", "ana@x.io"))
	require.NoError(t, err)

	for refusal, want := range map[boardreport.Refusal]error{
		boardreport.RefusalNotEnabled: ErrBoardReportsDisabled, boardreport.RefusalRights: auth.ErrForbidden,
	} {
		peers.refusal = refusal
		_, err = api.SaveBoardReport(ana, aReport("weekly", "ana@x.io"))
		require.ErrorIs(t, err, want)
	}
	peers.refusal = ""
	peers.err = errors.New("down")
	_, err = api.SaveBoardReport(ana, aReport("weekly", "ana@x.io"))
	require.ErrorIs(t, err, peers.err)
	found, err := api.BoardReport(ana, "weekly")
	require.NoError(t, err)
	require.Nil(t, found)
}

// A tenant that is not listed cannot save a report, and can still take one away.
func TestBoardReportsOffTakeNothingNewAndLetGo(t *testing.T) {
	api, peers, base := reportsFixture(t)
	ana, ben := person(base, "acme", "ana@x.io"), person(base, "acme", "ben@x.io")
	made, err := api.SaveBoardReport(ana, aReport("weekly", "ana@x.io", "ben@x.io"))
	require.NoError(t, err)

	api.BoardReports.Tenants = map[string]bool{"other": true}
	_, err = api.SaveBoardReport(ana, aReport("second", "ana@x.io"))
	require.ErrorIs(t, err, ErrBoardReportsDisabled)
	edit := aReport("weekly", "ana@x.io")
	edit.ExpectedUpdatedAt = dcgraphql.FormatTime(made.UpdatedAt)
	_, err = api.SaveBoardReport(ana, edit)
	require.ErrorIs(t, err, ErrBoardReportsDisabled)

	_, err = api.SetBoardReportDelivery(ben, "weekly", false)
	require.NoError(t, err)
	_, err = api.PauseBoardReport(ana, "weekly")
	require.NoError(t, err)
	gone, err := api.DeleteBoardReport(ana, "weekly")
	require.NoError(t, err)
	require.True(t, gone)
	require.Empty(t, peers.live)

	api.BoardReports = nil
	_, err = api.SaveBoardReport(ana, aReport("weekly", "ana@x.io"))
	require.ErrorIs(t, err, ErrBoardReportsDisabled)
}

func TestWhoSeesAndChangesABoardReport(t *testing.T) {
	api, _, base := reportsFixture(t)
	ana, ben, cat := person(base, "acme", "ana@x.io"), person(base, "acme", "ben@x.io"), person(base, "acme", "cat@x.io")
	root := person(base, "acme", "root@x.io", auth.MemberWrite)
	only := func(who string, authorities ...auth.Authority) context.Context {
		ctx := person(base, "acme", who, authorities...)
		claims, _ := auth.ClaimsFromContext(ctx)
		claims.Authorities = []string{string(auth.DashboardRead)}
		for _, a := range authorities {
			claims.Authorities = append(claims.Authorities, string(a))
		}
		return ctx
	}
	made, err := api.SaveBoardReport(ana, aReport("weekly", "ana@x.io", "ben@x.io"))
	require.NoError(t, err)
	_, err = api.SaveBoardReport(ana, aReport("own", "ana@x.io"))
	require.NoError(t, err)

	for _, c := range []struct {
		name    string
		ctx     context.Context
		weekly  []string // the recipients shown, nil when the report is not
		listed  int
		manages bool
	}{
		{"owner", ana, []string{"ana@x.io", "ben@x.io"}, 2, true},
		{"recipient", ben, []string{"ben@x.io"}, 1, false},
		{"somebody else", cat, nil, 0, false},
		{"administrator", root, []string{"ana@x.io", "ben@x.io"}, 2, true},
		{"member:write without report:write", only("hr@x.io", auth.MemberWrite), nil, 0, false},
		{"report:write without member:write", only("eve@x.io", auth.ReportWrite), nil, 0, false},
		{"owner who lost report:write", only("ana@x.io"), []string{"ana@x.io", "ben@x.io"}, 2, true},
		{"another tenant", person(tenantCtx("globex"), "globex", "ana@x.io", auth.MemberWrite), nil, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			one, err := api.BoardReport(c.ctx, "weekly")
			require.NoError(t, err)
			page, err := api.SearchBoardReports(c.ctx, BoardReportSearchCriteria{Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10}})
			require.NoError(t, err)
			require.Len(t, page.Results, c.listed)
			require.EqualValues(t, c.listed, page.Pagination.TotalRecords)
			if c.weekly == nil {
				require.Nil(t, one)
			} else {
				require.Equal(t, c.weekly, emailsOf(one))
				require.Equal(t, c.manages, ManagesBoardReport(c.ctx, one))
				for i := range page.Results {
					if page.Results[i].Token == "weekly" {
						require.Equal(t, c.weekly, emailsOf(&page.Results[i]))
					}
				}
			}
			if c.manages {
				return
			}
			_, err = api.PauseBoardReport(c.ctx, "weekly")
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			gone, err := api.DeleteBoardReport(c.ctx, "weekly")
			require.NoError(t, err)
			require.False(t, gone)
		})
	}

	// A recipient with report:write may not take the report over; an administrator may, and it is
	// then read with the administrator's rights.
	edit := aReport("weekly", "ben@x.io")
	edit.ExpectedUpdatedAt = dcgraphql.FormatTime(made.UpdatedAt)
	_, err = api.SaveBoardReport(ben, edit)
	require.ErrorIs(t, err, auth.ErrForbidden)
	paused, err := api.PauseBoardReport(root, "weekly")
	require.NoError(t, err)
	require.Equal(t, BoardReportPausedByAdmin, *paused.PauseReason)
	edit.ExpectedUpdatedAt = dcgraphql.FormatTime(paused.UpdatedAt)
	saved, err := api.SaveBoardReport(root, edit)
	require.NoError(t, err)
	require.Equal(t, "root@x.io", saved.Owner)

	// Stopping one's own report never depends on still holding report:write.
	_, err = api.PauseBoardReport(only("ana@x.io"), "own")
	require.NoError(t, err)
	gone, err := api.DeleteBoardReport(only("ana@x.io"), "own")
	require.NoError(t, err)
	require.True(t, gone)
}

// Everything but saving needs only dashboard:read, so a token cut down to reading must not change
// a report on behalf of the person it came from.
func TestATokenThatIsNotAPersonsSessionChangesNoReport(t *testing.T) {
	api, _, base := reportsFixture(t)
	_, err := api.SaveBoardReport(person(base, "acme", "ana@x.io"), aReport("weekly", "ana@x.io"))
	require.NoError(t, err)
	for name, change := range map[string]func(*auth.Claims){
		"agent":         func(c *auth.Claims) { c.ClientId = "an-agent" },
		"scoped token":  func(c *auth.Claims) { c.Scope = "read" },
		"report sender": func(c *auth.Claims) { c.ClientId = boardreport.ClientID },
		"service":       func(c *auth.Claims) { c.TokenType = auth.TokenTypeService },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := person(base, "acme", "ana@x.io")
			claims, _ := auth.ClaimsFromContext(ctx)
			change(claims)
			seen, err := api.BoardReport(ctx, "weekly")
			require.NoError(t, err)
			require.NotNil(t, seen, "reading stays possible")
			_, err = api.PauseBoardReport(ctx, "weekly")
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, err = api.DeleteBoardReport(ctx, "weekly")
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, err = api.SetBoardReportDelivery(ctx, "weekly", false)
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, err = api.SaveBoardReport(ctx, aReport("second", "ana@x.io"))
			require.ErrorIs(t, err, auth.ErrForbidden)
		})
	}
}

func TestAPersonsStopSurvivesTheOwnersEdits(t *testing.T) {
	api, _, base := reportsFixture(t)
	ana, ben := person(base, "acme", "ana@x.io"), person(base, "acme", "ben@x.io")
	report, err := api.SaveBoardReport(ana, aReport("weekly", "ana@x.io", "ben@x.io"))
	require.NoError(t, err)
	stopped, err := api.SetBoardReportDelivery(ben, "weekly", false)
	require.NoError(t, err)
	require.NotNil(t, stopped.Recipients[0].StoppedAt)
	save := func(recipients ...string) {
		t.Helper()
		request := aReport("weekly", recipients...)
		request.ExpectedUpdatedAt = dcgraphql.FormatTime(report.UpdatedAt)
		report, err = api.SaveBoardReport(ana, request)
		require.NoError(t, err)
	}
	save("ana@x.io")
	require.Equal(t, []string{"ana@x.io"}, emailsOf(report))
	_, err = api.SetBoardReportDelivery(ben, "weekly", true)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	page, err := api.SearchBoardReports(ben, BoardReportSearchCriteria{Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10}})
	require.NoError(t, err)
	require.Empty(t, page.Results, "a person taken off the list no longer sees the report")
	save("ana@x.io", "ben@x.io")
	require.Nil(t, report.Recipients[0].StoppedAt)
	require.NotNil(t, report.Recipients[1].StoppedAt, "putting a person back must not resume what they stopped")
	resumed, err := api.SetBoardReportDelivery(ben, "weekly", true)
	require.NoError(t, err)
	require.Nil(t, resumed.Recipients[0].StoppedAt)
}

func TestATenantHasALimitedNumberOfBoardReports(t *testing.T) {
	api, peers, base := reportsFixture(t)
	ana := person(base, "acme", "ana@x.io")
	for i := range MaxBoardReports {
		_, err := api.SaveBoardReport(ana, aReport(fmt.Sprintf("r%d", i), "ana@x.io"))
		require.NoError(t, err)
	}
	_, err := api.SaveBoardReport(ana, aReport("one-more", "ana@x.io"))
	require.ErrorContains(t, err, "delete one first")
	require.Len(t, peers.live, MaxBoardReports)
	_, err = api.DeleteBoardReport(ana, "r3")
	require.NoError(t, err)
	_, err = api.SaveBoardReport(ana, aReport("one-more", "ana@x.io"))
	require.NoError(t, err)
}

func TestAChannelAReportUsesIsNotDeleted(t *testing.T) {
	api, _, base := reportsFixture(t)
	ana := person(base, "acme", "ana@x.io")
	_, err := api.SaveBoardReport(ana, aReport("weekly", "ana@x.io"))
	require.NoError(t, err)
	_, err = api.DeleteNotificationChannel(base, "mail")
	require.ErrorIs(t, err, ErrChannelInUseByReport)
	_, err = api.DeleteBoardReport(ana, "weekly")
	require.NoError(t, err)
	gone, err := api.DeleteNotificationChannel(base, "mail")
	require.NoError(t, err)
	require.True(t, gone)
}
