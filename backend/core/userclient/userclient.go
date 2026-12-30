// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package userclient is the application/integration-plane client for the DeviceChain
// two-tier auth flow (ADR-034): the reusable "RealClient" that any outside process —
// a sim (ADR-035), dcctl, an integration — uses to authenticate as a user identity
// and drive the tenant-scoped GraphQL APIs, without hand-rolling the handshake.
//
// It wraps three user-management operations — login -> selectTenant -> refresh
// (ADR-033) — behind two caching sessions:
//
//   - TenantSession holds a tenant access token, auto-refreshes it shortly before
//     expiry (single-flighted, context-aware), and falls back to a full re-login if
//     the refresh token itself has expired. Use it for tenant-scoped data-plane calls
//     (device-management, event ingress subscribe, etc.). The access token carries
//     its own tenant claim, so no X-DC-Tenant header is needed.
//   - AdminSession holds an identity token (from login) and re-logins on expiry. Use
//     it only for the instance admin surface (/admin/graphql), which requires an
//     identity-tier token plus per-resolver system authorities.
//
// The package deliberately mirrors core/svcclient's envelope/decode/refresh-skew
// shape; the only real difference is the token tier (user two-tier vs. service mint).
package userclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/httptransport"
)

const (
	// requestTimeout bounds a single auth exchange or GraphQL round-trip when the
	// caller supplies no http.Client of its own.
	requestTimeout = 10 * time.Second
	// refreshSkew renews a cached token this far ahead of its expiry so a call never
	// rides a token that expires mid-flight.
	refreshSkew = 1 * time.Minute
	// maxResponseBytes caps a response read so a misbehaving peer cannot exhaust memory.
	maxResponseBytes = 1 << 20
)

// Membership is one tenant a logged-in identity belongs to (the login result lists
// them so a caller can choose which tenant to select).
type Membership struct {
	Tenant string   `json:"tenant"`
	Roles  []string `json:"roles"`

	TenantName string `json:"tenantName"`
}

// IdentityAuth is the result of login: the tenant-less identity token plus the
// identity's memberships. The identity token is what /admin/graphql accepts and what
// selectTenant is exchanged against.
type IdentityAuth struct {
	IdentityToken string       `json:"identityToken"`
	ExpiresAt     string       `json:"expiresAt"`
	Superuser     bool         `json:"superuser"`
	Memberships   []Membership `json:"memberships"`
}

// ReadTenantNames reads the current membership roster with display names. Keeping
// this separate from sign-in allows ID-based sign-in on servers without tenantName.
func (a IdentityAuth) ReadTenantNames(ctx context.Context, userGraphQL string) ([]Membership, error) {
	var out struct{ IdentityMemberships []Membership }
	err := graphqlPost(ctx, nil, userGraphQL, nil,
		`query($token:String!){identityMemberships(identityToken:$token){tenant tenantName}}`,
		map[string]any{"token": a.IdentityToken}, &out)
	return out.IdentityMemberships, err
}

// QueryAdmin uses this already authenticated identity for an admin GraphQL request.
func (a IdentityAuth) QueryAdmin(ctx context.Context, endpoint, query string, out any) error {
	return graphqlPost(ctx, nil, endpoint, map[string]string{"Authorization": "Bearer " + a.IdentityToken}, query, nil, out)
}

// AuthToken is the result of selectTenant/refresh: a tenant access+refresh pair.
type AuthToken struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresAt    string `json:"expiresAt"`
}

const (
	loginMutation = `mutation($email:String!,$password:String!){` +
		`login(email:$email,password:$password){identityToken expiresAt superuser memberships{tenant roles}}}`
	selectTenantMutation = `mutation($identityToken:String!,$tenant:String!){` +
		`selectTenant(identityToken:$identityToken,tenant:$tenant){accessToken refreshToken expiresAt}}`
	verifyMfaMutation = `mutation($challenge:String!,$code:String!){` +
		`verifyMfa(challenge:$challenge,code:$code){identityToken expiresAt superuser memberships{tenant roles}}}`
	refreshMutation = `mutation($refreshToken:String!){` +
		`refresh(refreshToken:$refreshToken){accessToken refreshToken expiresAt}}`
)

// Login exchanges email+password at user-management's data-plane GraphQL endpoint
// (userGraphQL, tenant-less) for an identity token + memberships.
func Login(ctx context.Context, httpc *http.Client, userGraphQL, email, password string) (result IdentityAuth, err error) {
	defer func() { observeLogin(err) }()
	var out struct {
		Login IdentityAuth `json:"login"`
	}
	err = graphqlPost(ctx, httpc, userGraphQL, nil, loginMutation,
		map[string]any{"email": email, "password": password}, &out)
	if err != nil {
		return IdentityAuth{}, err
	}
	if out.Login.IdentityToken == "" {
		return IdentityAuth{}, fmt.Errorf("userclient: login returned an empty identity token")
	}
	return out.Login, nil
}

// codeMfaChallenge is the extensions.code login answers with for an identity that has a second
// factor: the password was right, no token was minted, and the challenge completes the sign-in.
const codeMfaChallenge = "MFA_CHALLENGE"

// MfaRequiredError is Login's answer for an identity with a second factor. It is not a failure of
// the password: the password was right, and the sign-in completes with VerifyMfa (or LoginWithOTP)
// and a code. A caller that cannot supply a code must surface this, loudly, and not sign in again:
// a second Login mints a second challenge and gets the same answer.
type MfaRequiredError struct {
	// Challenge is the handle VerifyMfa takes. It is single-use and short-lived.
	Challenge string
	// ExpiresAt is when the challenge stops being accepted (zero if the server sent none).
	ExpiresAt time.Time
	// Methods is what the server will accept as the code: "TOTP" and "RECOVERY_CODE".
	Methods []string
}

// Error names what the person has to do, since this is the text a command-line user sees.
func (e *MfaRequiredError) Error() string {
	return "userclient: this account requires a second factor; supply a one-time code (or a recovery code)"
}

// OTPFunc supplies the second-factor code for a challenge: from a flag, a prompt, a vault. It is
// called at most once per Login and may block; ctx is the login's.
type OTPFunc func(ctx context.Context, challenge *MfaRequiredError) (string, error)

// VerifyMfa completes a Login that answered with *MfaRequiredError: challenge plus a TOTP code (or a
// recovery code). Its refusals are *GraphQLError; an expired, spent or voided challenge carries
// code MFA_CHALLENGE_EXPIRED and needs a new Login.
func VerifyMfa(ctx context.Context, httpc *http.Client, userGraphQL, challenge, code string) (IdentityAuth, error) {
	var out struct {
		VerifyMfa IdentityAuth `json:"verifyMfa"`
	}
	err := graphqlPost(ctx, httpc, userGraphQL, nil, verifyMfaMutation,
		map[string]any{"challenge": challenge, "code": code}, &out)
	if err != nil {
		return IdentityAuth{}, err
	}
	if out.VerifyMfa.IdentityToken == "" {
		return IdentityAuth{}, fmt.Errorf("userclient: verifyMfa returned an empty identity token")
	}
	return out.VerifyMfa, nil
}

// LoginWithOTP is Login that finishes a second-factor sign-in with otp. With a nil otp it is Login:
// an account with a second factor gets *MfaRequiredError. An error from otp is returned as it is.
func LoginWithOTP(ctx context.Context, httpc *http.Client, userGraphQL, email, password string, otp OTPFunc) (IdentityAuth, error) {
	ia, err := Login(ctx, httpc, userGraphQL, email, password)
	var mfa *MfaRequiredError
	if err == nil || otp == nil || !errors.As(err, &mfa) {
		return ia, err
	}
	code, err := otp(ctx, mfa)
	if err != nil {
		return IdentityAuth{}, err
	}
	return VerifyMfa(ctx, httpc, userGraphQL, mfa.Challenge, code)
}

// SelectTenant exchanges an identity token + a chosen tenant for a tenant access+refresh pair.
func SelectTenant(ctx context.Context, httpc *http.Client, userGraphQL, identityToken, tenant string) (AuthToken, error) {
	var out struct {
		SelectTenant AuthToken `json:"selectTenant"`
	}
	err := graphqlPost(ctx, httpc, userGraphQL, nil, selectTenantMutation,
		map[string]any{"identityToken": identityToken, "tenant": tenant}, &out)
	if err != nil {
		return AuthToken{}, err
	}
	if out.SelectTenant.AccessToken == "" {
		return AuthToken{}, fmt.Errorf("userclient: selectTenant returned an empty access token")
	}
	return out.SelectTenant, nil
}

// Refresh rotates a refresh token into a fresh access+refresh pair. The server
// re-resolves authorities and revokes the old refresh jti, so a replayed refresh
// token cannot mint two live sessions.
func Refresh(ctx context.Context, httpc *http.Client, userGraphQL, refreshToken string) (result AuthToken, err error) {
	defer func() { observeRefresh(err) }()
	var out struct {
		Refresh AuthToken `json:"refresh"`
	}
	err = graphqlPost(ctx, httpc, userGraphQL, nil, refreshMutation,
		map[string]any{"refreshToken": refreshToken}, &out)
	if err != nil {
		return AuthToken{}, err
	}
	if out.Refresh.AccessToken == "" {
		return AuthToken{}, fmt.Errorf("userclient: refresh returned an empty access token")
	}
	return out.Refresh, nil
}

// graphqlPost executes one GraphQL operation against url, applies any extra headers
// (e.g. Authorization), and decodes the response "data" object into out. A status
// other than 200 is a *StatusError, and a non-empty GraphQL "errors" array is a
// *GraphQLError. It
// mirrors svcclient's envelope handling, except that Codes here is parallel to Messages
// (see GraphQLError).
func graphqlPost(ctx context.Context, httpc *http.Client, url string, headers map[string]string, query string, variables map[string]any, out any) error {
	if strings.TrimSpace(url) == "" {
		return fmt.Errorf("userclient: endpoint URL is required")
	}
	body, err := json.Marshal(struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables,omitempty"`
	}{Query: query, Variables: variables})
	if err != nil {
		return fmt.Errorf("userclient: marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return errors.New("userclient: invalid request endpoint")
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := defaultHTTP(httpc).Do(req)
	if err != nil {
		return fmt.Errorf("userclient: call %s: %w", endpointLabel(url), safeHTTPError(err))
	}
	defer resp.Body.Close()

	// A refusal is answered from its status alone: its body is never read into an error,
	// so an oversized or broken one cannot turn a 401 or a 503 into a size or read error.
	if resp.StatusCode != http.StatusOK {
		// Drain a little so the connection can be reused; the bytes are discarded.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return &StatusError{URL: url, StatusCode: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After")}
	}
	raw, err := readResponse(resp.Body, "response")
	if err != nil {
		return fmt.Errorf("userclient: %w", err)
	}

	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message    string          `json:"message"`
			Extensions json.RawMessage `json:"extensions"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return errors.New("userclient: could not decode the GraphQL response")
	}
	if len(envelope.Errors) > 0 {
		gqlErr := &GraphQLError{URL: url}
		for _, e := range envelope.Errors {
			var x struct {
				Code      string   `json:"code"`
				Challenge string   `json:"challenge"`
				ExpiresAt string   `json:"expiresAt"`
				Methods   []string `json:"methods"`
			}
			if len(e.Extensions) > 0 && json.Unmarshal(e.Extensions, &x) != nil {
				return errors.New("userclient: could not decode the GraphQL response")
			}
			// Only a lone challenge with a handle switches sign-in to the second factor.
			if len(envelope.Errors) == 1 && x.Code == codeMfaChallenge && x.Challenge != "" {
				return &MfaRequiredError{Challenge: x.Challenge, ExpiresAt: parseExpiry(x.ExpiresAt), Methods: x.Methods}
			}
			gqlErr.Messages = append(gqlErr.Messages, e.Message)
			gqlErr.Codes = append(gqlErr.Codes, x.Code)
			gqlErr.Extensions = append(gqlErr.Extensions, e.Extensions)
		}
		return gqlErr
	}
	if out != nil && len(envelope.Data) > 0 {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return errors.New("userclient: could not decode the GraphQL response data")
		}
	}
	return nil
}

// Read one byte past the cap to distinguish a full response from a truncated one.
func readResponse(body io.Reader, description string) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", description, safeHTTPError(err))
	}
	if len(raw) > maxResponseBytes {
		return nil, fmt.Errorf("%s exceeded %d bytes", description, maxResponseBytes)
	}
	return raw, nil
}

// Use only the configured origin. Paths, queries, fragments and userinfo can
// carry credentials. A transport error can also include the peer's Location.
func endpointLabel(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "endpoint"
	}
	return u.Scheme + "://" + u.Host
}

// ShownCodes returns the codes of err's GraphQL refusal that are safe to print, in the
// order served, duplicates kept: the ones a DeviceChain server emits (knownRefusalCodes).
// A command that promises its error starts with the served codes builds that prefix from
// these, never from Codes, which is untrusted on the wire.
func ShownCodes(err error) []string {
	var gql *GraphQLError
	if !errors.As(err, &gql) {
		return nil
	}
	var shown []string
	for _, code := range gql.Codes {
		if knownRefusalCodes[code] {
			shown = append(shown, code)
		}
	}
	return shown
}

// RedactHTTPError is for a caller that sends its own request on a session's HTTPClient
// and prints what failed. net/http's error names the URL, a redirect's Location among
// them, and wraps text the peer chose; this keeps the error identities a caller acts on
// (this package's refusals, cancellation, timeouts, a refused redirect) and replaces
// everything else with fixed text.
func RedactHTTPError(err error) error {
	var status *StatusError
	var gql *GraphQLError
	var mfa *MfaRequiredError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &status):
		return status
	case errors.As(err, &gql):
		return gql
	case errors.As(err, &mfa):
		return mfa
	}
	return safeHTTPError(err)
}

type redirectRefusal string

func (e redirectRefusal) Error() string { return string(e) }

// Keep the error identities callers use for cancellation and retries. Use our
// own redirect diagnostics and omit untrusted text from all other errors.
func safeHTTPError(err error) error {
	var redirect redirectRefusal
	var network net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.As(err, &redirect):
		return redirect
	case errors.As(err, &network) && network.Timeout():
		return context.DeadlineExceeded
	default:
		return errors.New("HTTP exchange failed")
	}
}

// GraphQLError is graphqlPost's answer when the server returned a GraphQL response
// carrying a non-empty "errors" array: the server was reached and refused. Codes is
// PARALLEL to Messages — Codes[i] is error i's extensions.code, "" where it set none —
// so a caller can ask a question about EVERY error, not just about whether some error
// carried a code.
type GraphQLError struct {
	URL      string
	Messages []string // untrusted; retained for protocol compatibility checks
	Codes    []string
	// Extensions holds the raw JSON for each error in Messages, in the same order.
	Extensions []json.RawMessage
}

const graphQLRefused = "userclient: GraphQL request refused"

// Only fixed text belongs in diagnostics: a server's messages are untrusted on the wire,
// and so is a code. A code is printed only when it is one DeviceChain serves
// (knownRefusalCodes), with fixed text where there is some; any other code gets the
// generic refusal. The codes come first, so a script can still match them; the
// endpoint's origin, when known, closes the line.
func (e *GraphQLError) Error() string {
	var messages []string
	for _, code := range e.Codes {
		message := graphQLRefused
		if fixed, ok := graphQLRefusalText[code]; ok {
			message = fixed
		} else if knownRefusalCodes[code] {
			message = code + ": request refused"
		}
		if !slices.Contains(messages, message) {
			messages = append(messages, message)
		}
	}
	if len(messages) == 0 {
		messages = append(messages, graphQLRefused)
	}
	text := strings.Join(messages, "; ")
	if label := endpointLabel(e.URL); label != "endpoint" {
		text += " (" + label + ")"
	}
	return text
}

// graphQLRefusalText supplies fixed descriptions for codes used by sign-in and
// by dcctl. Keep the recognized code visible for callers that read CLI output.
var graphQLRefusalText = map[string]string{
	"AGENT_NOT_PERMITTED":       "AGENT_NOT_PERMITTED: agent access is not permitted",
	"BOUNDARY_NOT_HELD":         "BOUNDARY_NOT_HELD: the instance could not verify the security boundary",
	"CANDIDATE_TARGET_REJECTED": "CANDIDATE_TARGET_REJECTED: another intent's target could not be observed",
	"CEILING_EXCEEDED":          "CEILING_EXCEEDED: the request exceeds the configured ceiling",
	"CONFLICT":                  "CONFLICT: the request conflicts with existing state",
	"CURSOR_EXPIRED":            "CURSOR_EXPIRED: the cursor has expired",
	"DECLARED_TYPE_MISMATCH":    "DECLARED_TYPE_MISMATCH: a declared type does not match",
	"DEPENDENCY_UNAVAILABLE":    "DEPENDENCY_UNAVAILABLE: a required service is unavailable",
	"FEATURE_SWITCHED_OFF":      "FEATURE_SWITCHED_OFF: this feature is switched off on this installation",
	"FORBIDDEN":                 "FORBIDDEN: permission denied",
	"GROUP_NOT_A_DEVICE_GROUP":  "GROUP_NOT_A_DEVICE_GROUP: the group contains resources other than devices",
	"GROUP_NOT_FOUND":           "GROUP_NOT_FOUND: the requested group was not found",
	"GROUP_NOT_PUBLISHED":       "GROUP_NOT_PUBLISHED: the requested group has not been published",
	"GROUP_NOT_VERSIONED":       "GROUP_NOT_VERSIONED: the group does not have versions",
	"GROUP_VERSION_NOT_FOUND":   "GROUP_VERSION_NOT_FOUND: the requested group version was not found",
	"INVALID_REQUEST":           "INVALID_REQUEST: the request is invalid",
	"INVALID_SPEC":              "INVALID_SPEC: the specification is invalid",
	"INVALID_WINDOW":            "INVALID_WINDOW: the requested time window is invalid",
	"KEY_UNDECLARED":            "KEY_UNDECLARED: the key is not declared",
	codeMfaChallenge:            "MFA_CHALLENGE: a second-factor challenge is required",
	"MFA_CHALLENGE_EXPIRED":     "MFA_CHALLENGE_EXPIRED: sign in again for a new second-factor challenge",
	"MFA_ENROLLMENT_REQUIRED":   "MFA_ENROLLMENT_REQUIRED: enroll a second factor",
	"MFA_REQUIRED":              "MFA_REQUIRED: a second factor is required",
	"NOT_FOUND":                 "NOT_FOUND: the requested resource was not found",
	"NOT_IN_STATE":              "NOT_IN_STATE: the resource is in the wrong state for this operation",
	"OVERLAPPING_INTENT":        "OVERLAPPING_INTENT: another intent overlaps this target",
	"QUOTA_EXCEEDED":            "QUOTA_EXCEEDED: the request exceeds the quota",
	"REFERENCE_VIOLATION":       "REFERENCE_VIOLATION: the resource is still referenced",
	"SCOPED_MEMBER_REFUSED":     "SCOPED_MEMBER_REFUSED: tenant-wide authority is required",
	"SECOND_FACTOR_REQUIRED":    "SECOND_FACTOR_REQUIRED: a second factor is required",
	"SECRET_RESUPPLY_REQUIRED":  "SECRET_RESUPPLY_REQUIRED: supply the credential again",
	"SNAPSHOT_INCOMPLETE":       "SNAPSHOT_INCOMPLETE: the requested snapshot is incomplete",
	"SNAPSHOT_NOT_FOUND":        "SNAPSHOT_NOT_FOUND: the requested snapshot was not found",
	"STEP_UP_REQUIRED":          "STEP_UP_REQUIRED: sign in with a fresh second factor",
	"STORED_SPEC_INVALID":       "STORED_SPEC_INVALID: a stored specification is invalid",
	"TARGET_REJECTED":           "TARGET_REJECTED: the target could not be observed",
	"TARGET_TOO_LARGE":          "TARGET_TOO_LARGE: the target contains too many devices",
	"TENANT_DELETED":            "TENANT_DELETED: the tenant was deleted",
	"THROTTLED":                 "THROTTLED: retry later",
	"TOKEN_QUARANTINED":         "TOKEN_QUARANTINED: the device token is quarantined",
	"UNAUTHENTICATED":           "UNAUTHENTICATED: sign-in is required",
	"WINDOW_TOO_LARGE":          "WINDOW_TOO_LARGE: the requested time window is too large",

	"BULK_CHANGES_NOT_ACTIVATED":  "BULK_CHANGES_NOT_ACTIVATED: bulk changes are not activated. Retry after activation",
	"OPERATION_NEWER_THAN_SERVER": "OPERATION_NEWER_THAN_SERVER: the responding server does not support this bulk change. Retry after upgrading",
}

// StatusError carries the HTTP status and optional retry metadata when a request
// receives a non-200 response.
type StatusError struct {
	URL        string
	StatusCode int
	Body       string // retained for source compatibility; client errors leave it empty
	RetryAfter string // the optional Retry-After response header
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("userclient: %s returned %d", endpointLabel(e.URL), e.StatusCode)
}

// IsUnauthorized reports whether err's chain holds a *StatusError whose status is 401:
// the endpoint refused the bearer token itself. Nothing else counts — not a 403, not a
// GraphQL error whose message talks about authorization, not a transport failure.
func IsUnauthorized(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.StatusCode == http.StatusUnauthorized
}

// AllHaveCode reports whether err's chain holds a *GraphQLError in which EVERY error
// carried extensions.code == code.
//
// 🔴 EVERY, NOT ANY. A caller uses this to decide that a refusal is benign — dcctl
// treats CONFLICT as "already exists, carry on" — and a response carrying one CONFLICT
// beside an uncoded real failure is not benign. Answering on "any" would let the one
// swallow the other.
func AllHaveCode(err error, code string) bool {
	var gqlErr *GraphQLError
	if code == "" || !errors.As(err, &gqlErr) || len(gqlErr.Codes) == 0 {
		return false
	}
	for _, c := range gqlErr.Codes {
		if c != code {
			return false
		}
	}
	return true
}

// parseExpiry reads an RFC3339 expiry string (the authoritative access/identity token
// expiry returned by user-management). A blank or unparseable value yields the zero
// time, which the sessions treat as "already expired" so they refresh eagerly rather
// than ride an unknown-lifetime token.
func parseExpiry(s string) time.Time {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}
	return t
}

// sharedTransport is this package's connection pool, used by every client it builds
// itself and filled in on a caller-supplied client that has none. Leaving
// http.Client.Transport nil would dial through http.DefaultTransport, which resolves
// the environment's proxy settings — for a login exchange carrying a password and for
// every call carrying the tenant access token — and shares one small pool with the rest
// of the process. httptransport states both.
//
// A caller that must dial through a proxy, or that needs its own TLS or dialer
// settings, supplies its own *http.Client; that transport is kept as-is.
var sharedTransport = httptransport.New()

// defaultClient is the client used when a caller supplies none. It is a package
// singleton rather than a fresh client per call because graphqlPost resolves the client
// on EVERY request: a new one each time would be a new pool each time, so nothing would
// ever be reused and every request would open a connection.
var defaultClient = &http.Client{Timeout: requestTimeout, Transport: sharedTransport, CheckRedirect: sameHostRedirect}

// sameHostRedirect is the shared redirect policy. It
// follows a redirect only while it stays on the hostname the request was first sent to,
// and caps the chain as net/http's default would.
//
// net/http's own policy follows anywhere. It drops Authorization on a hop to another
// domain, but not on a hop to a subdomain of the original, and on a 307 or 308 it re-sends
// the POST body wherever the Location names — and the login and refresh bodies here are a
// password and a refresh token. Staying on the original host keeps the case that does
// happen working (an ingress answering 308 from http to https on the same name) and
// refuses the one that hands a credential to a host the caller never chose. It is the
// same rule TenantSession.HTTPClient pins, applied to the original request's host.
//
// It also refuses a hop that leaves TLS. The hostname check alone would follow
// https://host to http://host, and on a 307 or 308 that re-sends the same body in the
// clear. The rule is checked against every earlier request in the chain, not only the
// first, so a chain that reached TLS at any point never leaves it. An upgrade, http to
// https on the same name, is still followed.
func sameHostRedirect(req *http.Request, via []*http.Request) error {
	if len(via) == 0 {
		return nil
	}
	if origin := via[0].URL.Hostname(); !strings.EqualFold(req.URL.Hostname(), origin) {
		return redirectRefusal("refusing to follow a redirect to a different hostname")
	}
	if err := refuseTLSDowngrade(req, via); err != nil {
		return err
	}
	if len(via) >= maxRedirects {
		return redirectRefusal(fmt.Sprintf("stopped after %d redirects", maxRedirects))
	}
	return nil
}

// refuseTLSDowngrade refuses a redirect to a non-TLS URL once any earlier request in the
// chain used TLS, so a chain that reached TLS at any point never leaves it. An upgrade,
// http to https, passes. It is the TLS half of both redirect policies in this package:
// sameHostRedirect, which guards the sign-in and refresh bodies, and the policy
// TenantSession.HTTPClient installs, which guards the bearer its transport attaches.
func refuseTLSDowngrade(req *http.Request, via []*http.Request) error {
	if strings.EqualFold(req.URL.Scheme, "https") {
		return nil
	}
	for _, prev := range via {
		if strings.EqualFold(prev.URL.Scheme, "https") {
			return redirectRefusal("refusing to follow a redirect because it leaves TLS")
		}
	}
	return nil
}

// defaultHTTP supplies the shared transport and timeout when unset. CheckRedirect
// always enforces the shared checks before applying a caller's policy. Copy the
// caller's client so its settings and policy are left intact.
func defaultHTTP(httpc *http.Client) *http.Client {
	if httpc == nil {
		return defaultClient
	}
	c := *httpc
	if c.Transport == nil {
		c.Transport = sharedTransport
	}
	if c.Timeout == 0 {
		c.Timeout = requestTimeout
	}
	policy := c.CheckRedirect
	c.CheckRedirect = sameHostRedirect
	if policy != nil {
		c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if err := sameHostRedirect(req, via); err != nil {
				return err
			}
			err := policy(req, via)
			if err != nil && err != http.ErrUseLastResponse {
				return redirectRefusal("refusing to follow a redirect under the client's policy")
			}
			return err
		}
	}
	return &c
}
