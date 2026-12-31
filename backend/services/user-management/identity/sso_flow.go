// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/emailaddr"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/google/uuid"
	nats "github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
)

// The single sign-on flow: this service as an OpenID Connect relying party.
//
//	beginSso      public, rate limited. Writes a state record (kind, connection, nonce, the
//	              upstream PKCE verifier, the return address, the browser's own code
//	              challenge) and returns the provider's authorization URL, built from the
//	              connection's SNAPSHOT -- discovery is never fetched live.
//	callback      GET /sso/callback/{connection}. Consumes the state exactly once, refuses
//	              it unless it belongs to the connection in the path, exchanges the code
//	              with PKCE, verifies the ID token, resolves the identity (explicit links
//	              only), and writes a 60-second single-use login code.
//	completeSso   exchanges the login code, with the verifier only the beginning browser
//	              holds, for an identity token -- the same shape password login returns.
//
// Three properties carry the security of it, and each has a test that fails without it:
// the state is single-use and bound to one connection (a replayed or cross-connection
// callback finds nothing), the login code is useless without the beginning browser's
// verifier (a code planted in another browser cannot be completed), and an identity is
// reached only through a link someone made on purpose.

// Kinds of state record and login code. Every redeemer checks its record's kind FIRST.
const (
	ssoKindLogin     = "login"
	ssoKindAuthorize = "authorize" // the MCP authorize page's sign-in; resumed only by ResumeAuthorizeSso
	// ssoKindBoundLink is a link bound to the browser that began it. v1.15 pods read
	// and write this same kind in the shared state bucket during a rolling upgrade.
	ssoKindBoundLink = "link_bound"
)

// Outcomes, as counted on devicechain_usermanagement_sso_logins_total and written to the
// audit journal. Every refusal has a name of its own.
const (
	SsoOutcomeSuccess                   = "success"
	SsoOutcomeStateInvalid              = "state_invalid"
	SsoOutcomeIdpError                  = "idp_error"
	SsoOutcomeRateLimited               = "rate_limited"
	SsoOutcomeStateStoreFull            = "state_store_full"
	SsoOutcomeRefusedTokenInvalid       = "refused_token_invalid"
	SsoOutcomeRefusedIssuerMismatch     = "refused_issuer_mismatch"
	SsoOutcomeRefusedUnverifiedEmail    = "refused_unverified_email"
	SsoOutcomeRefusedUnverifiedDomain   = "refused_unverified_domain"
	SsoOutcomeRefusedRequiredClaim      = "refused_required_claim"
	SsoOutcomeRefusedSystemRole         = "refused_system_role_identity"
	SsoOutcomeRefusedLinkRequired       = "refused_link_required"
	SsoOutcomeRefusedIdentityDisabled   = "refused_identity_disabled"
	SsoOutcomeRefusedLinkMismatch       = "refused_link_mismatch"
	SsoOutcomeRefusedAlreadyLinked      = "refused_already_linked"
	SsoOutcomeRefusedLinkSession        = "refused_link_session"
	SsoOutcomeRefusedLinkBrowser        = "refused_link_browser"
	SsoOutcomeRefusedLinkStepUp         = "refused_link_step_up"
	SsoOutcomeRefusedConnectionUnusable = "refused_connection_unavailable"
	SsoOutcomeRefusedReplay             = "refused_assertion_replayed"
	SsoOutcomeServerError               = "server_error"
)

var (
	// ErrSsoUnavailable is what a caller of the public sign-in calls gets when single
	// sign-on cannot be used for the request: no public issuer URL, no connection, the
	// connection disabled or its discovery not approved, or the state store unusable. One
	// text for all of them, so the call says nothing about which.
	ErrSsoUnavailable = errors.New("single sign-on is not available for this sign-in")
	// ErrSsoRateLimited refuses a begin over the per-source or global allowance.
	ErrSsoRateLimited = errors.New("too many sign-in attempts; try again shortly")
	// ErrSsoInvalidRequest refuses malformed input before anything is written.
	ErrSsoInvalidRequest = errors.New("invalid single sign-on request")
	// ErrSsoCodeInvalid is completeSso's single answer to a code that is unknown, used,
	// expired, of another kind, or not matched by the verifier.
	ErrSsoCodeInvalid = errors.New("invalid or expired sign-in code")
	// ErrSsoNoPublicIssuer is returned to the administrator creating a connection on an
	// instance that has no public issuer URL, where no sign-in could ever return.
	ErrSsoNoPublicIssuer = errors.New("sso requires a public issuer URL")
)

// SsoMetrics receives the flow's counters. The Manager works with none installed.
type SsoMetrics interface {
	// Login counts one outcome for a connection. connection is the connection's token, or
	// "unknown" when the request named none that exists -- never request-supplied text, so
	// the label set stays bounded by what a superuser created.
	Login(connection, outcome string)
	// IdpFetchFailure counts a request to the provider (token endpoint or key set) that
	// failed to complete.
	IdpFetchFailure(connection string)
}

// ssoState is the record beginSso writes and the callback consumes.
type ssoState struct {
	Kind         string `json:"kind"`
	ConnectionID uint   `json:"connection_id"`
	Nonce        string `json:"nonce"`
	Verifier     string `json:"verifier"` // the upstream PKCE verifier
	ReturnTo     string `json:"return_to"`
	// CodeChallenge is the BEGINNING BROWSER's challenge: for the login kind the login code is
	// redeemable only with its verifier; for the authorize and link kinds it is the hash of the
	// secret in the browser's binding cookie.
	CodeChallenge string    `json:"code_challenge,omitempty"`
	BeganAt       time.Time `json:"began_at"`
	// LinkSession and LinkEmail bind a link-kind state to the password sign-in that began it.
	LinkSession auth.SessionID `json:"link_sid,omitempty"`
	LinkEmail   string         `json:"link_email,omitempty"`
	// StepUp records that the begin of a link re-checked the password (and the second factor,
	// when enrolled). An identity whose password came from an invitation links only with it.
	StepUp bool `json:"step_up,omitempty"`
	// BrowserRefused records that a return of this link in the wrong browser was journalled,
	// so a replay of its address is counted but not journalled again.
	BrowserRefused bool `json:"browser_refused,omitempty"`
	// Authorize is the pending OAuth authorization request (authorize kind), held HERE so it
	// never travels through the provider or comes back from the browser.
	Authorize *AuthorizeParams `json:"authorize,omitempty"`
}

// ssoCode is the record the callback writes and completeSso consumes.
type ssoCode struct {
	Kind          string    `json:"kind"`
	ConnectionID  uint      `json:"connection_id"`
	Email         string    `json:"email"`
	CodeChallenge string    `json:"code_challenge"`
	Anchor        time.Time `json:"anchor"`
	// LinkID is the identity link the callback resolved. Redeeming the code starts a session on
	// THAT link only, so an unlink and relink in the minute between them starts none. Zero in a
	// code written by a build that predates it, which is redeemed on the link the identity holds
	// only if that link already existed at the code's anchor (linkPredates).
	//
	// 🔴 The ROLLING-UPGRADE WINDOW, documented because it cannot be closed from this side: the
	// v1.14 shares this bucket during its roll to v1.15. Its redeemer ignores link_id and
	// epoch, and its callback writes neither. It stamps the anchor after its own link read, so a
	// relink racing ITS callback passes linkPredates. Both need an older pod to hold one end of
	// a 60-second code, so the window ends SsoCodeTTL (+10 s) after the last v1.14 pod stops.
	// Upgrading through v1.15 does not guarantee that this much time has elapsed.
	LinkID uint `json:"link_id,omitempty"`
	// Epoch is the identity's session epoch at the callback. A rotation in the minute before the
	// code is redeemed (sign out everywhere, a password reset, a disable, a delete and re-create
	// of the address) ends every sign-in of the identity, so it ends this one before it starts.
	// Empty in a code written by a build that predates it, which is not checked: that is the
	// same rolling-upgrade window as LinkID's above, and it has the same bound. A rotation
	// ("sign out everywhere", a reset, a disable) that lands between an older pod's callback and
	// an upgraded pod's redemption does not end the sign-in, and the session it starts lives on
	// as any session does, until it is ended or its ceiling passes; the v1.14
	// redeemer ignores this field in the other direction. Refusing every code without an epoch
	// would close one direction only, at the cost of failing each sign-in split across versions.
	Epoch string `json:"epoch,omitempty"`
	// Authorize carries the pending request from an authorize-kind state to its resume.
	Authorize *AuthorizeParams `json:"authorize,omitempty"`
	// Saml is there for a sign-in through a SAML connection, and only for one.
	Saml *samlCode `json:"saml,omitempty"`
}

const (
	// SsoStateTTL is how long a begun sign-in stays completable.
	SsoStateTTL = 10 * time.Minute
	// SsoCodeTTL is how long a login code stays redeemable.
	SsoCodeTTL = 60 * time.Second

	maxSsoField = 2048
)

// A client's code challenge is base64url(SHA-256(verifier)): 32 bytes, 43 characters.
var ssoChallengeShape = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// A state or code key: base64url, bounded.
var ssoKeyShape = regexp.MustCompile(`^[A-Za-z0-9_-]{20,100}$`)

// returnPaths are the only places a completed sign-in may be sent back to, on the issuer's
// own origin: the console's and the dashboard's completion pages.
var returnPaths = map[string]struct{}{
	"/login/sso/complete": {},
	"/dash/sso/complete":  {},
}

// SetSsoStores installs the two KV buckets the flow uses. Single sign-on is available only
// when both are installed AND the instance has a public issuer URL.
func (m *Manager) SetSsoStores(state, codes nats.KeyValue) {
	m.ssoStateKV, m.ssoCodesKV = state, codes
}

// SetSsoMetrics installs the counters.
func (m *Manager) SetSsoMetrics(sm SsoMetrics) { m.ssoMetrics = sm }

// SsoReady reports whether single sign-on can run at all on this instance.
func (m *Manager) SsoReady() bool {
	return m.issuerUrl != "" && m.ssoStateKV != nil && m.ssoCodesKV != nil && m.ssoClient != nil
}

func (m *Manager) countSso(connection, outcome string) {
	if m.ssoMetrics != nil {
		m.ssoMetrics.Login(connection, outcome)
	}
}

func (m *Manager) countIdpFailure(connection string) {
	if m.ssoMetrics != nil {
		m.ssoMetrics.IdpFetchFailure(connection)
	}
}

// SsoCallbackURL is the redirect URI registered at the provider for a connection. Every
// connection has its own, which is what makes the state-versus-path check a defence.
func (m *Manager) SsoCallbackURL(connectionToken string) string {
	return strings.TrimSuffix(m.issuerUrl, "/") + "/sso/callback/" + connectionToken
}

// BeginSsoInput is a beginSso request. Exactly one of Email and Connection selects the
// connection: the email by the exact verified domain it is in, Connection by token.
type BeginSsoInput struct {
	Email         string
	Connection    string
	ReturnTo      string
	CodeChallenge string
}

// SsoBegin is beginSso's answer.
type SsoBegin struct {
	AuthorizationURL string
}

// BeginSso starts a sign-in. source is the caller's address, for rate limiting. It returns
// (nil, nil) when Email names no connection that can be used (the person signs in some
// other way), and ErrSsoUnavailable when a Connection named by token cannot be used.
func (m *Manager) BeginSso(ctx context.Context, in BeginSsoInput, source string) (*SsoBegin, error) {
	if !m.SsoReady() {
		return nil, ErrSsoUnavailable
	}
	if !m.ssoLimiter.allow(source) {
		m.countSso("unknown", SsoOutcomeRateLimited)
		return nil, ErrSsoRateLimited
	}
	if len(in.Email) > 256 || len(in.Connection) > 128 || len(in.ReturnTo) > maxSsoField ||
		!ssoChallengeShape.MatchString(in.CodeChallenge) || (in.Email == "") == (in.Connection == "") {
		return nil, ErrSsoInvalidRequest
	}
	returnTo, err := m.checkReturnTo(in.ReturnTo)
	if err != nil {
		return nil, ErrSsoInvalidRequest
	}

	var conn *iam.IdpConnection
	if in.Connection != "" {
		conn, err = m.iam.IdpConnectionByToken(ctx, in.Connection)
	} else {
		conn, err = m.connectionForEmail(ctx, in.Email)
		if errors.Is(err, ErrSsoInvalidRequest) {
			return nil, err
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		// A connection that cannot begin (switched off, or its snapshot awaiting approval)
		// is, to someone signing in by address, no connection: the same null. The sign-in
		// screen asks this for every address, and every address without a usable connection
		// gets one answer. The operator still sees it counted.
		if err == nil && !m.canBegin(ctx, conn) {
			m.countSso(conn.Token, SsoOutcomeRefusedConnectionUnusable)
			return nil, nil
		}
	}
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSsoUnavailable
		}
		log.Error().Err(err).Msg("beginSso could not resolve its connection.")
		return nil, ErrSsoUnavailable
	}
	begun, _, err := m.beginWithState(ctx, conn, ssoState{
		Kind: ssoKindLogin, ReturnTo: returnTo, CodeChallenge: in.CodeChallenge,
	})
	return begun, err
}

// connectionForEmail is THE lookup of the connection that speaks for an address: the one a
// superuser asserted the address's domain for. Every flow that picks a connection from an
// email goes through it -- sign-in, the authorize page, and linking one's own account -- so
// they cannot disagree about which provider an address belongs to. It returns
// ErrSsoInvalidRequest for something that is not an address, and gorm.ErrRecordNotFound
// when no connection has the domain. The connection is returned whether or not it is
// usable; that is each caller's judgement.
func (m *Manager) connectionForEmail(ctx context.Context, email string) (*iam.IdpConnection, error) {
	domain, err := emailDomain(email)
	if err != nil {
		return nil, ErrSsoInvalidRequest
	}
	return m.iam.IdpConnectionByDomain(ctx, domain)
}

// emailDomain returns the normalised domain of an address, or an error.
func emailDomain(email string) (string, error) {
	email, err := emailaddr.Canonical(email)
	if err != nil {
		return "", ErrSsoInvalidRequest
	}
	return NormalizeDomain(emailaddr.Domain(email))
}

// usableConnection is whether a connection can begin an OpenID Connect sign-in at all: it
// speaks that protocol and is enabled, with a snapshot a person has approved.
func usableConnection(conn *iam.IdpConnection) bool {
	return conn.Protocol == iam.IdpProtocolOidc && conn.Enabled && conn.DiscoverySnapshot != nil && conn.DiscoveryApprovedAt != nil
}

// beginWithState writes st (completed with the connection, nonce, verifier and time) and
// returns the provider's URL and the state's key.
func (m *Manager) beginWithState(ctx context.Context, conn *iam.IdpConnection, st ssoState) (*SsoBegin, string, error) {
	if conn.Protocol == iam.IdpProtocolSaml {
		return m.beginSaml(ctx, conn, st)
	}
	if !usableConnection(conn) {
		m.countSso(conn.Token, SsoOutcomeRefusedConnectionUnusable)
		return nil, "", ErrSsoUnavailable
	}
	key, err := randomKey()
	if err != nil {
		return nil, "", ErrSsoUnavailable
	}
	nonce, err := randomKey()
	if err != nil {
		return nil, "", ErrSsoUnavailable
	}
	st.ConnectionID, st.Nonce, st.Verifier, st.BeganAt = conn.ID, nonce, oauth2.GenerateVerifier(), time.Now().UTC()
	if err := m.putSsoState(conn, key, st); err != nil {
		return nil, "", err
	}

	cfg := m.oauthConfig(conn, "")
	url := cfg.AuthCodeURL(key, oauth2.S256ChallengeOption(st.Verifier), oidc.Nonce(nonce))
	return &SsoBegin{AuthorizationURL: url}, key, nil
}

// putSsoState writes the record of a sign-in through conn that has begun. Every failure is
// ErrSsoUnavailable.
func (m *Manager) putSsoState(conn *iam.IdpConnection, key string, record any) error {
	b, err := json.Marshal(record)
	if err != nil {
		return ErrSsoUnavailable
	}
	if _, err := m.ssoStateKV.Create(key, b); err != nil {
		if jetStreamStoreFull(err) {
			// FAIL CLOSED, and say so on the counter the alert watches: a flood of begins
			// has filled the bucket, and single sign-on stays down until it drains. Password
			// sign-in does not use this bucket and is unaffected.
			m.countSso(conn.Token, SsoOutcomeStateStoreFull)
			log.Error().Msg("The single sign-on state store is full; beginSso is refusing.")
		} else {
			log.Error().Err(err).Msg("beginSso could not write its state record.")
		}
		return ErrSsoUnavailable
	}
	return nil
}

// oauthConfig is the OAuth client for a connection, built from its SNAPSHOT.
func (m *Manager) oauthConfig(conn *iam.IdpConnection, secret string) *oauth2.Config {
	scopes := conn.Scopes
	if !containsString(scopes, oidc.ScopeOpenID) {
		scopes = append([]string{oidc.ScopeOpenID}, scopes...)
	}
	return &oauth2.Config{
		ClientID:     conn.ClientID,
		ClientSecret: secret,
		Endpoint: oauth2.Endpoint{
			AuthURL:   conn.DiscoverySnapshot.AuthorizationEndpoint,
			TokenURL:  conn.DiscoverySnapshot.TokenEndpoint,
			AuthStyle: oauth2.AuthStyleAutoDetect,
		},
		RedirectURL: m.SsoCallbackURL(conn.Token),
		Scopes:      scopes,
	}
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// randomKey returns 256 random bits as a URL-safe string: the state value, the nonce,
// and the login code.
func randomKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// checkReturnTo returns the canonical form of a return address, or an error. The address
// must be absolute, on the issuer's own origin (scheme and host), and exactly one of the
// fixed completion paths: no query, no fragment, no userinfo, no backslash, no encoded dot,
// no "//host". It is compared after parsing, and the path is compared in its ESCAPED form so
// "%2e%2e" and its relatives are not equal to anything on the list.
func (m *Manager) checkReturnTo(raw string) (string, error) {
	if raw == "" || len(raw) > maxSsoField || strings.ContainsAny(raw, "\\\r\n\t ") || strings.Contains(raw, "..") {
		return "", ErrSsoInvalidRequest
	}
	issuer, err := url.Parse(m.issuerUrl)
	if err != nil || issuer.Host == "" {
		return "", ErrSsoInvalidRequest
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", ErrSsoInvalidRequest
	}
	if u.Scheme != issuer.Scheme || u.Host != issuer.Host || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return "", ErrSsoInvalidRequest
	}
	if _, ok := returnPaths[u.EscapedPath()]; !ok || u.Path != u.EscapedPath() {
		return "", ErrSsoInvalidRequest
	}
	return u.String(), nil
}

// consumeKV reads a record and deletes it with a revision check, so exactly one caller of N
// holds it. (nil, false, nil) is "no such record, or somebody else just took it".
func consumeKV(kv nats.KeyValue, key string) ([]byte, bool, error) {
	entry, ok, err := peekKV(kv, key)
	if err != nil || !ok {
		return nil, false, err
	}
	if ok, err := consumeEntry(kv, entry); err != nil || !ok {
		return nil, false, err
	}
	return entry.Value(), true, nil
}

// peekKV reads a single-use record without consuming it: ok is false for a key of the wrong
// shape or one there is no record for.
func peekKV(kv nats.KeyValue, key string) (nats.KeyValueEntry, bool, error) {
	if !ssoKeyShape.MatchString(key) {
		return nil, false, nil
	}
	entry, err := kv.Get(key)
	if err != nil {
		if errors.Is(err, nats.ErrKeyNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return entry, true, nil
}

// consumeEntry deletes a record read by peekKV, at the revision it was read at: ok is false
// when another reader consumed it (or it changed) first.
func consumeEntry(kv nats.KeyValue, entry nats.KeyValueEntry) (bool, error) {
	if err := kv.Delete(entry.Key(), nats.LastRevision(entry.Revision())); err != nil {
		if errors.Is(err, nats.ErrKeyRevisionMismatch) || errors.Is(err, nats.ErrKeyNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// consumeState consumes a state read by peekKV, as consumeEntry does, with one allowance for a
// link: a return of its address in the wrong browser may have marked it (BrowserRefused, see
// refuseLinkBrowser) between that read and this delete. The mark moves the revision without
// making the state any less this return's, so the marked record is consumed in its place. Any
// other change means another return got there first.
func consumeState(kv nats.KeyValue, entry nats.KeyValueEntry, st ssoState) (bool, error) {
	ok, err := consumeEntry(kv, entry)
	if err != nil || ok || st.Kind != ssoKindBoundLink || st.BrowserRefused {
		return ok, err
	}
	again, found, err := peekKV(kv, entry.Key())
	if err != nil || !found {
		return false, err
	}
	var marked ssoState
	if err := json.Unmarshal(again.Value(), &marked); err != nil || !marked.BrowserRefused {
		return false, nil
	}
	marked.BrowserRefused = false
	was, werr := json.Marshal(st)
	now, nerr := json.Marshal(marked)
	if werr != nil || nerr != nil || !bytes.Equal(was, now) {
		return false, nil
	}
	return consumeEntry(kv, again)
}

// refuseLinkBrowser answers a link's return that arrived in a browser that did not begin it
// (linkBrowserBound), before the provider's code is redeemed: a begun link's address followed in
// another browser (sent to a victim, say, who is signed in at the provider) has nothing to bind.
// NOTHING here spends the state, which stays for the browser that began it; a stranger holding
// its address cannot void it, whichever path it is delivered at.
//
// At a path that is not the state's own connection it is an invalid state, as in any browser.
// At its own path the refusal is counted every time, but journalled once per state: the first
// refusal marks the state (a compare-and-set, so of racing refusals one journals). A store that
// fails the mark for another reason is logged and journalled anyway, rather than dropped.
func (m *Manager) refuseLinkBrowser(ctx context.Context, entry nats.KeyValueEntry, st ssoState,
	conn *iam.IdpConnection, known bool) SsoCallbackResult {
	if !known || st.ConnectionID != conn.ID {
		label := "unknown"
		if known {
			label = conn.Token
		}
		m.countSso(label, SsoOutcomeStateInvalid)
		return SsoCallbackResult{Outcome: SsoOutcomeStateInvalid}
	}
	returnTo, err := m.checkReturnTo(st.ReturnTo)
	if err != nil {
		m.countSso(conn.Token, SsoOutcomeStateInvalid)
		return SsoCallbackResult{Outcome: SsoOutcomeStateInvalid}
	}
	params := url.Values{"error": {linkErrorBrowser}}
	if !st.BrowserRefused {
		marked := st
		marked.BrowserRefused = true
		b, err := json.Marshal(marked)
		if err == nil {
			_, err = m.ssoStateKV.Update(entry.Key(), b, entry.Revision())
		}
		if err != nil && !errors.Is(err, nats.ErrKeyRevisionMismatch) {
			log.Warn().Err(err).Msg("A link's return in the wrong browser could not be marked on its state; journalling it unmarked.")
		}
		if err == nil || !errors.Is(err, nats.ErrKeyRevisionMismatch) {
			// The actor is the identity the link was begun for: who followed its address here is
			// not known, and no provider has asserted anything.
			return m.ssoRefusal(ctx, conn, SsoOutcomeRefusedLinkBrowser, st.LinkEmail, returnTo, params)
		}
	}
	m.countSso(conn.Token, SsoOutcomeRefusedLinkBrowser)
	return SsoCallbackResult{Location: withQuery(returnTo, params), Outcome: SsoOutcomeRefusedLinkBrowser}
}

// jetStreamStoreFull reports whether err is JetStream refusing a write because the bucket
// is at its byte ceiling: a generic "store failed" API error whose description is the
// store's own "maximum bytes exceeded". Mirrors the credential store's check.
func jetStreamStoreFull(err error) bool {
	var apiErr *nats.APIError
	return errors.As(err, &apiErr) && apiErr.ErrorCode == 10077 && apiErr.Description == "maximum bytes exceeded"
}

// SsoCallbackResult is what the HTTP handler does with a callback. Location is where to
// redirect; empty means there is no trustworthy place to send the browser (the state was
// unusable), and the handler answers with an error page instead.
type SsoCallbackResult struct {
	Location string
	Outcome  string
}

// HandleSsoCallback processes the provider's redirect for the connection named in the path.
// query is the callback's query string; it is untrusted in its entirety. linkSecret is the
// value of the browser's link cookie (SsoLinkCookieName), "" when it sent none.
func (m *Manager) HandleSsoCallback(ctx context.Context, connectionToken string, query url.Values, linkSecret string) SsoCallbackResult {
	if !m.SsoReady() {
		return SsoCallbackResult{Outcome: SsoOutcomeStateInvalid}
	}
	// The state is read FIRST, before anything about the connection is looked at: a replayed
	// callback, a guessed one, or one for the wrong connection finds nothing, and nothing it
	// carried is acted on. Every refusal consumes it, as does going on to redeem the provider's
	// code, with two exceptions: a store failure, which judges nothing, and a link's return in
	// the wrong browser, which leaves the state for the browser that began it (refuseLinkBrowser)
	// because a stranger holding its address could otherwise void it.
	entry, ok, err := peekKV(m.ssoStateKV, query.Get("state"))
	if err != nil {
		log.Error().Err(err).Msg("The single sign-on state store could not be read.")
		m.countSso("unknown", SsoOutcomeServerError)
		return SsoCallbackResult{Outcome: SsoOutcomeServerError}
	}
	if !ok {
		m.countSso("unknown", SsoOutcomeStateInvalid)
		return SsoCallbackResult{Outcome: SsoOutcomeStateInvalid}
	}
	spend := func() {
		if _, err := consumeEntry(m.ssoStateKV, entry); err != nil {
			log.Warn().Err(err).Msg("A refused single sign-on state could not be removed; it expires unused.")
		}
	}
	var st ssoState
	err = json.Unmarshal(entry.Value(), &st)
	if err == nil && st.Kind == ssoKindSaml {
		// A SAML sign-in's record is left alone: it is not this address's to spend.
		m.countSso("unknown", SsoOutcomeStateInvalid)
		return SsoCallbackResult{Outcome: SsoOutcomeStateInvalid}
	}
	if err != nil || time.Since(st.BeganAt) > SsoStateTTL {
		spend()
		m.countSso("unknown", SsoOutcomeStateInvalid)
		return SsoCallbackResult{Outcome: SsoOutcomeStateInvalid}
	}
	// Reject unsupported state kinds before processing provider data.
	switch st.Kind {
	case ssoKindLogin, ssoKindAuthorize, ssoKindBoundLink:
	default:
		spend()
		m.countSso("unknown", SsoOutcomeStateInvalid)
		return SsoCallbackResult{Outcome: SsoOutcomeStateInvalid}
	}
	conn, err := m.iam.IdpConnectionByToken(ctx, connectionToken)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		// A store failure judges nothing, so it spends nothing: the same return can be tried
		// again once the store is back.
		log.Error().Err(err).Msg("The single sign-on callback could not load its connection.")
		m.countSso("unknown", SsoOutcomeServerError)
		return SsoCallbackResult{Outcome: SsoOutcomeServerError}
	}
	known := err == nil
	// A link's return in a browser that did not begin it is refused before ANYTHING spends the
	// state, the checks of the path included: otherwise a stranger holding the state's address
	// could void the link by delivering it at an unknown or another connection's path.
	if st.Kind == ssoKindBoundLink && !linkBrowserBound(st, linkSecret) {
		return m.refuseLinkBrowser(ctx, entry, st, conn, known)
	}
	if !known {
		spend()
		m.countSso("unknown", SsoOutcomeStateInvalid)
		return SsoCallbackResult{Outcome: SsoOutcomeStateInvalid}
	}
	// THE MIX-UP DEFENCE. Every connection has its own callback path, so the connection a
	// state record was created for must be the connection the provider's redirect arrived
	// at. A state begun for X and delivered at Y's path is refused even though it is valid.
	if st.ConnectionID != conn.ID {
		spend()
		m.countSso(conn.Token, SsoOutcomeStateInvalid)
		return SsoCallbackResult{Outcome: SsoOutcomeStateInvalid}
	}
	// An authorize-kind state returns to the authorize endpoint itself, an address the server
	// computes; it is never read from the record, so no state can send a browser elsewhere.
	var returnTo string
	if st.Kind == ssoKindAuthorize {
		returnTo, err = m.authorizeReturnURL()
	} else {
		returnTo, err = m.checkReturnTo(st.ReturnTo)
	}
	if err != nil {
		spend()
		m.countSso(conn.Token, SsoOutcomeStateInvalid)
		return SsoCallbackResult{Outcome: SsoOutcomeStateInvalid}
	}
	finish := func(outcome string, email string, params url.Values) SsoCallbackResult {
		return m.ssoRefusal(ctx, conn, outcome, email, returnTo, params)
	}
	// Single use from here: of two returns racing with the same state, one consumes it.
	if consumed, err := consumeState(m.ssoStateKV, entry, st); err != nil {
		log.Error().Err(err).Msg("The single sign-on state store could not be written.")
		return finish(SsoOutcomeServerError, "", nil)
	} else if !consumed {
		m.countSso(conn.Token, SsoOutcomeStateInvalid)
		return SsoCallbackResult{Outcome: SsoOutcomeStateInvalid}
	}
	if !usableConnection(conn) {
		return finish(SsoOutcomeRefusedConnectionUnusable, "", nil)
	}
	snap := conn.DiscoverySnapshot

	// RFC 9207: when the provider says which issuer answered, it must be the connection's.
	if iss := query.Get("iss"); iss != "" && iss != snap.Issuer {
		return finish(SsoOutcomeRefusedIssuerMismatch, "", nil)
	}
	if query.Get("error") != "" || query.Get("code") == "" {
		return finish(SsoOutcomeIdpError, "", nil)
	}

	secret, err := m.connectionSecret(ctx, conn)
	if err != nil {
		log.Error().Err(err).Str("connection", conn.Token).Msg("The connection's client secret could not be read.")
		return finish(SsoOutcomeServerError, "", nil)
	}
	cctx, err := m.ssoContext(ctx, conn)
	if err != nil {
		return finish(SsoOutcomeServerError, "", nil)
	}
	cfg := m.oauthConfig(conn, secret)
	tok, err := cfg.Exchange(cctx, query.Get("code"), oauth2.VerifierOption(st.Verifier))
	if err != nil {
		m.countIdpFailure(conn.Token)
		log.Warn().Err(err).Str("connection", conn.Token).Msg("The identity provider's token endpoint refused or failed the code exchange.")
		return finish(SsoOutcomeIdpError, "", nil)
	}
	rawID, _ := tok.Extra("id_token").(string)
	if rawID == "" {
		return finish(SsoOutcomeRefusedTokenInvalid, "", nil)
	}

	claims, err := m.VerifySsoIDToken(ctx, conn, rawID, st.Nonce)
	if err != nil {
		if isFetchFailure(err) {
			m.countIdpFailure(conn.Token)
			log.Warn().Err(err).Str("connection", conn.Token).Msg("The identity provider's keys could not be fetched.")
			return finish(SsoOutcomeIdpError, "", nil)
		}
		log.Warn().Err(err).Str("connection", conn.Token).Msg("An ID token was refused.")
		return finish(SsoOutcomeRefusedTokenInvalid, "", nil)
	}
	if len(claims.Subject) > 512 {
		return finish(SsoOutcomeRefusedTokenInvalid, "", nil)
	}
	if err := bindEmail(conn, claims); err != nil || len(claims.Email) > 256 {
		return finish(SsoOutcomeRefusedTokenInvalid, "", nil)
	}
	if err := checkSsoClaims(conn, claims); err != nil {
		log.Warn().Err(err).Str("connection", conn.Token).Msg("An ID token did not meet the connection's requirements.")
		return finish(SsoOutcomeRefusedRequiredClaim, claims.Email, nil)
	}

	switch st.Kind {
	case ssoKindLogin, ssoKindAuthorize:
		// Same identity resolution; they differ in the record written (its kind, and for
		// authorize the pending request) and in who may redeem it.
		return m.finishLogin(ctx, conn, st, claims, returnTo, finish)
	case ssoKindBoundLink:
		return m.finishLink(ctx, conn, st, claims, returnTo, finish)
	}
	// An unknown-kind state is not completable.
	return finish(SsoOutcomeStateInvalid, "", nil)
}

// isFetchFailure reports whether a verification error was a failure to REACH the provider's
// key set rather than a judgement of the token.
func isFetchFailure(err error) bool {
	var f *idpFetchError
	return errors.As(err, &f)
}

// connectionSecret reads a connection's client secret. A connection with none is a public
// client (the code exchange then relies on PKCE alone).
func (m *Manager) connectionSecret(ctx context.Context, conn *iam.IdpConnection) (string, error) {
	if m.secrets == nil {
		return "", errors.New("no secret store is configured")
	}
	b, err := m.secrets.Resolve(ctx, iam.IdpConnectionSecretRef(conn.ID))
	if err != nil {
		if errors.Is(err, secrets.ErrSecretNotFound) {
			return "", nil
		}
		return "", err
	}
	return string(b), nil
}

// ssoRefusal counts and audits an outcome and builds the redirect back to the return
// address carrying only a coarse error class: the person is told what to do next, never
// which check failed.
func (m *Manager) ssoRefusal(ctx context.Context, conn *iam.IdpConnection, outcome, email, returnTo string, params url.Values) SsoCallbackResult {
	// An answer that names the wrong issuer is refused before anything in it was verified.
	if strings.HasPrefix(outcome, "refused_") && outcome != SsoOutcomeRefusedIssuerMismatch {
		// The actor is the address the provider asserted, which is exactly why it is worth
		// recording; nothing else about the token is. (A link's return in the wrong browser has
		// no assertion: its actor is the identity the link was begun for.)
		m.recordAuth(ctx, rdb.AuditOpSsoRefused, email, "")
	}
	return m.ssoRefusedLanding(conn, outcome, returnTo, params)
}

// ssoRefusedLanding is ssoRefusal without the journal.
func (m *Manager) ssoRefusedLanding(conn *iam.IdpConnection, outcome, returnTo string, params url.Values) SsoCallbackResult {
	m.countSso(conn.Token, outcome)
	class := "refused"
	switch outcome {
	case SsoOutcomeRefusedLinkRequired:
		class = "link_required"
	case SsoOutcomeIdpError, SsoOutcomeServerError:
		class = "idp_error"
	case SsoOutcomeRefusedGroupsOverage:
		class = "groups_overage"
	}
	q := url.Values{"error": {class}}
	for k, v := range params {
		q[k] = v
	}
	return SsoCallbackResult{Location: withQuery(returnTo, q), Outcome: outcome}
}

func withQuery(base string, q url.Values) string {
	u, err := url.Parse(base)
	if err != nil {
		return base
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// finishLogin runs rule C for a login-kind state and, on success, writes the login code.
func (m *Manager) finishLogin(ctx context.Context, conn *iam.IdpConnection, st ssoState, claims *ssoClaims,
	returnTo string, finish func(string, string, url.Values) SsoCallbackResult) SsoCallbackResult {

	// Rule E reads the person's groups BEFORE an identity is resolved, so a token whose group
	// list cannot be trusted refuses the sign-in without provisioning anyone.
	var (
		groups    map[string]struct{}
		mappings  []iam.IdpRoleMappingView
		directory uint
	)
	if conn.Kind == iam.IdpKindTenant {
		var err error
		if directory, err = m.iam.ScimGrantDirectory(ctx, conn.ID); err != nil {
			log.Error().Err(err).Str("connection", conn.Token).Msg("Single sign-on could not read the connection's directory.")
			return finish(SsoOutcomeServerError, claims.Email, nil)
		}
	}
	if conn.Kind == iam.IdpKindTenant && directory == 0 {
		var err error
		if mappings, err = m.iam.ListIdpRoleMappings(ctx, conn.ID); err != nil {
			log.Error().Err(err).Str("connection", conn.Token).Msg("Single sign-on could not read the connection's role mappings.")
			return finish(SsoOutcomeServerError, claims.Email, nil)
		}
		var refused string
		if groups, refused = ssoGroups(conn, claims, len(mappings) > 0); refused != "" {
			log.Warn().Str("connection", conn.Token).Str("outcome", refused).Msg("A sign-in's groups could not be used.")
			return finish(refused, claims.Email, nil)
		}
	}
	id, resolved, outcome, err := m.resolveSsoIdentity(ctx, conn, claims, directory != 0)
	if err != nil {
		log.Error().Err(err).Str("connection", conn.Token).Msg("Single sign-on could not resolve an identity.")
		return finish(SsoOutcomeServerError, claims.Email, nil)
	}
	if outcome != "" {
		return finish(outcome, claims.Email, nil)
	}
	// The link the subject was resolved through must still stand before the provider's groups
	// change anything, and again before the code is written (below).
	linkStands := func() string {
		stands, err := m.iam.IdentityLinkStands(ctx, resolved.ID, id.ID, conn.ID)
		if err != nil {
			log.Error().Err(err).Str("connection", conn.Token).Msg("Single sign-on could not read the identity's link.")
			return SsoOutcomeServerError
		}
		if !stands && directory != 0 {
			return SsoOutcomeRefusedConnectionUnusable
		}
		if !stands {
			return SsoOutcomeRefusedLinkRequired
		}
		return ""
	}
	if outcome := linkStands(); outcome != "" {
		return finish(outcome, claims.Email, nil)
	}
	if directory != 0 {
		if err := m.iam.SyncScimLogin(ctx, directory, resolved); errors.Is(err, iam.ErrScimDenied) {
			return finish(SsoOutcomeRefusedConnectionUnusable, claims.Email, nil)
		} else if err != nil {
			log.Error().Err(err).Str("connection", conn.Token).Msg("Single sign-on could not apply the directory's groups.")
			return finish(SsoOutcomeServerError, claims.Email, nil)
		}
	} else if conn.Kind == iam.IdpKindTenant {
		if err := m.syncSsoMemberships(ctx, conn, id, resolved, groups, mappings); err != nil {
			if errors.Is(err, iam.ErrIdentityLinkGone) {
				return finish(SsoOutcomeRefusedLinkRequired, claims.Email, nil)
			}
			if errors.Is(err, iam.ErrConnectionUnusable) {
				return finish(SsoOutcomeRefusedConnectionUnusable, claims.Email, nil)
			}
			log.Error().Err(err).Str("connection", conn.Token).Msg("Single sign-on could not update the person's memberships.")
			return finish(SsoOutcomeServerError, claims.Email, nil)
		}
	}
	// The code records the EXACT link the subject was resolved through, and that link must
	// still stand: an unlink since then -- followed by a relink to another account, or to the
	// same one, which is a new row -- refuses the sign-in rather than carrying it onto the
	// replacement.
	if outcome := linkStands(); outcome != "" {
		return finish(outcome, claims.Email, nil)
	}
	landing, err := m.issueSsoCode(ssoCode{
		Kind: st.Kind, ConnectionID: conn.ID, Email: id.Email, LinkID: resolved.ID, Epoch: id.SessionEpoch,
		CodeChallenge: st.CodeChallenge, Anchor: time.Now().UTC(), Authorize: st.Authorize,
	}, returnTo)
	if err != nil {
		log.Error().Err(err).Msg("Single sign-on could not write its login code.")
		return finish(SsoOutcomeServerError, claims.Email, nil)
	}
	return landing
}

// issueSsoCode writes a login code and returns the redirect that hands it to the browser.
func (m *Manager) issueSsoCode(rec ssoCode, returnTo string) (SsoCallbackResult, error) {
	code, err := randomKey()
	if err != nil {
		return SsoCallbackResult{}, err
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return SsoCallbackResult{}, err
	}
	if _, err := m.ssoCodesKV.Create(code, b); err != nil {
		return SsoCallbackResult{}, err
	}
	param := "code"
	if rec.Kind == ssoKindAuthorize {
		param = authorizeResumeParam
	}
	return SsoCallbackResult{Location: withQuery(returnTo, url.Values{param: {code}}), Outcome: SsoOutcomeSuccess}, nil
}

// CompleteSso exchanges a login code and the beginning browser's PKCE verifier for the same
// result password login returns. Every failure is ErrSsoCodeInvalid.
//
// The session starts HERE, anchored at the callback's time recorded in the code, so a code
// that is never redeemed leaves no session behind.
func (m *Manager) CompleteSso(ctx context.Context, code, codeVerifier string) (*IdentityAuth, error) {
	if !m.SsoReady() {
		return nil, ErrSsoUnavailable
	}
	if len(code) > 128 || len(codeVerifier) < 43 || len(codeVerifier) > 128 {
		return nil, ErrSsoCodeInvalid
	}
	raw, ok, err := consumeKV(m.ssoCodesKV, code)
	if err != nil {
		log.Error().Err(err).Msg("The single sign-on code store could not be read.")
		return nil, ErrSsoCodeInvalid
	}
	if !ok {
		return nil, ErrSsoCodeInvalid
	}
	var rec ssoCode
	if err := json.Unmarshal(raw, &rec); err != nil || rec.Kind != ssoKindLogin {
		return nil, ErrSsoCodeInvalid
	}
	// The code was written by a callback and handed to whichever browser the provider sent
	// back. Only the browser that BEGAN the flow holds the verifier for the challenge the
	// state recorded, so a code planted in another browser cannot be completed.
	if !verifyPKCE(codeVerifier, rec.CodeChallenge) {
		return nil, ErrSsoCodeInvalid
	}
	return m.completeSsoRecord(ctx, rec)
}

// completeSsoRecord starts the session for a login code that has already been consumed, kind
// checked and matched to its browser's secret. It is shared by CompleteSso and the authorize
// page's resume, which differ only in who may redeem a record.
func (m *Manager) completeSsoRecord(ctx context.Context, rec ssoCode) (*IdentityAuth, error) {
	if time.Since(rec.Anchor) > SsoCodeTTL+10*time.Second {
		return nil, ErrSsoCodeInvalid
	}
	// v1.14 wrote neither binding; from v1.15 the callback copies both from the resolved
	// link and identity, so a code carrying only one is not a legacy code. The one way a
	// released callback writes such a code is an identity row with an empty session epoch,
	// which no sign-in can mint for anyway; refusing it here also stops a reset that sets the
	// epoch inside the code's minute from completing a code issued before it.
	if (rec.LinkID == 0) != (rec.Epoch == "") {
		return nil, ErrSsoCodeInvalid
	}

	conn, err := m.iam.IdpConnectionByID(ctx, rec.ConnectionID)
	// The connection is judged again as it is NOW, as the callback judged it: a connection
	// disabled, or whose discovery approval was withdrawn, in the minute since the callback
	// starts no session. This matters most for an INSTANCE connection, whose identity token
	// carries system authorities straight to the admin plane without passing admitTenant.
	if err != nil || !m.codeStands(ctx, conn, &rec) {
		return nil, ErrSsoCodeInvalid
	}
	id, err := m.iam.IdentityByEmail(ctx, rec.Email)
	if err != nil || !id.Enabled || rec.Epoch != "" && rec.Epoch != id.SessionEpoch {
		return nil, ErrSsoCodeInvalid
	}
	// A link resolves its identity by subject, not by address, so it can still name an
	// identity whose stored email is not canonical: no session starts for one.
	if admitStoredEmail(id) != nil {
		return nil, ErrIdentityEmailNotCanonical
	}
	// And the link the callback resolved must still exist: an identity unlinked since then
	// is not signed in by a code minted before the unlink.
	// The session records WHICH link, so an unlink ends it even if the identity is linked again;
	// and it is the link the callback resolved, so an unlink and relink since then starts none.
	// A code written by v1.14 names no link; it is completed only on a link
	// that already existed at its callback.
	link, err := m.iam.IdentityLinkOn(ctx, id.ID, conn.ID)
	if err != nil || (rec.LinkID != 0 && link.ID != rec.LinkID) || (rec.LinkID == 0 && !linkPredates(link, rec.Anchor)) {
		return nil, ErrSsoCodeInvalid
	}
	// Rule C.1 again: the identity may have been granted a system role since the callback.
	if conn.Kind == iam.IdpKindTenant && len(id.SystemRoles) > 0 {
		m.countSso(conn.Token, SsoOutcomeRefusedSystemRole)
		return nil, ErrSsoCodeInvalid
	}
	sid, err := m.startSsoSession(id.Email, id.SessionEpoch, conn, link, rec.Anchor, rec.Saml)
	if err != nil {
		return nil, err
	}
	// The epoch was read before the session was recorded. "Sign out everywhere" rotates the
	// epoch first and then ends every recorded session, so a rotation that this re-read does not
	// see will still find and end the one just recorded; one it does see refuses the code
	// before a token is minted from the epoch it ended.
	//
	// The token is minted from the re-read, as a password sign-in's is: a system role removed
	// since the first read does not rotate the epoch, and must not be minted from the copy that
	// still holds it. A role granted since then is refused through a tenant connection here, as
	// the first read refuses it (Rule C.1).
	now, err := m.iam.IdentityByEmail(ctx, rec.Email)
	if err != nil || now.ID != id.ID || !now.Enabled || now.SessionEpoch != id.SessionEpoch ||
		conn.Kind == iam.IdpKindTenant && len(now.SystemRoles) > 0 {
		m.discardSession(id.Email, sid)
		if err == nil && conn.Kind == iam.IdpKindTenant && len(now.SystemRoles) > 0 {
			m.countSso(conn.Token, SsoOutcomeRefusedSystemRole)
		}
		return nil, ErrSsoCodeInvalid
	}
	id = now
	facts := &signIn{}
	if rec.Saml != nil {
		facts.ends = rec.Saml.SessionEnds
	}
	tok, err := m.issueFederatedIdentity(id, conn, sid, facts)
	if err != nil {
		m.discardSession(id.Email, sid)
		if errors.Is(err, auth.ErrNoSessionEpoch) {
			return nil, ErrSsoCodeInvalid
		}
		return nil, err
	}
	memberships, err := m.sessionMemberships(ctx, sid, id)
	if err != nil {
		// No token leaves for this session (an unlink since the check above, say), so its
		// record does not stay to be counted as a sign-in "sign out everywhere" ended.
		m.discardSession(id.Email, sid)
		return nil, err
	}
	m.countSso(conn.Token, SsoOutcomeSuccess)
	m.recordAuth(ctx, rdb.AuditOpSsoLogin, id.Email, "")
	return &IdentityAuth{
		IdentityToken: tok.Token,
		ExpiresAt:     tok.ExpiresAt,
		Superuser:     isSuperuser(id),
		Memberships:   memberships,
	}, nil
}

// issueFederatedIdentity mints the identity token for a single sign-on.
//
// A TENANT connection mints through a function that takes NO roles and NO authorities --
// they are not parameters, so there is no value that could be passed wrongly -- and the
// token it produces carries none: nothing a tenant's identity provider vouches for can
// reach the admin plane, whatever identity it resolved to. An INSTANCE connection mints
// with the identity's system authorities, which is its whole purpose and is reachable only
// by an identity a superuser linked on purpose.
func (m *Manager) issueFederatedIdentity(id *iam.Identity, conn *iam.IdpConnection, sid auth.SessionID, facts *signIn) (auth.IssuedToken, error) {
	switch conn.Kind {
	case iam.IdpKindTenant:
		return m.issueTenantFederatedIdentity(id.Email, auth.SessionEpoch(id.SessionEpoch), sid, facts)
	case iam.IdpKindInstance:
		m.mu.RLock()
		issuer := m.issuer
		m.mu.RUnlock()
		return issuer.IssueIdentity(id.Email, auth.SessionEpoch(id.SessionEpoch), sid,
			roleTokens(id.SystemRoles), id.SystemAuthorities(), uuid.NewString(), facts.options()...)
	}
	return auth.IssuedToken{}, fmt.Errorf("unknown connection kind %q", conn.Kind)
}

// issueTenantFederatedIdentity is the structural half of the guarantee above.
func (m *Manager) issueTenantFederatedIdentity(email string, epoch auth.SessionEpoch, sid auth.SessionID, facts *signIn) (auth.IssuedToken, error) {
	m.mu.RLock()
	issuer := m.issuer
	m.mu.RUnlock()
	return issuer.IssueIdentity(email, epoch, sid, nil, nil, uuid.NewString(), facts.options()...)
}

// claimsDigest is a short fingerprint of what a refused sign-in asserted, kept on a link
// request so a superuser can tell two attempts apart without the claims being stored.
func claimsDigest(c *ssoClaims) string {
	sum := sha256.Sum256([]byte(c.Subject + "\x00" + c.Email))
	return hex.EncodeToString(sum[:])
}
