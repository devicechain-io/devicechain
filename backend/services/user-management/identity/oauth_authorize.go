// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/iam"
	"gorm.io/gorm"
)

// AuthorizeParams is the parsed OAuth 2.1 authorization request (RFC 6749 §4.1.1 +
// RFC 7636). Only the authorization-code + PKCE parameters this AS supports are
// modeled; anything else is ignored.
type AuthorizeParams struct {
	ResponseType        string
	ClientID            string
	RedirectURI         string
	Scope               string
	State               string
	Nonce               string `json:",omitempty"`
	CodeChallenge       string
	CodeChallengeMethod string
	Resource            string // RFC 8707 resource indicator (optional) → aud
	// ResourceCount is how many NON-empty `resource` values the request carried. Resource keeps
	// the first one only, so without the count a second one would be dropped silently. An empty
	// `resource=` is an absent one: the form posts it back even when there is none.
	ResourceCount int
}

// resourceCount is ResourceCount, tolerating a record parked before the field existed (a
// resource with no count is one resource).
func (p AuthorizeParams) resourceCount() int {
	if p.ResourceCount == 0 && p.Resource != "" {
		return 1
	}
	return p.ResourceCount
}

// ParseAuthorizeParams reads the authorize parameters from a query/form value set.
func ParseAuthorizeParams(v url.Values) AuthorizeParams {
	var nonce string
	if strings.TrimSpace(v.Get("scope")) == openIDScope && len(v["nonce"]) == 1 && len(v["scope"]) == 1 {
		nonce = v.Get("nonce")
	}
	return AuthorizeParams{
		ResponseType:        v.Get("response_type"),
		ClientID:            v.Get("client_id"),
		RedirectURI:         v.Get("redirect_uri"),
		Scope:               v.Get("scope"),
		State:               v.Get("state"),
		Nonce:               nonce,
		CodeChallenge:       v.Get("code_challenge"),
		CodeChallengeMethod: v.Get("code_challenge_method"),
		Resource:            v.Get("resource"),
		ResourceCount:       nonEmptyCount(v["resource"]),
	}
}

// Authorization-request errors. The two client-identity errors (unknown/disabled
// client, unregistered redirect_uri) are special: because the redirect_uri is not
// yet trusted, the endpoint must render an error page rather than redirect
// (RFC 6749 §4.1.2.1). Every other error is reported by redirecting back to the
// (validated) redirect_uri with an error code.
var (
	// ErrAuthorizeClientUnknown means the client_id is unregistered or disabled.
	ErrAuthorizeClientUnknown = errors.New("unknown or disabled client")
	// ErrAuthorizeRedirectUnregistered means the redirect_uri does not match any of
	// the client's registered URIs.
	ErrAuthorizeRedirectUnregistered = errors.New("redirect_uri is not registered for this client")
)

// authorizeRedirectError carries an RFC 6749 §4.1.2.1 error code the endpoint
// appends to the redirect_uri (only reached once the redirect_uri is trusted).
type authorizeRedirectError struct {
	Code string // e.g. "invalid_request", "invalid_scope", "unsupported_response_type"
	Desc string
}

func (e *authorizeRedirectError) Error() string { return e.Code + ": " + e.Desc }

// ResolveAuthorizeClient looks up the client and verifies the redirect_uri is one
// it registered — the two checks that must pass before any error can be safely sent
// to the redirect_uri. It is deliberately separate from the request-parameter
// validation (which redirects its errors). Returns ErrAuthorizeClientUnknown or
// ErrAuthorizeRedirectUnregistered for the render-an-error-page cases.
func (m *Manager) ResolveAuthorizeClient(ctx context.Context, clientID, redirectURI string) (*iam.OAuthClient, error) {
	client, err := m.iam.OAuthClientByClientId(ctx, clientID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAuthorizeClientUnknown
		}
		return nil, err
	}
	if !client.Enabled {
		return nil, ErrAuthorizeClientUnknown
	}
	if !redirectURIRegistered(client.RedirectURIs, redirectURI) {
		return nil, ErrAuthorizeRedirectUnregistered
	}
	return client, nil
}

// ValidateAuthorizeRequest checks the request parameters against the resolved
// client, AFTER ResolveAuthorizeClient has trusted the redirect_uri. Its errors are
// *authorizeRedirectError (reported by redirecting back). It enforces
// response_type=code, a PKCE S256 challenge (PKCE is mandatory — public clients),
// and that every requested scope is both a scope the AS grants and one the client
// is registered for.
func ValidateAuthorizeRequest(client *iam.OAuthClient, p AuthorizeParams, rp *resourcePolicy) (ResourceCheck, error) {
	return validateAuthorizeRequest(client, p, rp, false)
}

// validateAuthorizeRequest is ValidateAuthorizeRequest for an instance whose agent-actuation flag
// is actuation: with it on, the act:* scopes are supported too. Whether THIS tenant and THIS client
// may receive them is decided once the tenant is chosen (IssueAuthorizationCode).
func validateAuthorizeRequest(client *iam.OAuthClient, p AuthorizeParams, rp *resourcePolicy, actuation bool) (ResourceCheck, error) {
	if err := validateCodeRequest(p); err != nil {
		return ResourceCheck{}, err
	}
	// Guard on the parsed token count, not the raw string, so a whitespace-only
	// scope ("   ") is rejected here rather than passing to a code that can't be
	// redeemed (its scope resolves to empty at the token endpoint).
	if len(auth.ParseScope(p.Scope)) == 0 {
		return ResourceCheck{}, &authorizeRedirectError{"invalid_scope", "scope is required"}
	}
	if !auth.ScopeSupportedFor(p.Scope, actuation) {
		return ResourceCheck{}, &authorizeRedirectError{"invalid_scope", "requested scope is not supported"}
	}
	if !scopesRegistered(client.Scopes, p.Scope) {
		return ResourceCheck{}, &authorizeRedirectError{"invalid_scope", "requested scope is not registered for this client"}
	}
	// The resource rule (RFC 8707), last: the other checks are about the request being
	// well-formed for this client, this one is about what the instance will bind a token to.
	rc := checkAuthorizeResource(p, rp)
	if err := rc.authorizeError(); err != nil {
		return rc, err
	}
	return rc, nil
}

func validateCodeRequest(p AuthorizeParams) error {
	if p.ResponseType != "code" {
		return &authorizeRedirectError{"unsupported_response_type", "only response_type=code is supported"}
	}
	if p.CodeChallenge == "" {
		return &authorizeRedirectError{"invalid_request", "code_challenge is required (PKCE is mandatory)"}
	}
	// An absent method defaults to "plain" in RFC 7636, which we do not support, so
	// require S256 explicitly.
	if p.CodeChallengeMethod != "S256" {
		return &authorizeRedirectError{"invalid_request", "code_challenge_method must be S256"}
	}
	return nil
}

// checkAuthorizeResource is the ONE resource check of the authorization endpoint. The request
// validation (every step, and the SSO resume) and the mint-time re-assert in
// IssueAuthorizationCode both run it, so the mint covers multiplicity and syntax as well as
// membership: a caller that reordered the steps cannot get a code for a resource the request
// check would have refused.
func checkAuthorizeResource(p AuthorizeParams, rp *resourcePolicy) ResourceCheck {
	if p.Resource == "" && p.ResourceCount == 1 {
		// `resource=&resource=X`: Resource keeps the first value only, which is empty, so the
		// hidden field would drop X and a token would be minted with no audience while the request
		// plainly asked for one. An ambiguous shape is not "absent": it is judged malformed
		// (refused in enforce, counted and served as before in observe, where the token is
		// audience-less exactly as it was).
		rc := ResourceCheck{Checked: true, Class: auth.ResMalformed, Desc: "an empty resource must not precede another"}
		rc.Verdict = rp.verdictFor(rc.Class)
		return rc
	}
	return rp.check(p.Resource, p.resourceCount())
}

// authorizeError is the redirectable invalid_target (RFC 8707 section 2) for a refusal, or nil.
func (c ResourceCheck) authorizeError() error {
	if !c.Refused() {
		return nil
	}
	return &authorizeRedirectError{"invalid_target", c.Desc}
}

// ValidateAuthorize is ValidateAuthorizeRequest over this instance's resource allowlist.
func (m *Manager) ValidateAuthorize(client *iam.OAuthClient, p AuthorizeParams) (ResourceCheck, error) {
	if m.providerOnly {
		return ResourceCheck{}, errInstanceOnly
	}
	return validateAuthorizeRequest(client, p, m.resourcePolicy(), m.agentActuation)
}

// RecordAuthorizeResource counts one authorization request's resource decision. The caller
// has resolved the client and its redirect URI, so client is a registered one; the SENDER is not
// authenticated (the entry request is pre-login and those values are public), so this is a
// request-volume signal and its warning says sender_authenticated=false. No tenant is known yet.
func (m *Manager) RecordAuthorizeResource(client *iam.OAuthClient, rc ResourceCheck) {
	m.resourcePolicy().recordAs(GrantAuthorizationCode, client.ClientId, "", false, rc)
}

// authorizeTenantListMax is the most tenants the consent page lists for an unrestricted
// superuser; above it the page offers only the Tenant ID field.
const authorizeTenantListMax = 100

// AuthorizeSuperuserTenants lists live tenants for an unrestricted break-glass sign-in.
// A password set by invitation keeps the membership roster already projected at sign-in.
func (m *Manager) AuthorizeSuperuserTenants(ctx context.Context, identityToken string) (choices []MembershipInfo, unrestricted bool, err error) {
	if m.providerOnly {
		return nil, false, errInstanceOnly
	}
	subject, err := m.IdentitySubject(identityToken)
	if err != nil {
		return nil, false, err
	}
	rec, err := m.loadSession(subject.SessionID, subject.Email)
	if err != nil {
		return nil, false, err
	}
	err = m.iam.ReadSnapshot(ctx, func(ctx context.Context) error {
		id, err := m.identityAtSessionEpoch(ctx, subject.Email, subject.SessionEpoch)
		if err != nil {
			return err
		}
		if !isSuperuser(id) {
			return errTenantAccessDenied
		}
		if rec.Method == SessionMethodSso {
			conn, err := m.admitSsoSession(ctx, rec, id)
			if err != nil {
				return err
			}
			if conn.Kind != iam.IdpKindInstance {
				return errTenantAccessDenied
			}
		} else if id.PasswordFromInvitation {
			return nil
		}
		tenants, err := m.iam.LiveTenantChoices(ctx, authorizeTenantListMax+1)
		if err != nil {
			return err
		}
		unrestricted = true
		if len(tenants) > authorizeTenantListMax {
			// Too many to choose from on a page: the Tenant ID field stays, the list does not.
			return nil
		}
		for i := range tenants {
			tenant := &tenants[i]
			info := MembershipInfo{Tenant: tenant.Token}
			info.setTenantChoice(tenant, nil, true)
			if info.canChooseTenant() {
				choices = append(choices, info)
			}
		}
		return nil
	})
	return choices, unrestricted, err
}

// IssueAuthorizationCode mints a one-time authorization code for an authenticated,
// consenting user who selected tenant. It verifies the subject's identity token
// still belongs to its current session and that the user may act in the tenant (a
// code is never issued for a tenant the subject cannot access — that would only
// fail later at redemption), then stores the code binding, session epoch included,
// for the token endpoint to redeem. The resource indicator (RFC 8707), if present,
// becomes the token audience.
//
// An ended session (a password reset, disable or delete since the identity token
// was minted) returns ErrInvalidToken, so the consent step can tell the user their
// sign-in expired rather than report a denial to the client.
func (m *Manager) IssueAuthorizationCode(ctx context.Context, client *iam.OAuthClient, p AuthorizeParams, subject IdentitySubject, tenant string) (string, error) {
	if m.providerOnly {
		return "", errInstanceOnly
	}
	// Belt-and-suspenders: re-assert the redirect_uri belongs to this resolved
	// client, so a code can never be minted for an unvalidated destination even if a
	// caller reordered the resolve/validate/issue steps. This is the single most
	// sensitive OAuth invariant, so it is enforced at the mint point, not only in
	// the (separate) resolve step.
	if client == nil || !redirectURIRegistered(client.RedirectURIs, p.RedirectURI) {
		return "", ErrAuthorizeRedirectUnregistered
	}
	// Likewise the resource: the same check the request went through, run again at the mint so
	// no code is stored for a resource the authorization endpoint would have refused. It
	// records nothing; the entry request counted this flow once.
	if err := checkAuthorizeResource(p, m.resourcePolicy()).authorizeError(); err != nil {
		return "", err
	}
	id, err := m.assertTenantAccess(ctx, subject, tenant)
	if err != nil {
		return "", err
	}
	// The act:* admission, at the first point the tenant is known. It runs again at redemption and
	// at every refresh; this one only spares the person a consent that could never be redeemed.
	if oerr := m.admitActScopes(ctx, tenant, p.ClientID, p.Scope, isSuperuser(id), false); oerr != nil {
		if oerr.Code == "server_error" {
			return "", errors.New(oerr.Desc)
		}
		return "", &authorizeRedirectError{"invalid_scope", oerr.Desc}
	}
	code, err := newAuthorizationCode()
	if err != nil {
		return "", err
	}
	rec := AuthorizationCode{
		ClientId:      p.ClientID,
		RedirectURI:   p.RedirectURI,
		CodeChallenge: p.CodeChallenge,
		Email:         id.Email,
		SessionEpoch:  auth.SessionEpoch(id.SessionEpoch),
		SessionID:     subject.SessionID,
		Tenant:        tenant,
		Scope:         p.Scope,
	}
	if p.Resource != "" {
		rec.Audience = []string{p.Resource}
	}
	if err := m.SaveAuthorizationCode(code, rec); err != nil {
		return "", err
	}
	return code, nil
}

// assertTenantAccess confirms the subject's session is current and the identity
// may act in tenant — an enabled member, or a superuser (who may break glass into
// any tenant). Mirrors the SelectTenant gate so the authorize step never issues a
// code the token step would reject. It returns the resolved identity, whose epoch
// the code records.
func (m *Manager) assertTenantAccess(ctx context.Context, subject IdentitySubject, tenant string) (*iam.Identity, error) {
	// Grammar-check the tenant before any branch (mirrors SelectTenant): the
	// superuser branch below does no DB lookup, so without this a superuser + a
	// malformed tenant would yield an issued-but-unredeemable code (the token step
	// rejects a malformed tenant), breaking the "never issue a code the token step
	// rejects" invariant.
	if err := core.ValidateToken(tenant); err != nil {
		return nil, errTenantAccessDenied
	}
	id, err := m.sessionIdentity(ctx, subject.Email, subject.SessionEpoch, subject.SessionID)
	if err != nil {
		if errors.Is(err, errSessionEnded) {
			return nil, sessionRefusal(err)
		}
		return nil, err
	}
	su := isSuperuser(id)
	// The sign-in's own terms (see admitTenant): the authorize step is a grant point like the
	// others, so a single sign-on session cannot consent its way into a tenant it may not
	// enter, and a deleted or disabled connection ends it here too.
	if _, err := m.admitTenant(ctx, subject.SessionID, id, tenant, su); err != nil {
		if errors.Is(err, errSessionEnded) {
			return nil, ErrInvalidToken
		}
		return nil, err
	}
	if su {
		return id, nil
	}
	mem := findMembership(id.Memberships, tenant)
	if mem == nil || !mem.Enabled {
		return nil, errTenantAccessDenied
	}
	return id, nil
}

// newAuthorizationCode returns a 256-bit cryptographically random, URL-safe code.
func newAuthorizationCode() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generating authorization code: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// redirectURIRegistered reports whether requested matches one of the client's
// registered redirect URIs under the OAuth 2.1 matching rules.
func redirectURIRegistered(registered []string, requested string) bool {
	for _, r := range registered {
		if redirectURIMatches(r, requested) {
			return true
		}
	}
	return false
}

// redirectURIMatches applies OAuth 2.1 redirect-URI matching: exact string match,
// EXCEPT that for a loopback registration (RFC 8252 §7.3) the port may vary — a
// native app receives the redirect on an ephemeral loopback port it cannot fix at
// registration time. For the loopback case the scheme, host, path, and query must
// still match exactly; only the port is free. Everything else is byte-exact (no
// wildcards, no subpath), so an attacker cannot register a prefix and redirect
// elsewhere.
func redirectURIMatches(registered, requested string) bool {
	if registered == requested {
		return true
	}
	ru, err1 := url.Parse(registered)
	qu, err2 := url.Parse(requested)
	if err1 != nil || err2 != nil {
		return false
	}
	// Reject userinfo and fragments on either side (the registration validator
	// already forbids both, so this closes the request-vs-registration asymmetry):
	// userinfo can obscure the true host, and a fragment must never ride a redirect
	// URI. url.Parse peels a fragment into Fragment (and a bare "#" leaves it empty),
	// so also check the raw string.
	if ru.User != nil || qu.User != nil {
		return false
	}
	if ru.Fragment != "" || qu.Fragment != "" || strings.Contains(registered, "#") || strings.Contains(requested, "#") {
		return false
	}
	// The port-free exception applies only when BOTH sides are loopback, so a
	// non-loopback registration can never be matched by varying a port.
	if !isLoopbackHost(ru.Hostname()) || !isLoopbackHost(qu.Hostname()) {
		return false
	}
	// Normalize an empty path to "/" so a client registered as "http://127.0.0.1"
	// matches a requested "http://127.0.0.1:5000/" (a common native-app shape) —
	// both denote the root. Everything else stays byte-exact.
	return ru.Scheme == qu.Scheme &&
		ru.Hostname() == qu.Hostname() &&
		normalizePath(ru.Path) == normalizePath(qu.Path) &&
		ru.RawQuery == qu.RawQuery
}

// normalizePath treats an empty path as the root "/".
func normalizePath(p string) string {
	if p == "" {
		return "/"
	}
	return p
}

// isLoopbackHost matches the loopback host set ValidateRedirectURI permits for http.
func isLoopbackHost(host string) bool {
	return host == "127.0.0.1" || host == "::1" || host == "localhost"
}

// scopesRegistered reports whether every scope in requested (space-delimited) is in
// the client's registered scope set.
func scopesRegistered(registered []string, requested string) bool {
	set := make(map[string]struct{}, len(registered))
	for _, s := range registered {
		set[s] = struct{}{}
	}
	for _, s := range auth.ParseScope(requested) {
		if _, ok := set[s]; !ok {
			return false
		}
	}
	return true
}
