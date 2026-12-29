// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-user-management/iam"
)

// maxAuthorizeBodyBytes caps the authorize POST body (a small set of form fields).
const maxAuthorizeBodyBytes = 1 << 16

// AuthorizeService is the set of Manager operations the authorize HTTP handler
// drives (ADR-047). Modeling it as an interface keeps the handler's control flow —
// especially the resolve-before-anything ordering that protects the redirect_uri —
// unit-testable with a fake.
type AuthorizeService interface {
	// ResolveAuthorizeClient verifies the client + redirect_uri (the checks that must
	// pass before any error may be redirected). Returns ErrAuthorizeClientUnknown /
	// ErrAuthorizeRedirectUnregistered for the render-error-page cases.
	ResolveAuthorizeClient(ctx context.Context, clientID, redirectURI string) (*iam.OAuthClient, error)
	// Login authenticates an email/password and returns the identity token +
	// memberships (no tenant chosen yet).
	Login(ctx context.Context, email, password string) (*IdentityAuth, error)
	// VerifyMfa completes a Login that answered with an *MfaChallengeError: the challenge it
	// carried plus a TOTP or recovery code. source is the caller's address, for the limiter.
	VerifyMfa(ctx context.Context, challenge, code, source string) (*IdentityAuth, error)
	// IdentitySubject validates the identity token carried across steps → the subject
	// (email + session epoch) it names.
	IdentitySubject(identityToken string) (IdentitySubject, error)
	AuthorizeSuperuserTenants(ctx context.Context, identityToken string) ([]MembershipInfo, bool, error)
	// ValidateAuthorize checks the request parameters against the resolved client, resource rule
	// included (ValidateAuthorizeRequest over the instance's allowlist). The ResourceCheck is the
	// resource outcome, zero when the request failed an earlier check.
	ValidateAuthorize(client *iam.OAuthClient, p AuthorizeParams) (ResourceCheck, error)
	// RecordAuthorizeResource counts the resource decision of an authorization request that came
	// from a registered client to a registered redirect URI. The handler calls it on the ENTRY
	// request only (see AuthorizeHandler), so a flow is counted once.
	RecordAuthorizeResource(client *iam.OAuthClient, rc ResourceCheck)
	// IssueAuthorizationCode mints the one-time code for the consenting user. It
	// returns ErrInvalidToken when the subject's session has ended since the identity
	// token was minted.
	IssueAuthorizationCode(ctx context.Context, client *iam.OAuthClient, p AuthorizeParams, subject IdentitySubject, tenant string) (string, error)
	// SsoReady reports whether the page may offer single sign-on at all.
	SsoReady() bool
	// BeginAuthorizeSso parks the (already resolved and validated) request server-side and
	// returns where to send the browser. (nil, nil) means no connection serves the address.
	BeginAuthorizeSso(ctx context.Context, email string, p AuthorizeParams, source string) (*AuthorizeSsoBegin, error)
	// ResumeAuthorizeSso redeems the resume code the callback produced, with the beginning
	// browser's secret, and returns the re-resolved request and the new sign-in.
	ResumeAuthorizeSso(ctx context.Context, code, browserSecret string) (*AuthorizeResume, error)
}

// AuthorizeHandler builds the OAuth 2.1 authorization endpoint (ADR-047 / RFC 6749
// §4.1.1). It is a browser-facing, server-rendered flow (no JS): GET
// shows the login form; the login POST authenticates and shows the tenant-select +
// consent form; the consent POST issues a code and sends the browser back to
// the client. Provider login uses a one-time browser-bound continuation instead of
// exposing a bearer. On instances, state is carried statelessly in hidden form fields — including a
// short-lived identity token as the proof of authentication across the two POSTs —
// so no server-side session is needed. Every request re-resolves the client and
// re-validates the parameters, so tampering a hidden field cannot bypass a check.
func AuthorizeHandler(svc AuthorizeService) http.Handler {
	return BoundRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			w.Header().Set("Allow", "GET, POST")
			renderAuthorizeError(w, http.StatusMethodNotAllowed, "Method not allowed", "Use GET or POST.")
			return
		}

		values, err := authorizeValues(w, r)
		if err != nil {
			renderAuthorizeError(w, http.StatusBadRequest, "Invalid request", "The request could not be parsed.")
			return
		}

		if op, ok := svc.(*providerIssuer); ok && !op.acceptStep(r, values) {
			renderAuthorizeError(w, http.StatusBadRequest, "Invalid request", "Start sign-in again.")
			return
		}

		// The way back from a single sign-on carries NO request parameters: the pending
		// request is read from the server's record, so none of it is trusted from here.
		if values.Has(authorizeResumeParam) || values.Has("error") {
			handleAuthorizeSsoReturn(w, r, svc, values)
			return
		}
		p := ParseAuthorizeParams(values)

		// 1. Resolve the client + redirect_uri FIRST. Until this succeeds the
		// redirect_uri is untrusted, so any failure renders an error page and never
		// redirects (RFC 6749 §4.1.2.1). Treat every non-nil error this way (a bare DB
		// error is not a redirectable condition either).
		client, err := svc.ResolveAuthorizeClient(r.Context(), p.ClientID, p.RedirectURI)
		if err != nil {
			renderAuthorizeError(w, http.StatusBadRequest, "Invalid request",
				"The client or redirect URI is not recognized. Do not proceed.")
			return
		}

		// 2. Validate the request parameters. Now that the redirect_uri is trusted,
		// these errors are reported by redirecting back with an error code.
		rc, verr := svc.ValidateAuthorize(client, p)
		// The resource decision is counted ONCE per flow, on the ENTRY request (no step): it is
		// the only request that carries the client's raw parameters, so it is the only place a
		// second `resource=` is still visible. Every later POST re-posts the one value the hidden
		// field kept, and the SSO resume runs from a parked copy; counting there would count the
		// same flow again, and a `multiple` as its single survivor.
		if rc.Checked && values.Get("step") == "" {
			svc.RecordAuthorizeResource(client, rc)
		}
		if verr != nil {
			if re, ok := verr.(*authorizeRedirectError); ok {
				redirectAuthorizeError(w, r, svc, p.RedirectURI, re.Code, re.Desc, p.State)
				return
			}
			renderAuthorizeError(w, http.StatusBadRequest, "Invalid request", "The request is invalid.")
			return
		}

		// 3. Drive the step. GET (or a POST with no step) shows the login form.
		switch values.Get("step") {
		case "login":
			handleAuthorizeLogin(w, r, svc, client, p)
		case "consent":
			handleAuthorizeConsent(w, r, svc, client, p)
		case "mfa":
			handleAuthorizeMfa(w, r, svc, client, p)
		case "sso":
			handleAuthorizeSsoBegin(w, r, svc, p)
		default:
			renderAuthorizeLogin(w, p, "", svc.SsoReady())
		}
	}), maxAuthorizeBodyBytes)
}

// handleAuthorizeSsoBegin parks the validated request server-side and sends the browser to
// the provider, with a cookie that binds this browser to the way back. A POST only, and a
// request a browser itself marks cross-site is refused: nothing here is secret, but a page
// elsewhere should not be able to start a sign-in in this browser.
func handleAuthorizeSsoBegin(w http.ResponseWriter, r *http.Request, svc AuthorizeService, p AuthorizeParams) {
	if r.Method != http.MethodPost || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		renderAuthorizeError(w, http.StatusBadRequest, "Invalid request", "The request could not be processed.")
		return
	}
	begin, err := svc.BeginAuthorizeSso(r.Context(), r.PostFormValue("email"), p, gqlcore.RequestSourceAddr(r))
	switch {
	case errors.Is(err, ErrSsoRateLimited):
		renderAuthorizeLogin(w, p, "Too many attempts. Try again shortly.", svc.SsoReady())
		return
	case err != nil || begin == nil:
		// One answer for "no connection serves that address", "it cannot be used" and a
		// malformed address, so the page does not say which.
		renderAuthorizeLogin(w, p, "Single sign-on is not available for that address.", svc.SsoReady())
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: AuthorizeBrowserCookie, Value: begin.BrowserSecret, Path: begin.CookiePath,
		MaxAge: int(SsoStateTTL / time.Second), HttpOnly: true, Secure: begin.Secure, SameSite: http.SameSiteLaxMode,
	})
	// The destination is the provider's authorization endpoint from the approved snapshot of
	// a connection a superuser enabled; nothing in the request chooses it.
	//
	// It is a page that moves the browser on, not a 302: this page's CSP pins form-action to
	// itself, and a browser applies that to the redirects that follow a form submission, so a
	// 302 to the provider would be blocked.
	renderAuthorizeGo(w, "Redirecting to your identity provider", "continue to sign in", begin.AuthorizationURL)
}

// handleAuthorizeSsoReturn is the page the callback sends the browser back to: either a
// resume code (render consent for the request the server parked) or a coarse error class.
// Any other parameter alongside either is refused, whatever it says.
func handleAuthorizeSsoReturn(w http.ResponseWriter, r *http.Request, svc AuthorizeService, values url.Values) {
	setNoReferrer(w)
	if r.Method != http.MethodGet || len(values) != 1 {
		renderAuthorizeError(w, http.StatusBadRequest, "Invalid request", "The request could not be processed.")
		return
	}
	if values.Has("error") {
		renderAuthorizeError(w, http.StatusForbidden, "Sign-in failed", ssoReturnMessage(values.Get("error")))
		return
	}
	var secret string
	if c, err := r.Cookie(AuthorizeBrowserCookie); err == nil {
		secret = c.Value
	}
	// The cookie is not cleared here: the path it was set for is the PUBLIC one (the ingress
	// strips a prefix this handler never sees), so a clear could miss it. It is worthless once
	// the resume code is consumed -- the record it matches is gone -- and expires on its own.
	res, err := svc.ResumeAuthorizeSso(r.Context(), values.Get(authorizeResumeParam), secret)
	switch {
	case err == nil:
		renderAuthorizeConsentFor(w, r, svc, res.Params, res.Client, res.Identity, res.Email)
	case errors.Is(err, ErrAuthorizeClientUnknown), errors.Is(err, ErrAuthorizeRedirectUnregistered):
		renderAuthorizeError(w, http.StatusBadRequest, "Invalid request",
			"The client or redirect URI is not recognized. Do not proceed.")
	case isInvalidTarget(err) && res != nil:
		// The resource is no longer served (the allowlist changed while the person was at their
		// provider). The redirect URI was re-resolved against the client, so it is trusted: tell
		// the client, as the authorization endpoint does, instead of a page the client never sees.
		// Only this error is redirected. Any other validation failure here means the PARKED record
		// no longer validates (it was tampered with, or the client's registration changed), which
		// stays the page it always was.
		var re *authorizeRedirectError
		_ = errors.As(err, &re)
		redirectAuthorizeError(w, r, svc, res.Params.RedirectURI, re.Code, re.Desc, res.Params.State)
	case errors.Is(err, ErrSsoCodeInvalid):
		renderAuthorizeError(w, http.StatusBadRequest, "Sign-in expired",
			"This sign-in link is not valid or has already been used. Start the authorization again.")
	default:
		renderAuthorizeError(w, http.StatusForbidden, "Sign-in failed",
			"The sign-in could not be completed. Start the authorization again.")
	}
}

func isInvalidTarget(err error) bool {
	var re *authorizeRedirectError
	return errors.As(err, &re) && re.Code == "invalid_target"
}

// ssoReturnMessage is the page text for the callback's coarse error classes.
func ssoReturnMessage(class string) string {
	switch class {
	case "link_required":
		return "Your single sign-on account is not linked to a DeviceChain identity. Ask an administrator to link it, then start the authorization again."
	case "idp_error":
		return "The identity provider could not complete the sign-in. Try again shortly."
	default:
		return "The sign-in was not accepted. Start the authorization again."
	}
}

// setNoReferrer keeps the page's address (which may carry a resume code) out of any Referer.
func setNoReferrer(w http.ResponseWriter) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
}

// handleAuthorizeLogin authenticates the login POST and renders the consent form on
// success, or re-renders the login form with an error on failure.
//
// The error names the two failures that are NOT about the password — a throttled
// attempt and an unavailable check — because reporting either as "invalid email or
// password" tells someone who typed the right password that it is wrong. Neither
// reveals anything about the account: a throttled attempt was never evaluated, and an
// unknown email is throttled on the same schedule as a real one.
func handleAuthorizeLogin(w http.ResponseWriter, r *http.Request, svc AuthorizeService, client *iam.OAuthClient, p AuthorizeParams) {
	ident, err := svc.Login(r.Context(), r.PostFormValue("email"), r.PostFormValue("password"))
	var challenge *MfaChallengeError
	if errors.As(err, &challenge) {
		// The password was right and the account has a second factor: ask for the code. The
		// challenge goes to the browser in the BODY of this page, never in an address.
		renderAuthorizeMfa(w, p, challenge.Challenge, "")
		return
	}
	if err != nil {
		renderAuthorizeLogin(w, p, authorizeLoginError(err), svc.SsoReady())
		return
	}
	renderPasswordConsent(w, r, svc, p, client, ident)
}

// authorizeLoginError is the message the authorize login form shows for a failed login.
func authorizeLoginError(err error) string {
	var throttled *credential.ThrottledError
	switch {
	case errors.As(err, &throttled):
		return "Too many attempts. Try again in " + throttled.RetryAfterText() + "."
	case errors.Is(err, credential.ErrUnavailable):
		return "Sign-in is temporarily unavailable. Try again shortly."
	case errors.Is(err, ErrMfaUnavailable):
		return "Sign-in is temporarily unavailable. Try again shortly."
	default:
		return "Invalid email or password."
	}
}

// handleAuthorizeMfa is the second step of a password sign-in for an account with a second factor:
// the person types the code, and the page completes the sign-in the challenge was earned for.
//
// A POST only, and never from a page elsewhere. The challenge is read from the form body (the
// page that asked for the code put it there) and is NEVER accepted from, or rendered into, an
// address: a GET of this step shows the ordinary sign-in form. What binds the step to the browser
// that did the password step is that secret itself -- 256 random bits that exist only in that
// page -- so a request forged from another site has nothing to send; the Sec-Fetch-Site check
// refuses the browser-marked cross-site ones before they spend an attempt.
func handleAuthorizeMfa(w http.ResponseWriter, r *http.Request, svc AuthorizeService, client *iam.OAuthClient, p AuthorizeParams) {
	if r.Method != http.MethodPost {
		renderAuthorizeLogin(w, p, "", svc.SsoReady())
		return
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		renderAuthorizeError(w, http.StatusBadRequest, "Invalid request", "The request could not be processed.")
		return
	}
	challenge := r.PostFormValue("challenge")
	ident, err := svc.VerifyMfa(r.Context(), challenge, r.PostFormValue("code"), gqlcore.RequestSourceAddr(r))
	switch {
	case err == nil:
		renderPasswordConsent(w, r, svc, p, client, ident)
	case errors.Is(err, ErrMfaInvalidCode):
		// The challenge survives a wrong code (it allows a few), so the same form is shown again.
		renderAuthorizeMfa(w, p, challenge, "That code is not valid. Check it and try again.")
	case errors.Is(err, ErrMfaRateLimited), errors.Is(err, credential.ErrRequestBudgetExhausted):
		renderAuthorizeMfa(w, p, challenge, "Too many attempts. Try again shortly.")
	case errors.Is(err, ErrMfaUnavailable), errors.Is(err, credential.ErrUnavailable):
		renderAuthorizeMfa(w, p, challenge, "The code could not be checked right now. Try again shortly.")
	case errors.Is(err, ErrMfaChallengeExpired):
		// Expired, spent, voided or out of attempts: the only answer that says start over.
		renderAuthorizeLogin(w, p, "Your sign-in expired. Sign in again.", svc.SsoReady())
	default:
		// Anything this page does not know (a mint that failed after the code was accepted, say) is
		// not evidence the challenge is gone, so it does not claim so: the same form, a plain
		// message. If the challenge was in fact spent, the next try says it expired.
		renderAuthorizeMfa(w, p, challenge, "The sign-in could not be completed right now. Try again shortly.")
	}
}

// handleAuthorizeConsent consumes the provider continuation or validates the
// instance identity token before issuing a code. A denial returns access_denied.
func handleAuthorizeConsent(w http.ResponseWriter, r *http.Request, svc AuthorizeService, client *iam.OAuthClient, p AuthorizeParams) {
	var subject IdentitySubject
	var err error
	op, provider := svc.(*providerIssuer)
	if provider {
		subject, err = op.consumeConsent(r, p)
	} else if r.PostFormValue("action") == "allow" {
		subject, err = svc.IdentitySubject(r.PostFormValue("identity_token"))
	}
	if provider && err != nil && !errors.Is(err, ErrInvalidToken) {
		renderSignInUnavailable(w)
		return
	}
	if r.PostFormValue("action") != "allow" {
		redirectAuthorizeError(w, r, svc, p.RedirectURI, "access_denied", "the user denied the request", p.State)
		return
	}
	if err != nil {
		renderAuthorizeError(w, http.StatusBadRequest, "Session expired",
			"Your sign-in session expired. Start the authorization again.")
		return
	}
	tenant := r.PostFormValue("tenant")
	if override := r.PostFormValue("tenant_override"); !provider && override != "" {
		tenant = override
	}
	code, err := svc.IssueAuthorizationCode(r.Context(), client, p, subject, tenant)
	var rerr *authorizeRedirectError
	if errors.As(err, &rerr) {
		// The mint-time re-assert refused the request (the resource): the client is told why.
		redirectAuthorizeError(w, r, svc, p.RedirectURI, rerr.Code, rerr.Desc, p.State)
		return
	}
	if errors.Is(err, ErrInvalidToken) {
		// The sign-in this consent rides has been ended since (a password reset,
		// disable or delete). That is the user's session, not a decision about the
		// client, so it gets the same page as an expired token — not an access_denied
		// the client would read as the user refusing.
		renderAuthorizeError(w, http.StatusBadRequest, "Session expired",
			"Your sign-in session expired. Start the authorization again.")
		return
	}
	if errors.Is(err, errMfaEnrollmentRequired) {
		// The tenant requires a second factor and this identity has none. That is something the
		// person can fix, not the client being refused, so it is a page that says how.
		renderAuthorizeError(w, http.StatusForbidden, "Two-factor authentication required",
			"This tenant requires two-factor authentication. Set up two-factor authentication in the console first, then start the authorization again.")
		return
	}
	if errors.Is(err, errMfaRequired) {
		renderAuthorizeError(w, http.StatusForbidden, "Two-factor authentication required",
			"This tenant requires a second factor for this sign-in. Start the authorization again and enter your code.")
		return
	}
	if provider && err != nil && !errors.Is(err, ErrAuthorizeClientUnknown) {
		// No tenant is involved here, so what is left is a store or key that did not answer.
		redirectAuthorizeError(w, r, svc, p.RedirectURI, "server_error", "sign-in is temporarily unavailable", p.State)
		return
	}
	if err != nil {
		// Most commonly the subject can't act in the selected tenant; report it as a
		// denial on the (trusted) redirect_uri rather than leaking the reason.
		redirectAuthorizeError(w, r, svc, p.RedirectURI, "access_denied", "the grant could not be issued", p.State)
		return
	}
	redirectAuthorizeCode(w, r, svc, p.RedirectURI, code, p.State)
}

// authorizeValues returns the request parameters: the query string for GET, the
// parsed (size-capped) form body for POST.
func authorizeValues(w http.ResponseWriter, r *http.Request) (url.Values, error) {
	if r.Method == http.MethodGet {
		return r.URL.Query(), nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthorizeBodyBytes)
	if err := r.ParseForm(); err != nil {
		return nil, err
	}
	return r.PostForm, nil
}

// redirectAuthorizeCode sends the caller to the (already validated) redirect_uri with
// the authorization code + state (RFC 6749 §4.1.2).
//
// Both redirect helpers are reachable ONLY from step 3 of AuthorizeHandler, i.e.
// only after step 1 resolved the client and proved this redirect_uri is a member of
// that client's registered allowlist — an exact string match, with the RFC 8252
// §7.3 loopback-port exception applied only when both sides are loopback, and with
// userinfo and fragments refused on both sides. A failure there renders an error
// page and never redirects. IssueAuthorizationCode re-asserts membership at the
// mint point.
//
// Static analysis flags this as an open redirect (go/unvalidated-url-redirection)
// and cannot be made to see otherwise: the sanitizer is a database-backed allowlist
// lookup behind the AuthorizeService interface, which taint tracking will not model.
// The alerts are dismissed against this comment. What actually holds the property is
// TestRedirectURIMatches — 20 hostile inputs (lookalike host, userinfo, fragment,
// added subpath, scheme/port/query variance) — plus the handler test asserting an
// empty Location for an unresolved client. Both fail if the matcher is forced to
// return true, so they are load-bearing rather than decorative. If you weaken
// redirectURIMatches, this endpoint becomes the classic code-stealing open redirect.
func redirectAuthorizeCode(w http.ResponseWriter, r *http.Request, svc AuthorizeService, redirectURI, code, state string) {
	returnToClient(w, r, svc, buildRedirect(redirectURI, map[string]string{"code": code, "state": state}))
}

// redirectAuthorizeError sends the caller to the (already validated) redirect_uri with
// an error code + state (RFC 6749 §4.1.2.1).
func redirectAuthorizeError(w http.ResponseWriter, r *http.Request, svc AuthorizeService, redirectURI, code, desc, state string) {
	returnToClient(w, r, svc, buildRedirect(redirectURI, map[string]string{
		"error": code, "error_description": desc, "state": state,
	}))
}

// returnToClient sends the caller on to target, a validated redirect_uri with its answer.
//
// A browser that submitted one of these forms gets a page that moves it on: form-action 'self'
// also covers the redirects that follow a form submission, in Chromium the ones the client's own
// callback makes as well, so a 302 leaves the person on the consent page. Everything else gets the
// 302: a GET is not a form submission, and a client that drives the forms without a browser (it
// does not ask for text/html) reads the Location. So does the provider realm, whose consent page
// names its one callback in form-action.
func returnToClient(w http.ResponseWriter, r *http.Request, svc AuthorizeService, target string) {
	_, provider := svc.(*providerIssuer)
	if !provider && r.Method == http.MethodPost && strings.Contains(r.Header.Get("Accept"), "text/html") {
		renderAuthorizeGo(w, "Returning to the application", "continue to the application", target)
		return
	}
	authorizeRedirectHeaders(w)
	http.Redirect(w, r, target, http.StatusFound)
}

// renderAuthorizeGo is a page that moves the browser on to target. A meta refresh (and a link, for
// a browser that ignores it) is navigation, not a form submission, so form-action does not apply.
func renderAuthorizeGo(w http.ResponseWriter, title, link, target string) {
	authorizePageHeaders(w)
	_ = authorizeGoTmpl.Execute(w, map[string]string{
		"Title": title, "Link": link, "Refresh": "0;url=" + target, "URL": target,
	})
}

// authorizeRedirectHeaders keeps the address, which carries the code or the request's state,
// out of caches and of any Referer.
func authorizeRedirectHeaders(w http.ResponseWriter) {
	setNoReferrer(w)
	w.Header().Set("Pragma", "no-cache")
}

// buildRedirect appends the given (non-empty) params to a redirect URI, preserving
// any query already registered on it.
func buildRedirect(redirectURI string, params map[string]string) string {
	u, err := url.Parse(redirectURI)
	if err != nil {
		// redirectURI was validated upstream; on the impossible parse failure fall
		// back to the raw string so we never redirect somewhere unexpected.
		return redirectURI
	}
	q := u.Query()
	for k, v := range params {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// --- server-rendered pages (html/template auto-escapes every reflected value) ---

type authorizeFormData struct {
	Params AuthorizeParams
	Error  string
	// Sso is whether to offer "Continue with SSO".
	Sso bool
}

type authorizeMfaData struct {
	Params AuthorizeParams
	// Challenge is the handle verifyMfa takes, carried in a hidden field of this page's form.
	Challenge string
	Error     string
}

type authorizeConsentData struct {
	Params     AuthorizeParams
	ClientName string
	// SignedInAs is shown for a single sign-on, where nobody typed the address.
	SignedInAs    string
	IdentityToken string
	Continuation  string
	Memberships   []MembershipInfo
	AllowTenantID bool
	// Scopes carries a sentence per requested scope, not the raw token. See
	// auth.ScopeDescription: asking a person to approve the word "location" is asking
	// them to approve a category rather than a consequence.
	Scopes []scopeConsent
}

// scopeConsent is one line of the consent screen: the scope's token, for the reader who
// knows what it means, and the sentence for the reader who does not.
type scopeConsent struct {
	Name        string
	Description string
}

// consentScopes renders each requested scope for display.
func consentScopes(scope string) []scopeConsent {
	members := auth.ParseScope(scope)
	out := make([]scopeConsent, 0, len(members))
	for _, s := range members {
		out = append(out, scopeConsent{Name: s, Description: auth.ScopeDescription(s)})
	}
	return out
}

// authorizePageHeaders sets the security headers every authorize page needs. The
// consent page embeds a live identity-tier token (and the flow reflects an
// authorization code), so the pages MUST NOT be cached anywhere (no-store) — the
// same rule the token endpoint follows. Framing is denied (clickjacking on a login
// page is the textbook UI-redress target) and a tight CSP limits the blast radius
// of any future injection (the pages are fully self-contained: inline style, form
// posts to self, no scripts or external assets).
func authorizePageHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
}

func authorizeFormHeaders(w http.ResponseWriter, p AuthorizeParams) {
	authorizePageHeaders(w)
	if p.Nonce != "" {
		// Preserve Origin for same-origin provider form POSTs. Never send
		// the authorization URL to the external callback.
		w.Header().Set("Referrer-Policy", "same-origin")
	}
}

func renderAuthorizeLogin(w http.ResponseWriter, p AuthorizeParams, errMsg string, sso bool) {
	authorizeFormHeaders(w, p)
	_ = authorizeLoginTmpl.Execute(w, authorizeFormData{Params: p, Error: errMsg, Sso: sso && p.Nonce == ""})
}

func renderAuthorizeMfa(w http.ResponseWriter, p AuthorizeParams, challenge, errMsg string) {
	authorizeFormHeaders(w, p)
	_ = authorizeMfaTmpl.Execute(w, authorizeMfaData{Params: p, Challenge: challenge, Error: errMsg})
}

func renderAuthorizeConsentFor(w http.ResponseWriter, r *http.Request, svc AuthorizeService, p AuthorizeParams, client *iam.OAuthClient, ident *IdentityAuth, signedInAs string) {
	name := client.ClientId
	if client.Name.Valid && client.Name.String != "" {
		name = client.Name.String
	}
	offered := make([]MembershipInfo, 0, len(ident.Memberships))
	for _, m := range ident.Memberships {
		// A superuser keeps the choice of a tenant they hold a membership in even when it is
		// disabled or being deleted (break-glass, by ID; its name is not shown).
		if m.canChooseTenant() || (ident.Superuser && !m.SsoRequired && core.ValidateToken(m.Tenant) == nil) {
			offered = append(offered, m)
		}
	}
	var allowTenantID bool
	if ident.Superuser {
		choices, unrestricted, err := svc.AuthorizeSuperuserTenants(r.Context(), ident.IdentityToken)
		if err != nil {
			renderSignInUnavailable(w)
			return
		}
		if unrestricted {
			offered, allowTenantID = choices, true
		}
	}
	authorizePageHeaders(w)
	_ = authorizeConsentTmpl.Execute(w, authorizeConsentData{
		Params:        p,
		ClientName:    name,
		SignedInAs:    signedInAs,
		IdentityToken: ident.IdentityToken,
		Memberships:   offered,
		AllowTenantID: allowTenantID,
		Scopes:        consentScopes(p.Scope),
	})
}

func renderAuthorizeError(w http.ResponseWriter, status int, title, msg string) {
	authorizePageHeaders(w)
	w.WriteHeader(status)
	_ = authorizeErrorTmpl.Execute(w, map[string]string{"Title": title, "Message": msg})
}

// hiddenParams re-emits the authorize parameters as hidden form fields so the flow
// carries them across POSTs without a server session. Defined as a template so
// html/template escapes each value in attribute context.
const hiddenParamsPartial = `
{{define "hidden"}}
<input type="hidden" name="response_type" value="{{.ResponseType}}">
<input type="hidden" name="client_id" value="{{.ClientID}}">
<input type="hidden" name="redirect_uri" value="{{.RedirectURI}}">
<input type="hidden" name="scope" value="{{.Scope}}">
<input type="hidden" name="state" value="{{.State}}">{{if .Nonce}}
<input type="hidden" name="nonce" value="{{.Nonce}}">{{end}}
<input type="hidden" name="code_challenge" value="{{.CodeChallenge}}">
<input type="hidden" name="code_challenge_method" value="{{.CodeChallengeMethod}}">
{{if .Resource}}<input type="hidden" name="resource" value="{{.Resource}}">{{end}}
{{end}}`

const pageStyle = `<style>
body{font-family:system-ui,-apple-system,Segoe UI,Roboto,sans-serif;background:#0f172a;color:#e2e8f0;display:flex;min-height:100vh;margin:0;align-items:center;justify-content:center}
.card{background:#1e293b;padding:2rem;border-radius:12px;box-shadow:0 10px 30px rgba(0,0,0,.4);width:100%;max-width:380px}
h1{font-size:1.25rem;margin:0 0 1rem}
label{display:block;font-size:.8rem;margin:.75rem 0 .25rem;color:#94a3b8}
input[type=email],input[type=password],input[type=text]{width:100%;box-sizing:border-box;padding:.6rem;border-radius:8px;border:1px solid #334155;background:#0f172a;color:#e2e8f0}
button{margin-top:1.25rem;padding:.6rem 1rem;border:0;border-radius:8px;background:#6366f1;color:#fff;font-weight:600;cursor:pointer}
button.secondary{background:#334155}
.err{background:#7f1d1d;color:#fecaca;padding:.5rem .75rem;border-radius:8px;font-size:.85rem;margin-bottom:.5rem}
.scopes{background:#0f172a;border:1px solid #334155;border-radius:8px;padding:.75rem;margin:.75rem 0}
.scopes li{font-size:.85rem}
.muted{color:#94a3b8;font-size:.8rem}
.row{display:flex;gap:.5rem}
.tenant-choices{border:0;padding:0;margin:0;min-width:0;max-height:16rem;overflow-y:auto}
.tenant-choice{display:flex;align-items:flex-start;gap:.5rem;color:inherit;font-size:1rem;overflow-wrap:anywhere}
.tenant-id{display:block}
</style>`

var authorizeLoginTmpl = template.Must(template.New("login").Parse(hiddenParamsPartial + `
<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Sign in — DeviceChain</title>` + pageStyle + `</head>
<body><div class="card">
<h1>Sign in to DeviceChain</h1>
{{if .Error}}<div class="err">{{.Error}}</div>{{end}}
<form method="post" action="">
{{template "hidden" .Params}}
<input type="hidden" name="step" value="login">
<label>Email</label><input type="email" name="email" autocomplete="username" required autofocus>
<label>Password</label><input type="password" name="password" autocomplete="current-password" required>
<button type="submit">Continue</button>
</form>
{{if .Sso}}<hr>
<form method="post" action="">
{{template "hidden" .Params}}
<input type="hidden" name="step" value="sso">
<label>Work email</label><input type="email" name="email" autocomplete="username" required>
<button type="submit" class="secondary">Sign in with SSO</button>
</form>{{end}}
</div></body></html>`))

var authorizeMfaTmpl = template.Must(template.New("mfa").Parse(hiddenParamsPartial + `
<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Verify — DeviceChain</title>` + pageStyle + `</head>
<body><div class="card">
<h1>Two-factor authentication</h1>
<p class="muted">Enter the code from your authenticator app, or one of your recovery codes.</p>
{{if .Error}}<div class="err">{{.Error}}</div>{{end}}
<form method="post" action="">
{{template "hidden" .Params}}
<input type="hidden" name="step" value="mfa">
<input type="hidden" name="challenge" value="{{.Challenge}}">
<label>Code</label><input type="text" name="code" autocomplete="one-time-code" inputmode="text" autocapitalize="characters" spellcheck="false" required autofocus>
<button type="submit">Verify</button>
</form>
</div></body></html>`))

var authorizeConsentTmpl = template.Must(template.New("consent").Parse(hiddenParamsPartial + `
<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Authorize — DeviceChain</title>` + pageStyle + `</head>
<body><form class="card" method="post" action="">
<h1>Authorize {{.ClientName}}</h1>
<p class="muted">{{.ClientName}} is requesting access to your DeviceChain account.</p>
{{if .SignedInAs}}<p class="muted">Signed in as {{.SignedInAs}}</p>{{end}}
{{template "hidden" .Params}}
<input type="hidden" name="step" value="consent">
{{if .Continuation}}<input type="hidden" name="continuation" value="{{.Continuation}}">
<p>Share your sign-in name, account identifier, session and authentication details with the provider console.</p>{{else}}<input type="hidden" name="identity_token" value="{{.IdentityToken}}">
<div class="scopes"><strong>This will grant:</strong><ul>{{range .Scopes}}<li>{{.Description}}</li>{{end}}</ul></div>
{{if .Memberships}}
<fieldset class="tenant-choices"><legend>Tenant</legend>
{{range $i, $m := .Memberships}}<label class="tenant-choice">
<input type="radio" name="tenant" value="{{.Tenant}}"{{if not $i}} checked{{end}}>
<span>{{if .TenantName}}{{.TenantName}}<span class="muted tenant-id">{{.Tenant}}</span>{{else}}{{.Tenant}}{{end}}</span>
</label>{{end}}
</fieldset>
{{if .AllowTenantID}}<label for="tenant-override">Or enter a tenant ID</label>
<input id="tenant-override" type="text" name="tenant_override">{{end}}
{{else if .AllowTenantID}}
<label for="tenant-id">Tenant ID</label>
<input id="tenant-id" type="text" name="tenant" required>
{{else}}
<p>No tenants are available for this sign-in.</p>
{{end}}{{end}}
<div class="row">
<button type="submit" name="action" value="allow"{{if not (or .Continuation .Memberships .AllowTenantID)}} disabled{{end}}>Allow</button>
<button type="submit" name="action" value="deny" class="secondary" formnovalidate>Deny</button>
</div>
</form></body></html>`))

var authorizeGoTmpl = template.Must(template.New("go").Parse(`
<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta http-equiv="refresh" content="{{.Refresh}}"><title>{{.Title}} — DeviceChain</title>` + pageStyle + `</head>
<body><div class="card"><h1>{{.Title}}</h1>
<p class="muted">If nothing happens, <a href="{{.URL}}" style="color:#a5b4fc">{{.Link}}</a>.</p></div></body></html>`))

var authorizeErrorTmpl = template.Must(template.New("error").Parse(`
<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>{{.Title}} — DeviceChain</title>` + pageStyle + `</head>
<body><div class="card"><h1>{{.Title}}</h1><p class="muted">{{.Message}}</p></div></body></html>`))
