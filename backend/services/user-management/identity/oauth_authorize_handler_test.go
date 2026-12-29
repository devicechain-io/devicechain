// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"fmt"
	"github.com/devicechain-io/dc-microservice/core"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// fakeAuthorizeSvc is an injectable AuthorizeService for driving the handler.
type fakeAuthorizeSvc struct {
	client      *iam.OAuthClient
	resolveErr  error
	loginResult *IdentityAuth
	loginErr    error
	email       string
	emailErr    error
	code        string
	codeErr     error
	mfaResult   *IdentityAuth
	mfaErr      error
	mfaGot      [3]string // challenge, code, source of the last VerifyMfa
	recorded    []ResourceCheck
}

func (f *fakeAuthorizeSvc) ResolveAuthorizeClient(context.Context, string, string) (*iam.OAuthClient, error) {
	return f.client, f.resolveErr
}
func (f *fakeAuthorizeSvc) Login(context.Context, string, string) (*IdentityAuth, error) {
	return f.loginResult, f.loginErr
}
func (f *fakeAuthorizeSvc) VerifyMfa(_ context.Context, challenge, code, source string) (*IdentityAuth, error) {
	f.mfaGot = [3]string{challenge, code, source}
	return f.mfaResult, f.mfaErr
}
func (f *fakeAuthorizeSvc) IdentitySubject(string) (IdentitySubject, error) {
	return IdentitySubject{Email: f.email, SessionEpoch: "epoch"}, f.emailErr
}
func (f *fakeAuthorizeSvc) AuthorizeSuperuserTenants(context.Context, string) ([]MembershipInfo, bool, error) {
	return nil, false, nil
}
func (f *fakeAuthorizeSvc) IssueAuthorizationCode(context.Context, *iam.OAuthClient, AuthorizeParams, IdentitySubject, string) (string, error) {
	return f.code, f.codeErr
}

func (f *fakeAuthorizeSvc) ValidateAuthorize(client *iam.OAuthClient, p AuthorizeParams) (ResourceCheck, error) {
	return ValidateAuthorizeRequest(client, p, harnessResourcePolicy)
}
func (f *fakeAuthorizeSvc) RecordAuthorizeResource(_ *iam.OAuthClient, rc ResourceCheck) {
	f.recorded = append(f.recorded, rc)
}

func (f *fakeAuthorizeSvc) SsoReady() bool { return false }
func (f *fakeAuthorizeSvc) BeginAuthorizeSso(context.Context, string, AuthorizeParams, string) (*AuthorizeSsoBegin, error) {
	return nil, ErrSsoUnavailable
}
func (f *fakeAuthorizeSvc) ResumeAuthorizeSso(context.Context, string, string) (*AuthorizeResume, error) {
	return nil, ErrSsoCodeInvalid
}

// validClient is registered for read-only with a loopback redirect.
func validClient() *iam.OAuthClient {
	return &iam.OAuthClient{ClientId: "mcp", Scopes: []string{"read-only"}, RedirectURIs: []string{"http://127.0.0.1/cb"}, Enabled: true}
}

// validParams is a well-formed authorization request.
func validParams() url.Values {
	return url.Values{
		"response_type":         {"code"},
		"client_id":             {"mcp"},
		"redirect_uri":          {"http://127.0.0.1:5000/cb"},
		"scope":                 {"read-only"},
		"state":                 {"the-state"},
		"code_challenge":        {"abc"},
		"code_challenge_method": {"S256"},
	}
}

func getAuthorize(svc AuthorizeService, q url.Values) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	AuthorizeHandler(svc).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, AuthorizePath+"?"+q.Encode(), nil))
	return rec
}

func postAuthorize(svc AuthorizeService, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, AuthorizePath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	AuthorizeHandler(svc).ServeHTTP(rec, req)
	return rec
}

func TestOAuthAuthorizeLoginComparesOnceForEveryAccountState(t *testing.T) {
	testAuthorizeLoginCompares(t, false)
}

func TestProviderAuthorizeLoginComparesOnceForEveryAccountState(t *testing.T) {
	testAuthorizeLoginCompares(t, true)
}

func testAuthorizeLoginCompares(t *testing.T, provider bool) {
	t.Helper()
	e := newMfaEnv(t)
	form := openIDRequest()
	var h http.Handler = AuthorizeHandler(e.m)
	if provider {
		configureOpenID(t, e.sessionEnv)
		mux := http.NewServeMux()
		require.NoError(t, e.m.RegisterProviderOpenID(t.Context(), mux, sessClient, sessRedirect))
		h = mux
	} else {
		form.Set("scope", "read-only")
		form.Del("nonce")
	}
	const known = "known@example.org"
	id, err := e.admin.CreateIdentity(t.Context(), admin.CreateIdentityInput{
		Email: known, Enabled: true, Password: "correct-horse-battery-staple",
	})
	require.NoError(t, err)
	storedCost, err := bcrypt.Cost([]byte(id.PasswordHash))
	require.NoError(t, err)
	require.NoError(t, e.store.CreateIdentity(t.Context(), &iam.Identity{
		Email: "disabled@example.org", PasswordHash: id.PasswordHash,
	}))
	require.NoError(t, e.store.CreateIdentity(t.Context(), &iam.Identity{
		Email: "passwordless@example.org", Enabled: true,
	}))
	var hashes []string
	e.m.credentials, err = credential.NewChecker(credentialtest.NewStore(), map[credential.Kind]credential.Policy{
		credential.KindIdentity: CredentialPolicies[credential.KindIdentity],
	},
		credential.WithCompareObserver(func(hash []byte) { hashes = append(hashes, string(hash)) }))
	require.NoError(t, err)
	form.Set("step", "login")
	form.Set("password", "wrong password")
	var dummy string
	for _, email := range []string{known, "unknown@example.org", "disabled@example.org", "passwordless@example.org"} {
		t.Run(email, func(t *testing.T) {
			hashes = nil
			form.Set("email", email)
			w := postProvider(h, form, nil)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), "Invalid email or password.")
			require.Len(t, hashes, 1)
			cost, err := bcrypt.Cost([]byte(hashes[0]))
			require.NoError(t, err)
			require.Equal(t, storedCost, cost)
			if email == known {
				require.Equal(t, id.PasswordHash, hashes[0])
			} else {
				require.NotEqual(t, id.PasswordHash, hashes[0])
				if dummy == "" {
					dummy = hashes[0]
				}
				require.Equal(t, dummy, hashes[0])
			}
		})
	}
}

func TestAuthorize_MethodNotAllowed(t *testing.T) {
	rec := httptest.NewRecorder()
	AuthorizeHandler(&fakeAuthorizeSvc{}).ServeHTTP(rec, httptest.NewRequest(http.MethodPut, AuthorizePath, nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", rec.Code)
	}
}

// An unknown/unregistered client renders an error PAGE and must NEVER redirect
// (the redirect_uri is untrusted).
func TestAuthorize_ClientUnknownRendersErrorNoRedirect(t *testing.T) {
	svc := &fakeAuthorizeSvc{resolveErr: ErrAuthorizeClientUnknown}
	rec := getAuthorize(svc, validParams())
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Errorf("must not redirect on an untrusted client/redirect; got Location %q", loc)
	}
	if !strings.Contains(rec.Body.String(), "Do not proceed") {
		t.Errorf("expected the error page body")
	}
}

// A parameter error (here response_type != code), once the client+redirect are
// trusted, redirects back with an RFC 6749 §4.1.2.1 error code + state.
func TestAuthorize_ParamErrorRedirectsBack(t *testing.T) {
	svc := &fakeAuthorizeSvc{client: validClient()}
	q := validParams()
	q.Set("response_type", "token")
	rec := getAuthorize(svc, q)
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if loc.Query().Get("error") != "unsupported_response_type" {
		t.Errorf("error = %q, want unsupported_response_type", loc.Query().Get("error"))
	}
	if loc.Query().Get("state") != "the-state" {
		t.Errorf("state not echoed on the error redirect")
	}
}

func TestAuthorize_GETRendersLogin(t *testing.T) {
	rec := getAuthorize(&fakeAuthorizeSvc{client: validClient()}, validParams())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `name="password"`) || !strings.Contains(body, `value="login"`) {
		t.Errorf("expected the login form")
	}
	// The state is reflected into a hidden field and MUST be HTML-escaped in context
	// (auto-escaping by html/template) — smoke-check a scripty state can't break out.
	q := validParams()
	q.Set("state", `"><script>x</script>`)
	rec = getAuthorize(&fakeAuthorizeSvc{client: validClient()}, q)
	if strings.Contains(rec.Body.String(), "<script>x</script>") {
		t.Errorf("reflected state was not escaped — XSS")
	}
}

func TestAuthorize_LoginSuccessRendersConsent(t *testing.T) {
	svc := &fakeAuthorizeSvc{
		client:      validClient(),
		loginResult: &IdentityAuth{IdentityToken: "id-tok", Memberships: []MembershipInfo{{Tenant: "acme"}}},
	}
	form := validParams()
	form.Set("step", "login")
	form.Set("email", "a@b.c")
	form.Set("password", "pw")
	rec := postAuthorize(svc, form)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `value="consent"`) || !strings.Contains(body, `value="allow"`) {
		t.Errorf("expected the consent form")
	}
	if !strings.Contains(body, "acme") || !strings.Contains(body, "id-tok") {
		t.Errorf("consent form should carry the tenant options + identity token")
	}
	if !strings.Contains(body, "read-only") {
		t.Errorf("consent form should list the requested scope")
	}
}

func TestAuthorizeTenantChoices(t *testing.T) {
	e := newSessionEnv(t)
	ctx := t.Context()
	const email, password, name = "member@example.com", "member-pw", "<b>Acme</b> & Co"
	e.createMember(t, email, password)
	for _, tenant := range []string{"acme-west", "unnamed", "disabled"} {
		e.seedTenant(t, tenant)
		_, err := e.admin.AddMembership(ctx, email, tenant, nil)
		require.NoError(t, err)
	}
	e.nameTenant(t, "acme", name)
	e.nameTenant(t, "acme-west", name)
	disabled := e.nameTenant(t, "disabled", "Disabled tenant")
	require.NoError(t, e.store.SetTenantEnabled(ctx, disabled, false))
	e.seedTenant(t, "foreign")
	e.nameTenant(t, "foreign", "Foreign tenant")

	form := authorizeForm("login", url.Values{"email": {email}, "password": {password}})
	form.Set("client_id", sessClient)
	form.Set("redirect_uri", sessRedirect)
	form.Set("state", authzState)
	form.Set("code_challenge", pkceChallenge(sessVerifier))
	page := postAuthorize(e.m, form)
	identityToken := consentOK(t, page)
	body := page.Body.String()
	require.NotContains(t, body, name, "tenant names must be escaped as text")
	require.Equal(t, 2, strings.Count(body, "&lt;b&gt;Acme&lt;/b&gt; &amp; Co"))
	for _, id := range []string{"acme", "acme-west"} {
		require.Contains(t, body, `name="tenant" value="`+id+`"`)
		require.Contains(t, body, `class="muted tenant-id">`+id+`</span>`)
	}
	require.Contains(t, body, `name="tenant" value="unnamed"`)
	require.Contains(t, body, "<span>unnamed</span>")
	for _, id := range []string{"disabled", "foreign"} {
		require.NotContains(t, body, `name="tenant" value="`+id+`"`)
	}

	form.Del("email")
	form.Del("password")
	form.Set("step", "consent")
	form.Set("action", "allow")
	form.Set("identity_token", identityToken)
	form.Set("tenant", "acme-west")
	code := codeOf(t, postAuthorize(e.m, form))
	tokens, err := e.redeem(code)
	require.NoError(t, err)
	claims, err := e.validator.Validate(tokens.AccessToken)
	require.NoError(t, err)
	require.Equal(t, "acme-west", claims.Tenant)
}

func TestAuthorizeSuperuserTenantChoices(t *testing.T) {
	e := newSessionEnv(t)
	ctx := t.Context()
	const email, password = "operator@example.com", "operator-pw"
	e.createMember(t, email, password)
	require.NoError(t, e.store.EnsureRole(ctx, iam.ScopeSystem, iam.SuperuserRoleToken, "Superuser", []string{"*"}))
	_, err := e.admin.SetSystemRoles(ctx, email, []string{iam.SuperuserRoleToken})
	require.NoError(t, err)
	e.seedTenant(t, "other")
	e.nameTenant(t, "other", "Other tenant")
	form := authorizeForm("login", url.Values{"email": {email}, "password": {password}})
	svc := realAuthorize{e.m}

	page := postAuthorize(svc, form)
	consentOK(t, page)
	require.Contains(t, page.Body.String(), `name="tenant" value="other"`)
	require.Contains(t, page.Body.String(), "Other tenant")
	require.Contains(t, page.Body.String(), `name="tenant_override"`)

	id, err := e.store.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	require.NoError(t, e.store.UpdateIdentityFields(ctx, id, map[string]any{"password_from_invitation": true}))
	page = postAuthorize(svc, form)
	require.Contains(t, page.Body.String(), "No tenants are available for this sign-in.")
	require.NotContains(t, page.Body.String(), "Other tenant")
	require.NotContains(t, page.Body.String(), `name="tenant_override"`)
}

func TestAuthorizeSuperuserTenantListIsBounded(t *testing.T) {
	e := newSessionEnv(t)
	ctx := t.Context()
	const email, password = "operator@example.com", "operator-pw"
	e.createMember(t, email, password)
	require.NoError(t, e.store.EnsureRole(ctx, iam.ScopeSystem, iam.SuperuserRoleToken, "Superuser", []string{"*"}))
	_, err := e.admin.SetSystemRoles(ctx, email, []string{iam.SuperuserRoleToken})
	require.NoError(t, err)
	form := authorizeForm("login", url.Values{"email": {email}, "password": {password}})
	svc := realAuthorize{e.m}
	// The sessionEnv already holds one tenant, acme.
	for i := 1; i < authorizeTenantListMax; i++ {
		e.seedTenant(t, fmt.Sprintf("bulk-%03d", i))
	}
	page := postAuthorize(svc, form)
	consentOK(t, page)
	require.Equal(t, authorizeTenantListMax, strings.Count(page.Body.String(), `name="tenant" value="`))

	e.seedTenant(t, "one-too-many")
	page = postAuthorize(svc, form)
	consentOK(t, page)
	require.NotContains(t, page.Body.String(), `name="tenant" value="`, "above the cap there is no list")
	require.Contains(t, page.Body.String(), `<input id="tenant-id" type="text" name="tenant" required>`)
	require.Contains(t, page.Body.String(), "overflow-y:auto")
}

func TestAuthorizeLiveTenantChoicesReadOnlyTokenAndName(t *testing.T) {
	e := newSessionEnv(t)
	ctx := t.Context()
	e.seedTenant(t, "gone")
	gone := e.nameTenant(t, "gone", "Gone")
	require.NoError(t, e.store.SetTenantEnabled(ctx, gone, false))
	e.nameTenant(t, "acme", "Acme")
	rows, err := e.store.LiveTenantChoices(ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "acme", rows[0].Token)
	require.Equal(t, "Acme", rows[0].Name.String)
	require.Zero(t, rows[0].TierID, "no tier, config or logo is read")
	require.Empty(t, rows[0].BrandingLogo)
}

func TestAuthorizeInvitedSuperuserKeepsAMembershipInADisabledTenantByID(t *testing.T) {
	e := newSessionEnv(t)
	ctx := t.Context()
	const email, password = "operator@example.com", "operator-pw"
	e.createMember(t, email, password)
	require.NoError(t, e.store.EnsureRole(ctx, iam.ScopeSystem, iam.SuperuserRoleToken, "Superuser", []string{"*"}))
	_, err := e.admin.SetSystemRoles(ctx, email, []string{iam.SuperuserRoleToken})
	require.NoError(t, err)
	e.seedTenant(t, "paused")
	_, err = e.admin.AddMembership(ctx, email, "paused", nil)
	require.NoError(t, err)
	paused := e.nameTenant(t, "paused", "Paused Works")
	require.NoError(t, e.store.SetTenantEnabled(ctx, paused, false))
	id, err := e.store.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	require.NoError(t, e.store.UpdateIdentityFields(ctx, id, map[string]any{"password_from_invitation": true}))
	require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).Model(&iam.Membership{}).
		Where("identity_id = ? AND tenant_id = ?", id.ID, "paused").Update("admits_invited_password", true).Error)

	page := postAuthorize(realAuthorize{e.m}, authorizeForm("login", url.Values{"email": {email}, "password": {password}}))
	consentOK(t, page)
	require.Contains(t, page.Body.String(), `name="tenant" value="paused"`)
	require.NotContains(t, page.Body.String(), "Paused Works", "the name of a tenant not available stays undisclosed")
}

func TestAuthorize_LoginFailureRerendersLogin(t *testing.T) {
	svc := &fakeAuthorizeSvc{client: validClient(), loginErr: ErrInvalidCredentials}
	form := validParams()
	form.Set("step", "login")
	rec := postAuthorize(svc, form)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Invalid email or password") {
		t.Errorf("expected the login error message")
	}
}

func TestAuthorize_ConsentDenyRedirectsAccessDenied(t *testing.T) {
	svc := &fakeAuthorizeSvc{client: validClient()}
	form := validParams()
	form.Set("step", "consent")
	form.Set("action", "deny")
	rec := postAuthorize(svc, form)
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if loc.Query().Get("error") != "access_denied" {
		t.Errorf("error = %q, want access_denied", loc.Query().Get("error"))
	}
}

func TestAuthorize_ConsentAllowRedirectsCode(t *testing.T) {
	svc := &fakeAuthorizeSvc{client: validClient(), email: "a@b.c", code: "the-code"}
	form := validParams()
	form.Set("step", "consent")
	form.Set("action", "allow")
	form.Set("identity_token", "id-tok")
	form.Set("tenant", "acme")
	rec := postAuthorize(svc, form)
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if loc.Query().Get("code") != "the-code" {
		t.Errorf("code = %q, want the-code", loc.Query().Get("code"))
	}
	if loc.Query().Get("state") != "the-state" {
		t.Errorf("state not echoed on the success redirect")
	}
	if loc.Host != "127.0.0.1:5000" || loc.Path != "/cb" {
		t.Errorf("redirect went to the wrong place: %s", loc)
	}
}

// A consent POST whose (attacker-tampered) tenant the subject cannot access must
// fail closed: IssueAuthorizationCode denies it → access_denied redirect, never a
// code. This locks the invariant at the handler layer.
func TestAuthorize_ConsentTenantTamperFailsClosed(t *testing.T) {
	svc := &fakeAuthorizeSvc{client: validClient(), email: "a@b.c", codeErr: errTenantAccessDenied}
	form := validParams()
	form.Set("step", "consent")
	form.Set("action", "allow")
	form.Set("identity_token", "id-tok")
	form.Set("tenant", "a-tenant-the-user-cannot-access")
	rec := postAuthorize(svc, form)
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if loc.Query().Has("code") {
		t.Errorf("a code must NOT be issued for an inaccessible tenant")
	}
	if loc.Query().Get("error") != "access_denied" {
		t.Errorf("error = %q, want access_denied", loc.Query().Get("error"))
	}
}

// The rendered pages carry a live identity token + reflect an auth code, so they
// must be non-cacheable and framing-denied.
func TestAuthorize_PagesAreNonCacheable(t *testing.T) {
	rec := getAuthorize(&fakeAuthorizeSvc{client: validClient()}, validParams())
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	if xfo := rec.Header().Get("X-Frame-Options"); xfo != "DENY" {
		t.Errorf("X-Frame-Options = %q, want DENY", xfo)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("CSP missing frame-ancestors: %q", csp)
	}
}

// A bad/expired identity token on consent renders an error page (does not redirect
// with a code).
func TestAuthorize_ConsentBadIdentityToken(t *testing.T) {
	svc := &fakeAuthorizeSvc{client: validClient(), emailErr: ErrInvalidToken}
	form := validParams()
	form.Set("step", "consent")
	form.Set("action", "allow")
	rec := postAuthorize(svc, form)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
	if rec.Header().Get("Location") != "" {
		t.Errorf("must not redirect with a bad identity token")
	}
}

// An identity token whose session has ENDED since it was minted (a password reset,
// disable or delete) passes the signature check but is refused at the mint. That is
// the user's sign-in expiring, not the user refusing the client, so it renders the
// session-expired page and does NOT redirect access_denied to the client.
func TestAuthorize_ConsentEndedSessionRendersSessionExpired(t *testing.T) {
	svc := &fakeAuthorizeSvc{client: validClient(), email: "a@b.c", codeErr: ErrInvalidToken}
	form := validParams()
	form.Set("step", "consent")
	form.Set("action", "allow")
	form.Set("identity_token", "id-tok")
	form.Set("tenant", "acme")
	rec := postAuthorize(svc, form)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Errorf("an ended session must not redirect to the client; Location = %q", loc)
	}
	if !strings.Contains(rec.Body.String(), "Session expired") {
		t.Errorf("an ended session must render the session-expired page; body = %q", rec.Body.String())
	}
}

func TestBuildRedirect(t *testing.T) {
	got := buildRedirect("http://127.0.0.1:5000/cb", map[string]string{"code": "c", "state": "s", "empty": ""})
	u, _ := url.Parse(got)
	if u.Query().Get("code") != "c" || u.Query().Get("state") != "s" {
		t.Errorf("params not appended: %s", got)
	}
	if u.Query().Has("empty") {
		t.Errorf("empty param should be omitted")
	}
	// A redirect URI with a pre-existing query keeps it.
	got = buildRedirect("https://c.example.com/cb?x=1", map[string]string{"code": "c"})
	u, _ = url.Parse(got)
	if u.Query().Get("x") != "1" || u.Query().Get("code") != "c" {
		t.Errorf("existing query not preserved: %s", got)
	}
}

// 🔴 THE CONSENT SCREEN IS THE WHOLE ARGUMENT FOR A SEPARATE `location` SCOPE, and until
// this test it was the one part of that argument nothing checked. The only existing
// assertion looked for the substring "read-only" on a single-scope request, which says
// nothing about whether a two-scope request renders both — the exact claim the design
// rests on.
func TestConsentScreenNamesEveryScopeBeingDelegated(t *testing.T) {
	scopes := consentScopes(auth.ScopeReadOnly + " " + auth.ScopeLocation)
	if len(scopes) != 2 {
		t.Fatalf("consentScopes rendered %d entries for a two-scope request: %+v", len(scopes), scopes)
	}

	var buf bytes.Buffer
	if err := authorizeConsentTmpl.Execute(&buf, authorizeConsentData{
		Params:      AuthorizeParams{Scope: auth.ScopeReadOnly + " " + auth.ScopeLocation},
		ClientName:  "An AI assistant",
		Memberships: []MembershipInfo{{Tenant: "acme"}},
		Scopes:      scopes,
	}); err != nil {
		t.Fatalf("render consent: %v", err)
	}
	page := buf.String()

	// Position must be named as a consequence, not as a category. A person approving
	// "location" is not being told what they are handing over.
	if !strings.Contains(page, "where your devices have been") {
		t.Errorf("the consent screen does not say what the location scope delegates:\n%s", page)
	}
	if !strings.Contains(page, "Read your devices") {
		t.Errorf("the consent screen does not describe the read-only scope:\n%s", page)
	}
	// And the counterweight: a request for read-only ALONE must not mention position,
	// or the split buys nothing.
	buf.Reset()
	if err := authorizeConsentTmpl.Execute(&buf, authorizeConsentData{
		Params:      AuthorizeParams{Scope: auth.ScopeReadOnly},
		ClientName:  "An AI assistant",
		Memberships: []MembershipInfo{{Tenant: "acme"}},
		Scopes:      consentScopes(auth.ScopeReadOnly),
	}); err != nil {
		t.Fatalf("render consent: %v", err)
	}
	if strings.Contains(buf.String(), "where your devices have been") {
		t.Error("a read-only-alone request offered position on the consent screen")
	}
}

// An undescribed scope must still render, as its own token. ScopeDescription is total
// so that adding a scope and forgetting a sentence degrades to the old behaviour rather
// than producing a blank bullet a person would approve without reading anything.
func TestAnUndescribedScopeStillRenders(t *testing.T) {
	got := auth.ScopeDescription("some-future-scope")
	if got != "some-future-scope" {
		t.Errorf("ScopeDescription(unknown) = %q, want the token itself", got)
	}
}

// A browser applies the consent page's form-action to the redirects that follow a form post, so a
// 302 to the client leaves the person on the consent page. The answer to a browser is a page that
// moves it on; a client that drives the forms itself, and the first GET, keep the 302.
func TestAuthorizeReturnsABrowserToTheClientByNavigation(t *testing.T) {
	const redirect = "http://127.0.0.1:5000/cb"
	const state = `a+b/c= &"'><script>x</script>%2F;é`
	form := validParams()
	form.Set("redirect_uri", redirect)
	form.Set("state", state)
	form.Set("step", "consent")
	send := func(svc AuthorizeService, method, action, accept string) *httptest.ResponseRecorder {
		form.Set("action", action)
		req := httptest.NewRequest(method, AuthorizePath, strings.NewReader(form.Encode()))
		if method == http.MethodGet {
			req = httptest.NewRequest(method, AuthorizePath+"?"+form.Encode(), nil)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", accept)
		rec := httptest.NewRecorder()
		AuthorizeHandler(svc).ServeHTTP(rec, req)
		return rec
	}
	const browser = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
	refresh := regexp.MustCompile(`http-equiv="refresh" content="0;url=([^"]+)"`)
	svc := &fakeAuthorizeSvc{client: validClient(), email: "a@b.c", code: "the-code"}

	for action, want := range map[string][2]string{"allow": {"code", "the-code"}, "deny": {"error", "access_denied"}} {
		t.Run(action, func(t *testing.T) {
			rec := send(svc, http.MethodPost, action, browser)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Empty(t, rec.Header().Get("Location"))
			require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
			require.Equal(t, "no-referrer", rec.Header().Get("Referrer-Policy"))
			require.Contains(t, rec.Header().Get("Content-Security-Policy"), "form-action 'self';")
			require.NotContains(t, rec.Body.String(), "<script>")
			link := ssoGoLink.FindStringSubmatch(rec.Body.String())
			meta := refresh.FindStringSubmatch(rec.Body.String())
			require.Len(t, link, 2, rec.Body.String())
			require.Len(t, meta, 2, rec.Body.String())

			api := send(svc, http.MethodPost, action, "*/*")
			require.Equal(t, http.StatusFound, api.Code)
			for _, target := range []string{html.UnescapeString(link[1]), html.UnescapeString(meta[1]), api.Header().Get("Location")} {
				u := mustParse(t, target)
				require.Equal(t, redirect, u.Scheme+"://"+u.Host+u.Path)
				require.Equal(t, want[1], u.Query().Get(want[0]))
				require.Equal(t, state, u.Query().Get("state"))
			}
		})
	}

	form.Set("response_type", "token")
	require.Equal(t, http.StatusFound, send(svc, http.MethodGet, "", browser).Code)

	unknown := send(&fakeAuthorizeSvc{resolveErr: ErrAuthorizeRedirectUnregistered}, http.MethodPost, "deny", browser)
	require.Equal(t, http.StatusBadRequest, unknown.Code)
	require.NotContains(t, unknown.Body.String(), redirect, "an unregistered address is never offered")
}
