// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

const (
	reportOwner = "pat@example.com"
	reportPw    = "pw-1"
)

// reportEnv is one member of acme holding report:write and a write authority, signed in.
type reportEnv struct {
	*sessionEnv
	owner *auth.Claims
}

func newReportEnv(t *testing.T, authorities ...auth.Authority) *reportEnv {
	t.Helper()
	if len(authorities) == 0 {
		authorities = []auth.Authority{auth.ReportWrite, auth.DeviceWrite}
	}
	e := &reportEnv{sessionEnv: scopedEnv(t)}
	e.standingMember(t, reportOwner, reportPw, authorities...)
	e.signIn(t)
	return e
}

func (e *reportEnv) signIn(t *testing.T) {
	t.Helper()
	_, pair := e.login(t, reportOwner, reportPw)
	claims, err := e.validator.Validate(pair.AccessToken)
	require.NoError(t, err)
	e.owner = claims
}

func (e *reportEnv) permission(t *testing.T) string {
	t.Helper()
	p, err := e.m.CreateReportPermission(context.Background(), "acme", e.owner)
	require.NoError(t, err)
	require.Empty(t, p.Refusal)
	require.NotEmpty(t, p.ID)
	return p.ID
}

func (e *reportEnv) token(t *testing.T, id string) boardreport.Token {
	t.Helper()
	got, err := e.m.IssueReportToken(context.Background(), "acme", id, nil)
	require.NoError(t, err)
	require.NotEqual(t, got.Token == "", got.Refusal == "", "exactly one of token and refusal must be set")
	return got
}

func (e *reportEnv) claims(t *testing.T, id string) *auth.Claims {
	t.Helper()
	got := e.token(t, id)
	require.Empty(t, got.Refusal)
	claims, err := e.validator.Validate(got.Token)
	require.NoError(t, err)
	return claims
}

func (e *reportEnv) ownerRow(t *testing.T) (*iam.Identity, *iam.Membership) {
	t.Helper()
	id, err := e.store.IdentityByEmail(context.Background(), reportOwner)
	require.NoError(t, err)
	mem := findMembership(id.Memberships, "acme")
	require.NotNil(t, mem)
	return id, mem
}

func (e *reportEnv) roles(t *testing.T, token string, authorities ...auth.Authority) {
	t.Helper()
	ctx := context.Background()
	held := make([]string, len(authorities))
	for i, a := range authorities {
		held[i] = string(a)
	}
	role := &iam.Role{Scope: iam.ScopeTenant, Token: token, Authorities: held}
	require.NoError(t, e.store.CreateRole(ctx, role))
	_, mem := e.ownerRow(t)
	require.NoError(t, e.store.ReplaceMembershipRoles(ctx, mem, []iam.Role{*role}))
}

func TestReportAuthoritiesAreReads(t *testing.T) {
	require.NotEmpty(t, reportAuthorities)
	for _, a := range reportAuthorities {
		require.True(t, strings.HasSuffix(a, ":read"), "%s is not a read", a)
	}
}

// The claims are what keep the token off writes, off the admin plane, off MCP and from acting as
// the person, so each is asserted here, on a token whose owner holds a write.
func TestReportTokenCarriesOnlyReadsAndNamesNobody(t *testing.T) {
	e := newReportEnv(t)
	require.True(t, e.owner.HasAuthority(auth.DeviceWrite), "control: the owner can write")
	id := e.permission(t)
	c := e.claims(t, id)

	want := []string{"dashboard:read", "device:read", "event:read", "state:read"}
	slices.Sort(c.Authorities)
	require.Equal(t, want, c.Authorities)
	require.Equal(t, auth.TokenTypeAccess, c.TokenType)
	require.Equal(t, "acme", c.Tenant)
	require.Equal(t, "service-account:board-report:"+id, c.Subject)
	require.Equal(t, c.Subject, c.Username)
	require.Empty(t, c.Email)
	require.Empty(t, c.SessionID)
	require.Empty(t, c.SessionEpoch)
	require.Empty(t, c.Amr)
	require.False(t, c.ActingAsSuperuser)
	require.Empty(t, c.Audience, "MCP requires its own audience")
	require.Empty(t, c.Scope, "MCP requires an OAuth scope")
	require.True(t, auth.IsAgentOrigin(c), "person-only operations must refuse it")
	require.WithinDuration(t, time.Now().Add(auth.DefaultScopedAccessTTL), c.ExpiresAt.Time, 5*time.Second)

	ctx := auth.WithClaims(context.Background(), c)
	require.NoError(t, auth.Authorize(ctx, auth.EventRead), "control: the token reads")
	require.ErrorIs(t, auth.Authorize(ctx, auth.DeviceWrite), auth.ErrForbidden)
	require.ErrorIs(t, auth.Authorize(ctx, auth.ReportWrite), auth.ErrForbidden)
	raw := e.token(t, id).Token
	_, err := e.validator.ValidateIdentity(raw)
	require.Error(t, err, "the admin plane accepts it")
	_, err = e.validator.ValidateService(raw)
	require.Error(t, err, "a service endpoint accepts it")
	_, err = e.validator.ValidateRefresh(raw)
	require.Error(t, err, "it can be refreshed")
	again, err := e.m.CreateReportPermission(context.Background(), "acme", c)
	require.NoError(t, err)
	require.Equal(t, boardreport.RefusalCaller, again.Refusal, "a report token recorded another permission")
}

// "*" in a role becomes the four reads, never a wildcard.
func TestReportTokenNarrowsAWildcardRole(t *testing.T) {
	e := newReportEnv(t, auth.AuthorityAll)
	require.ElementsMatch(t, reportAuthorities, e.claims(t, e.permission(t)).Authorities)
}

func TestReportTokenCarriesTheOwnersScope(t *testing.T) {
	e := newReportEnv(t)
	e.scopeMember(t, reportOwner, "north", "south")
	e.signIn(t)
	require.Equal(t, []string{"customer:north", "customer:south"}, e.owner.ScopeAnchors)
	id := e.permission(t)
	require.ElementsMatch(t, []string{"customer:north", "customer:south"}, e.claims(t, id).ScopeAnchors)
}

// Only an enabled person with an enabled membership of the whole tenant may be sent a report.
// Every case but the first two is somebody who may not.
func TestReportRecipientsAreCurrentWholeTenantMembers(t *testing.T) {
	ctx := context.Background()
	e := newReportEnv(t)
	member := func(email string) (*iam.Identity, *iam.Membership) {
		e.standingMember(t, email, "pw-2", auth.DeviceRead)
		id, err := e.store.IdentityByEmail(ctx, email)
		require.NoError(t, err)
		return id, findMembership(id.Memberships, "acme")
	}
	member("eva@xn--bcher-kva.example")
	off, _ := member("off@example.com")
	require.NoError(t, e.store.SetIdentityEnabled(ctx, off, false))
	_, out := member("out@example.com")
	require.NoError(t, e.store.SetMembershipEnabled(ctx, out, false))
	_, customer := member("customer@example.com")
	require.NoError(t, e.store.SetMembershipScope(ctx, customer, []string{"customer:north"}))
	_, group := member("group@example.com")
	require.NoError(t, e.store.SetMembershipScope(ctx, group, []string{"group:line-1"}))
	_, gone := member("gone@example.com")
	require.NoError(t, e.store.RemoveMembership(ctx, gone))
	elsewhere, mem := member("elsewhere@example.com")
	require.NoError(t, e.store.RemoveMembership(ctx, mem))
	_, err := e.store.AddMembership(ctx, elsewhere.ID, "globex", nil)
	require.NoError(t, err)

	id := e.permission(t)
	ask := func(recipients ...string) boardreport.Token {
		got, err := e.m.IssueReportToken(ctx, "acme", id, recipients)
		require.NoError(t, err)
		return got
	}
	got := ask(reportOwner, "eva@xn--bcher-kva.example", "off@example.com", "out@example.com", "customer@example.com",
		"group@example.com", "gone@example.com", "elsewhere@example.com", "stranger@example.com")
	require.NotEmpty(t, got.Token)
	require.ElementsMatch(t, []string{reportOwner, "eva@xn--bcher-kva.example"}, got.Recipients)
	require.Empty(t, ask().Recipients, "nobody asked about, nobody listed")
	require.Empty(t, ask("Eva@bücher.example").Recipients, "another spelling is not matched: the caller canonicalises")

	// A refused owner's answer says nothing about anybody else.
	_, err = e.m.RevokeReportPermission(ctx, "acme", id)
	require.NoError(t, err)
	require.Equal(t, boardreport.Token{Refusal: boardreport.RefusalRevoked}, ask("eva@xn--bcher-kva.example"))
}

// Somebody invited is not a member until they accept, so a report is not sent to them before that.
func TestReportRecipientsLeaveOutAPendingInvitation(t *testing.T) {
	const invitee = "invited@example.com"
	ctx := context.Background()
	session, boss := inviteEnv(t)
	e := &reportEnv{sessionEnv: session}
	e.standingMember(t, reportOwner, reportPw, auth.ReportWrite)
	e.signIn(t)
	_, code, err := e.admin.InviteMember(boss, admin.InviteInput{Email: invitee})
	require.NoError(t, err)

	id := e.permission(t)
	listed := func() []string {
		got, err := e.m.IssueReportToken(ctx, "acme", id, []string{reportOwner, invitee})
		require.NoError(t, err)
		require.NotEmpty(t, got.Token)
		return got.Recipients
	}
	require.Equal(t, []string{reportOwner}, listed())

	_, err = e.m.AcceptInvitation(ctx, code, ptr("pw-3"), nil)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{reportOwner, invitee}, listed(), "the control: accepting makes the difference")
}

// Each change happens after a token was issued successfully, so each case carries its control.
func TestReportTokenFollowsTheOwnerNow(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		change func(t *testing.T, e *reportEnv)
		want   boardreport.Refusal
	}{
		"person disabled": {func(t *testing.T, e *reportEnv) {
			id, _ := e.ownerRow(t)
			require.NoError(t, e.store.SetIdentityEnabled(ctx, id, false))
		}, boardreport.RefusalOwner},
		"person disabled and enabled again": {func(t *testing.T, e *reportEnv) {
			id, _ := e.ownerRow(t)
			require.NoError(t, e.store.SetIdentityEnabled(ctx, id, false))
			require.NoError(t, e.store.SetIdentityEnabled(ctx, id, true))
		}, boardreport.RefusalSignIn},
		"signed out everywhere": {func(t *testing.T, e *reportEnv) {
			_, err := e.m.RevokeSessions(ctx, reportOwner)
			require.NoError(t, err)
		}, boardreport.RefusalSignIn},
		"membership disabled": {func(t *testing.T, e *reportEnv) {
			_, mem := e.ownerRow(t)
			require.NoError(t, e.store.SetMembershipEnabled(ctx, mem, false))
		}, boardreport.RefusalOwner},
		"membership removed and added again": {func(t *testing.T, e *reportEnv) {
			_, err := e.admin.RemoveMembership(ctx, reportOwner, "acme")
			require.NoError(t, err)
			// Another member takes the freed row id first, so only a pinned row can tell.
			e.createMember(t, "sam@example.com", "pw-2")
			_, err = e.admin.AddMembership(ctx, reportOwner, "acme", []string{"standing-partial"})
			require.NoError(t, err)
		}, ""},
		"role no longer grants report:write": {func(t *testing.T, e *reportEnv) {
			e.roles(t, "plain", auth.DeviceWrite)
		}, boardreport.RefusalRights},
		"limited to a customer": {func(t *testing.T, e *reportEnv) {
			e.scopeMember(t, reportOwner, "north")
		}, boardreport.RefusalScope},
		"scope that does not parse": {func(t *testing.T, e *reportEnv) {
			_, mem := e.ownerRow(t)
			require.NoError(t, e.store.SetMembershipScope(ctx, mem, []string{"nonsense"}))
		}, boardreport.RefusalSignIn},
		"tenant disabled": {func(t *testing.T, e *reportEnv) {
			tn, err := e.store.TenantByToken(ctx, "acme")
			require.NoError(t, err)
			require.NoError(t, e.store.SetTenantEnabled(ctx, tn, false))
		}, boardreport.RefusalTenant},
		"tenant being deleted": {func(t *testing.T, e *reportEnv) {
			require.NoError(t, e.db().Exec("UPDATE iam_tenants SET purge_state = 'purging' WHERE token = 'acme'").Error)
		}, boardreport.RefusalTenant},
		"tenant row gone": {func(t *testing.T, e *reportEnv) {
			require.NoError(t, e.db().Exec("DELETE FROM iam_tenants WHERE token = 'acme'").Error)
		}, boardreport.RefusalTenant},
		"single sign-on now required": {func(t *testing.T, e *reportEnv) {
			tn, err := e.store.TenantByToken(ctx, "acme")
			require.NoError(t, err)
			require.NoError(t, e.store.SetTenantSsoEnforced(ctx, tn, true))
		}, boardreport.RefusalSignIn},
		"second factor now required": {func(t *testing.T, e *reportEnv) {
			tn, err := e.store.TenantByToken(ctx, "acme")
			require.NoError(t, err)
			require.NoError(t, e.store.SetTenantMfaRequired(ctx, tn, true))
		}, boardreport.RefusalSignIn},
		"past its end": {func(t *testing.T, e *reportEnv) {
			e.m.now = func() time.Time { return time.Now().Add(boardreport.PermissionTTL) }
		}, boardreport.RefusalExpired},
	} {
		t.Run(name, func(t *testing.T) {
			e := newReportEnv(t, auth.ReportWrite)
			id := e.permission(t)
			require.Empty(t, e.token(t, id).Refusal, "control: a token is issued before the change")
			tc.change(t, e)
			got := e.token(t, id)
			require.Empty(t, got.Token)
			if tc.want != "" {
				require.Equal(t, tc.want, got.Refusal)
			}
		})
	}
}

// A role changed to less or to more reaches the next token without a new permission.
func TestReportTokenReadsTheRolesEachTime(t *testing.T) {
	e := newReportEnv(t)
	id := e.permission(t)
	require.Equal(t, []string{"standing-partial"}, e.claims(t, id).Roles)
	e.roles(t, "other", auth.ReportWrite, auth.AlarmWrite)
	c := e.claims(t, id)
	require.Equal(t, []string{"other"}, c.Roles)
	require.ElementsMatch(t, reportAuthorities, c.Authorities)
}

// A sign-in that passed a second factor keeps its report when the tenant starts requiring one.
func TestReportPermissionRemembersTheSecondFactor(t *testing.T) {
	ctx := context.Background()
	e := newReportEnv(t)
	id := e.permission(t)
	require.NoError(t, e.db().Exec("UPDATE iam_report_permissions SET second_factor = ? WHERE token = ?", true, id).Error)
	tn, err := e.store.TenantByToken(ctx, "acme")
	require.NoError(t, err)
	require.NoError(t, e.store.SetTenantMfaRequired(ctx, tn, true))
	require.Empty(t, e.token(t, id).Refusal)
	require.NoError(t, e.db().Exec("UPDATE iam_report_permissions SET second_factor = ? WHERE token = ?", false, id).Error)
	require.Equal(t, boardreport.RefusalSignIn, e.token(t, id).Refusal)
}

// A permission made from a single sign-on stands only while its connection and link do.
func TestReportPermissionFromSingleSignOn(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (*reportEnv, *iam.IdpConnection, *iam.IdentityLink, string) {
		e := newReportEnv(t)
		conn := &iam.IdpConnection{Token: "corp", Name: "Corp", Kind: iam.IdpKindTenant, Enabled: true,
			Issuer: "https://idp.example.invalid", ClientID: "c", SessionMaxAgeSeconds: 60}
		require.NoError(t, e.store.CreateIdpConnection(ctx, conn))
		require.NoError(t, e.store.ReplaceConnectionTenants(ctx, conn, []string{"acme"}))
		id, _ := e.ownerRow(t)
		link := &iam.IdentityLink{IdentityID: id.ID, ConnectionID: conn.ID, Subject: "s", CreatedBy: "test"}
		require.NoError(t, e.store.CreateIdentityLink(ctx, link))
		sid, err := e.m.startSsoSession(reportOwner, id.SessionEpoch, conn, link, time.Now(), nil)
		require.NoError(t, err)
		e.owner.SessionID = sid
		p := e.permission(t)
		_, err = e.m.SetTenantSsoEnforced(ctx, "acme", true)
		require.NoError(t, err)
		// Past the session's own age limit, which the permission's end replaces.
		e.m.now = func() time.Time { return time.Now().Add(time.Hour) }
		require.Empty(t, e.token(t, p).Refusal, "control")
		return e, conn, link, p
	}
	for name, change := range map[string]func(t *testing.T, e *reportEnv, conn *iam.IdpConnection, link *iam.IdentityLink){
		"connection disabled": func(t *testing.T, e *reportEnv, conn *iam.IdpConnection, _ *iam.IdentityLink) {
			require.NoError(t, e.db().Exec("UPDATE iam_idp_connections SET enabled = ? WHERE id = ?", false, conn.ID).Error)
		},
		"connection serves another tenant": func(t *testing.T, e *reportEnv, conn *iam.IdpConnection, _ *iam.IdentityLink) {
			e.seedTenant(t, "globex")
			require.NoError(t, e.store.ReplaceConnectionTenants(ctx, conn, []string{"globex"}))
		},
		"unlinked and linked again": func(t *testing.T, e *reportEnv, conn *iam.IdpConnection, link *iam.IdentityLink) {
			require.NoError(t, e.db().Exec("UPDATE iam_identity_links SET id = id + 100 WHERE id = ?", link.ID).Error)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, conn, link, p := setup(t)
			change(t, e, conn, link)
			require.Equal(t, boardreport.RefusalSignIn, e.token(t, p).Refusal)
		})
	}
	t.Run("a sign-in with no link id is refused at creation", func(t *testing.T) {
		e := newReportEnv(t)
		id, _ := e.ownerRow(t)
		sid, err := e.m.putSession(sessionRecord{Email: reportOwner, Epoch: id.SessionEpoch, Method: SessionMethodSso, Anchor: time.Now()})
		require.NoError(t, err)
		e.owner.SessionID = sid
		got, err := e.m.CreateReportPermission(ctx, "acme", e.owner)
		require.NoError(t, err)
		require.Equal(t, boardreport.RefusalCaller, got.Refusal)
	})
}

func TestReportPermissionIsPinnedToItsTenantAndRevocable(t *testing.T) {
	ctx := context.Background()
	e := newReportEnv(t)
	e.seedTenant(t, "globex")
	id := e.permission(t)

	other, err := e.m.IssueReportToken(ctx, "globex", id, nil)
	require.NoError(t, err)
	require.Equal(t, boardreport.Token{Refusal: boardreport.RefusalNotFound}, other)
	require.Equal(t, boardreport.RefusalNotFound, e.token(t, uuid.NewString()).Refusal)

	done, err := e.m.RevokeReportPermission(ctx, "globex", id)
	require.NoError(t, err)
	require.False(t, done.Revoked, "another tenant revoked it")
	require.Empty(t, e.token(t, id).Refusal)

	done, err = e.m.RevokeReportPermission(ctx, "acme", id)
	require.NoError(t, err)
	require.True(t, done.Revoked)
	require.Equal(t, boardreport.RefusalRevoked, e.token(t, id).Refusal)
	done, err = e.m.RevokeReportPermission(ctx, "acme", id)
	require.NoError(t, err)
	require.False(t, done.Revoked)
}

func TestOnlyAPersonsOwnSessionRecordsAReportPermission(t *testing.T) {
	ctx := context.Background()
	e := newReportEnv(t)
	for name, tc := range map[string]struct {
		change func(c *auth.Claims)
		want   boardreport.Refusal
	}{
		"control":            {func(*auth.Claims) {}, ""},
		"another tenant":     {func(c *auth.Claims) { c.Tenant = "globex" }, boardreport.RefusalCaller},
		"identity token":     {func(c *auth.Claims) { c.TokenType = auth.TokenTypeIdentity }, boardreport.RefusalCaller},
		"service token":      {func(c *auth.Claims) { c.TokenType = auth.TokenTypeService }, boardreport.RefusalCaller},
		"operator in tenant": {func(c *auth.Claims) { c.ActingAsSuperuser = true }, boardreport.RefusalCaller},
		"OAuth client":       {func(c *auth.Claims) { c.ClientId = "agent-desktop" }, boardreport.RefusalCaller},
		"bound to a resource": {func(c *auth.Claims) {
			c.Audience = jwt.ClaimStrings{"https://mcp.example.invalid"}
		}, boardreport.RefusalCaller},
		"service account": {func(c *auth.Claims) {
			c.Subject, c.Username = "service-account:x", "service-account:x"
		}, boardreport.RefusalCaller},
		"no session":         {func(c *auth.Claims) { c.SessionID = "" }, boardreport.RefusalCaller},
		"ended session":      {func(c *auth.Claims) { c.SessionID = auth.SessionID(uuid.NewString()) }, boardreport.RefusalCaller},
		"someone else's sid": {func(c *auth.Claims) { c.Email, c.Username = "sam@example.com", "sam@example.com" }, boardreport.RefusalCaller},
		"no report:write":    {func(c *auth.Claims) { c.Authorities = []string{"device:write"} }, boardreport.RefusalRights},
	} {
		t.Run(name, func(t *testing.T) {
			c := *e.owner
			tc.change(&c)
			got, err := e.m.CreateReportPermission(ctx, "acme", &c)
			require.NoError(t, err)
			require.Equal(t, tc.want, got.Refusal)
			require.Equal(t, tc.want == "", got.ID != "")
		})
	}
	got, err := e.m.CreateReportPermission(ctx, "acme", nil)
	require.NoError(t, err)
	require.Equal(t, boardreport.RefusalCaller, got.Refusal)

	// The token still says report:write; the role no longer does.
	e.roles(t, "plain", auth.DeviceWrite)
	got, err = e.m.CreateReportPermission(ctx, "acme", e.owner)
	require.NoError(t, err)
	require.Equal(t, boardreport.RefusalRights, got.Refusal)
}

// The journal shows who agreed, and that a token was issued for them without saying they signed in.
func TestReportJournal(t *testing.T) {
	ctx := context.Background()
	e := newReportEnv(t)
	require.NoError(t, rdb.RegisterAuditJournal(e.db()))
	logins := e.auditCount(t, rdb.AuditOpLogin)
	id := e.permission(t)
	raw := e.token(t, id).Token
	_, err := e.m.RevokeReportPermission(ctx, "acme", id)
	require.NoError(t, err)
	e.token(t, id) // refused, and not journaled

	var rows []rdb.AuditEvent
	require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).
		Where("operation = ? OR table_name = ?", rdb.AuditOpReportToken, iam.ReportPermission{}.TableName()).Order("id").Find(&rows).Error)
	require.Len(t, rows, 3)
	require.Equal(t, reportOwner, rows[0].Actor)
	require.Equal(t, id, rows[0].EntityLabel)
	require.Equal(t, rdb.AuditOpReportToken, rows[1].Operation)
	require.Equal(t, rdb.AuditCategoryAuth, rows[1].Category)
	require.Equal(t, "service-account:board-report:"+id, rows[1].Actor)
	require.Equal(t, "acme", rows[1].TenantId)
	require.Equal(t, reportOwner, rows[1].EntityLabel)
	require.NotContains(t, rows[1].EntityLabel+rows[1].Actor, raw)
	require.Equal(t, boardreport.Subject, rows[2].Actor)
	require.Equal(t, id, rows[2].EntityLabel)
	for _, r := range rows {
		require.Equal(t, "acme", r.TenantId)
	}
	require.Positive(t, logins, "control: a login is journaled")
	require.Equal(t, logins, e.auditCount(t, rdb.AuditOpLogin), "issuing a report token was journaled as a login")
}

// No journal row, no token.
func TestReportTokenIsWithheldWhenItCannotBeJournaled(t *testing.T) {
	e := newReportEnv(t)
	id := e.permission(t)
	require.NoError(t, e.db().Exec("ALTER TABLE audit_events RENAME TO audit_events_gone").Error)
	got, err := e.m.IssueReportToken(context.Background(), "acme", id, nil)
	require.Error(t, err)
	require.Empty(t, got)
}

// A store failure is an error, so the caller retries; it is never a refusal, which pauses.
func TestReportStoreFailureIsNotARefusal(t *testing.T) {
	e := newReportEnv(t)
	id := e.permission(t)
	repair := e.breakIdentityStore(t)
	got, err := e.m.IssueReportToken(context.Background(), "acme", id, nil)
	require.Error(t, err)
	require.Empty(t, got)
	repair()
	require.Empty(t, e.token(t, id).Refusal)
}
