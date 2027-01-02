// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package identity implements DeviceChain native authentication (ADR-008): it
// owns the instance RSA signing key, issues RS256 access/refresh tokens, and
// verifies credentials. It is the only component that holds the private key and
// the only sanctioned user of the tenant-unscoped system context
// (core.WithSystemContext) — for the login lookup, which must resolve a user
// (and thus a tenant) before any tenant is known.
package identity

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/emailaddr"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/sourcelimit"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/basemap"
	"github.com/devicechain-io/dc-user-management/branding"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/google/uuid"
	nats "github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// RefreshBucket is the NATS KV bucket name backing the server-side refresh-token
// store. Each live refresh token's jti is a key; deleting it revokes that one
// token. The value stored under it is the subject email, and nothing reads it back:
// the KV answers only "is this jti still live?". Which PERSON the token belongs to
// is decided by the token's signed session epoch against the identity row (see
// sessionIdentity), never by the email alone — so an identity deleted and created
// again under the same email does not inherit the old one's live jtis.
const RefreshBucket = kv.BucketRefreshTokens

// ErrInvalidCredentials is returned for every login failure (unknown user, bad
// password, or disabled account). It is deliberately uniform so the API does not
// reveal whether a username exists.
var ErrInvalidCredentials = errors.New("invalid credentials")

// ErrInvalidToken is returned when a refresh or identity token fails signature
// verification, is absent from the server-side store (rotated, revoked, or
// expired), or belongs to a session that has ended (see sessionIdentity).
var ErrInvalidToken = errors.New("invalid or expired token")

// ErrRefreshUnavailable is returned by Refresh when the platform could not decide whether
// the refresh token may be redeemed: the database or the refresh-token store failed while
// the grant was being re-checked. The token is NOT consumed, so the caller can retry the
// same refresh once the platform is back. Its text never carries the cause, because the
// GraphQL mutation hands this error's text to the caller verbatim; the cause is logged.
var ErrRefreshUnavailable = errors.New("the session could not be refreshed right now; try again")

// errNotAMember is a refresh's denial when the identity no longer belongs to the token's
// tenant (and is not a superuser). It is a sentinel so refuseRefresh can tell it apart
// from a store error, like errSessionEnded and errTenantAccessDenied.
var errNotAMember = errors.New("the identity is no longer a member of the tenant")

// errSessionEnded is sessionIdentity's refusal: the identity a previously issued
// credential names is gone, disabled, or has had its session epoch changed since the
// credential was minted (a password reset, a disable, or a delete and re-create).
// Each caller translates it to its own surface's invalid-token error; it is kept
// distinct from a transient store error, which is NOT a policy denial.
var errSessionEnded = errors.New("session has ended")

// sessionIdentity is the ONE way a previously issued credential — a refresh token,
// an identity token, or an authorization code — is turned back into an identity. It
// loads the identity by email and refuses (errSessionEnded) when:
//
//   - the credential names no sign-in (no sid), or the sign-in's server-side record is
//     gone (logout, or it ran out) -- see sessionLive. This is checked FIRST and is the
//     per-sign-in unit; the epoch below is the per-identity one ("sign out everywhere"),
//   - there is no such identity (deleted; a re-created one is a different row),
//   - it is disabled,
//   - its stored epoch is empty, or the credential's epoch is empty, or
//   - the two epochs differ.
//
// 🔴 THE TWO EMPTY CHECKS ARE NOT REDUNDANT WITH THE COMPARISON. A token minted
// before the epoch existed carries none, and a row inserted without one (an old pod
// during a rolling upgrade) holds the column default, the empty string. Compared
// alone, those two empties are EQUAL — and the legacy token would be admitted. Either
// side being empty is refused on its own.
//
// Any other store error is returned as-is, so a caller can tell a database blip
// (retryable, a server error) from a revoked session (terminal, an invalid grant).
//
// Callers mint with the RESOLVED row's epoch, not the incoming one. They are equal
// once this passes; reading it from the row keeps the row the single source.
func (m *Manager) sessionIdentity(ctx context.Context, email string, epoch auth.SessionEpoch, sid auth.SessionID) (*iam.Identity, error) {
	if err := m.sessionLive(sid, email); err != nil {
		return nil, err
	}
	return m.identityAtSessionEpoch(ctx, email, epoch)
}

// identityAtSessionEpoch checks the database after the caller has read the live session.
func (m *Manager) identityAtSessionEpoch(ctx context.Context, email string, epoch auth.SessionEpoch) (*iam.Identity, error) {
	id, err := m.iam.IdentityByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errSessionEnded
		}
		return nil, err
	}
	if !id.Enabled {
		return nil, errSessionEnded
	}
	if id.SessionEpoch == "" || epoch == "" {
		return nil, errSessionEnded
	}
	if auth.SessionEpoch(id.SessionEpoch) != epoch {
		return nil, errSessionEnded
	}
	if err := admitStoredEmail(id); err != nil {
		return nil, err
	}
	return id, nil
}

// ErrNoSuperuserSeedPassword is returned by Initialize when the identity table is empty
// and no seed password was supplied, so there is nothing to seed the superuser with.
var ErrNoSuperuserSeedPassword = errors.New("the identity table is empty and no superuser seed " +
	"password was supplied, so the superuser cannot be seeded")

// BootstrapConfig describes the superuser seeded on first startup (ADR-033). The
// bootstrap is tenant-less: only the superuser identity is created, with no
// scaffold tenant or membership — the superuser lands in the admin console and
// creates the first tenant there.
type BootstrapConfig struct {
	// SuperuserEmail/SuperuserPassword identify the global superuser identity.
	// SuperuserPassword is used ONLY when the identity table is empty, and seeding
	// refuses when it is blank (ErrNoSuperuserSeedPassword); an instance whose
	// superuser already exists may leave it blank.
	SuperuserEmail    string
	SuperuserPassword string

	// SeedClients are OAuth 2.1 clients to provision at startup (ADR-047) — e.g. a
	// confidential Grafana SSO client. Idempotently upserted on every boot so a
	// redeploy re-syncs them to config; the secret arrives pre-hashed.
	SeedClients []SeedOAuthClient
}

// SeedOAuthClient is a startup-provisioned OAuth client (ADR-047): a bcrypt
// SecretHash (empty ⇒ public) plus the redirect/scope allowlists. The cleartext
// secret is never carried here — only its hash.
type SeedOAuthClient struct {
	ClientId     string
	RedirectURIs []string
	Scopes       []string
	SecretHash   string
}

// Manager owns native auth for the instance. Build it with NewManager, then
// call Initialize once the database and NATS KV are available.
type Manager struct {
	// providerOnly marks the dedicated provider realm. It is fixed by the constructor,
	// and an ordinary instance never sets it.
	providerOnly bool

	killPublisher KillPublisher
	ms            *core.Microservice
	db            *rdb.RdbManager
	iam           *iam.Store
	locker        *messaging.DistributedLock
	accessTTL     time.Duration
	// secrets holds the private half of the active JWT signing key, sealed under the
	// instance root key. The signing_keys table holds public halves only.
	secrets secrets.SecretStore

	refreshKV nats.KeyValue
	// codesKV backs the OAuth 2.1 authorization-code store (ADR-047); nil when OAuth
	// is disabled (no issuer configured), in which case the token endpoint is not
	// registered and the code methods are never reached.
	codesKV nats.KeyValue
	// credentials is the ONLY way this manager compares a presented secret with a
	// stored hash — a password at login, a client secret at the OAuth token endpoint.
	// It owns the per-email password backoff and the timing equalizer for unknown
	// principals, so neither path can run a bcrypt compare that escapes its policy.
	credentials *credential.Checker
	refreshTTL  time.Duration
	bootstrap   BootstrapConfig
	issuerUrl   string
	issuerName  string
	// ssoClient is the HTTP client every identity-provider fetch goes through. It is built
	// over the egress guard (NewSsoHTTPClient) and installed by main; nil means SSO fetches
	// refuse rather than fall back to a client that would dial anywhere.
	ssoClient *http.Client
	// ssoClientFactory builds a client over the same guard for a connection with a private
	// CA bundle, and ssoClients caches those per connection version (sso_cabundle.go).
	ssoClientFactory SsoClientFactory
	ssoClients       ssoClientCache
	// ssoStateKV and ssoCodesKV back the single sign-on flow (dc_sso_state, dc_sso_codes),
	// apart from every other bucket so neither redeemer can be handed the other's record.
	// Both nil leaves single sign-on off.
	ssoStateKV, ssoCodesKV nats.KeyValue
	ssoMetrics             SsoMetrics
	// resources is the authorization server's resource allowlist (rule 1), installed by
	// SetTokenAudience. Nil means the release default over an empty allowlist
	// (defaultResourcePolicy), never "unchecked".
	resources  *resourcePolicy
	ssoLimiter beginLimiter
	// agentActuation is the instance flag for agent actions (SetAgentActuation). False, the
	// default, refuses every act:* scope and every agent decision on this instance.
	agentActuation bool
	previews       admin.RolePreviews
	// mfaKV holds the sign-ins waiting for their second factor (dc_mfa_challenges), apart from
	// every other bucket. Nil means the instance cannot complete an enrolled person's sign-in,
	// and it FAILS CLOSED: no token is minted without the factor.
	mfaKV nats.KeyValue
	// mfaLimiter rations verifyMfa per source address (the shape beginSso uses).
	mfaLimiter beginLimiter
	mfaMetrics MfaMetrics
	// mfaIssuer names this instance for an authenticator app (the otpauth issuer label), read
	// when an enrolment begins so a change to the instance's branding applies to the next one.
	// Nil, or an empty answer, falls back to DefaultMfaIssuer.
	mfaIssuer func(ctx context.Context) string
	// saAttempts, saGlobal and saMints ration the client_credentials grant, and saTrusted
	// is the sources exempt from saGlobal (client_credentials.go).
	saAttempts, saGlobal, saMints *sourcelimit.Limiter
	saTrusted                     trustedSources
	ssoKeySets                    ssoKeySetCache
	// now is the clock the session ceiling is judged against; nil means time.Now. Tests
	// move it to age a sign-in without waiting out a ceiling of hours.
	now func() time.Time

	// mu guards the signing-key material, which a rotation replaces while the
	// service is live. The validator pointer is created once (request handlers
	// hold it) and its key set is updated in place via SetKeys, so it is not
	// itself guarded after Initialize.
	mu         sync.RWMutex
	issuer     *auth.Issuer
	validator  *auth.Validator
	activeKey  *rsa.PrivateKey
	publicKeys []*rsa.PublicKey
	activeKid  string
	// followMu serializes follows and local rotations, including their publication.
	followMu          sync.Mutex
	lastFollowAttempt time.Time
	lastFollowErr     error
	lastMissingKid    string
	startedAt         time.Time
	followFailures    interface{ Inc() }
}

// TokenPair is the result of a successful login or refresh.
type TokenPair struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
}

// NewManager constructs a Manager. accessTTL/refreshTTL of 0 fall back to the
// auth package defaults. locker serializes signing-key generation/rotation and
// bootstrap seeding across replicas (ADR-007). issuerUrl, when non-empty, is the
// OAuth 2.1 issuer identifier (ADR-047) stamped as every token's "iss"; empty
// keeps the legacy per-instance internal identifier. store is the instance secret
// store the signing keys' private halves are sealed in; it must be the Postgres store
// over db, because a key's sealed half and its row are written in one transaction.
// credentials is the credential checker every secret comparison goes through; a nil
// one makes Login and client authentication fail rather than compare unthrottled.
func NewManager(ms *core.Microservice, db *rdb.RdbManager, locker *messaging.DistributedLock, store secrets.SecretStore, accessTTL, refreshTTL time.Duration, issuerUrl string, bootstrap BootstrapConfig, credentials *credential.Checker) *Manager {
	m := &Manager{startedAt: time.Now(), ms: ms, db: db, iam: iam.NewStore(db), locker: locker, secrets: store, accessTTL: accessTTL, refreshTTL: refreshTTL, issuerUrl: issuerUrl, bootstrap: bootstrap, credentials: credentials}
	m.initLimiters()
	return m
}

// NewProviderManager builds the manager of the dedicated provider realm, which has no
// instance bootstrap authority. The realm is fixed before initialization and does not
// depend on whether an issuer URL was supplied.
func NewProviderManager(ms *core.Microservice, db *rdb.RdbManager, locker *messaging.DistributedLock, store secrets.SecretStore, accessTTL, refreshTTL time.Duration, issuer string, credentials *credential.Checker) *Manager {
	if accessTTL <= 0 {
		// Sign-in tokens are bounded by this value directly, not only through the issuer.
		accessTTL = auth.DefaultAccessTTL
	}
	m := NewManager(ms, db, locker, store, accessTTL, refreshTTL, issuer, BootstrapConfig{}, credentials)
	m.providerOnly = true
	return m
}

var errInstanceOnly = errors.New("identity: operation unavailable in provider realm")

// initLimiters builds the in-process source limiters (sso_limiter.go, client_credentials.go).
// A Manager built without them refuses every begin and every token request rather than
// allowing them unmetered: the limiters' zero value is the refusing one.
func (m *Manager) initLimiters() {
	m.ssoLimiter = newBeginLimiter()
	m.mfaLimiter = newMfaVerifyLimiter()
	m.saAttempts = sourcelimit.Must(serviceAccountAttemptLimits)
	m.saGlobal = sourcelimit.Must(serviceAccountGlobalLimits)
	m.saMints = sourcelimit.Must(serviceAccountMintLimits)
}

// CredentialPolicies is the backoff schedule for each kind of secret this service
// checks.
//
//   - A PASSWORD belongs to a human and may be weak, so it gets five attempts back to
//     back and then 1s, 2s, 4s … up to 5 minutes between evaluated attempts — about a
//     dozen guesses an hour at the cap.
//
//     🔴 THE PRICE OF A PER-EMAIL KEY IS A TARGETED LOCKOUT. The count is keyed
//     on the email alone, and a throttled attempt costs the sender nothing, so anyone
//     who knows an address can keep it at the cap by polling and take each evaluation
//     slot with a wrong password; while they do, the owner's CORRECT password is
//     refused as throttled. It lasts exactly as long as the attack. A per-email key is
//     what slows a guesser spread over many addresses, and giving the key a source
//     dimension instead would hand that guesser a fresh allowance per source.
//
//   - A CLIENT SECRET is not throttled. The admin API mints it from 256 random bits,
//     so a backoff buys no protection against guessing — and it would cost a lockout
//     anyone could impose, because the key would be the client_id, which appears in
//     every authorization URL: holding a confidential client such as Grafana SSO at
//     the cap would break every user's sign-in through it. The compare still runs
//     through the checker, so an unknown client_id still pays the dummy compare. A
//     SEEDED client's secret is chosen by whoever minted its hash, and must be as
//     strong as the admin API's.
var CredentialPolicies = map[credential.Kind]credential.Policy{
	credential.KindIdentity:    {Free: 5, Base: time.Second, Cap: 5 * time.Minute},
	credential.KindOAuthClient: {Unthrottled: true},
	// A TOTP code is checked through CheckOneTime and is UNTHROTTLED here on purpose: its attempt
	// state is the durable, charge-first lock in the database (iam.Store.MfaVerifyTOTP), because
	// a soft backoff that a password success clears would be the wrong throttle for a code with
	// a million values.
	credential.KindTotp: {Unthrottled: true},
	// A SERVICE ACCOUNT's secret is minted by the server from 256 random bits, exactly as
	// a client secret is, and is unthrottled for the same two reasons: a backoff buys no
	// guessing resistance, and it would let anyone who learns an account's client id hold
	// the integration at the cap. The token endpoint's own rate limit is what bounds a
	// spray (serviceAccountAttemptLimits).
	credential.KindServiceAccount: {Unthrottled: true},
}

// errNoCredentialChecker fails a secret comparison on a manager built without a
// checker. Loudly, because the alternative is an unthrottled compare.
var errNoCredentialChecker = errors.New("identity: no credential checker is configured")

// resolveIssuerName picks the JWT "iss" value. A configured OAuth issuer URL
// (ADR-047) wins and becomes the "iss" of every token — a decisive platform-wide
// cutover, safe because nothing pins "iss" (the validator selects keys by "kid").
// Absent an issuer URL, OAuth is off and tokens keep the legacy per-instance
// internal identifier.
func resolveIssuerName(issuerUrl, instanceId string) string {
	if issuerUrl != "" {
		return issuerUrl
	}
	return fmt.Sprintf("dc-user-management:%s", instanceId)
}

// Initialize loads (or creates) the signing key, builds the issuer/validator,
// wires the refresh-token store, and seeds the bootstrap admin. Must run after
// the RdbManager is initialized (tables exist) and the refresh KV bucket is
// created.
// codesKV is the OAuth authorization-code store (ADR-047); nil disables the OAuth
// token endpoint's code path (OAuth off).
func (m *Manager) Initialize(ctx context.Context, refreshKV, codesKV nats.KeyValue) error {
	// Every sign-in check reads from the bucket's leader (loadSession), so a store that
	// cannot is refused here, at startup, rather than refusing every sign-in later.
	if _, ok := refreshKV.(leaderReader); !ok {
		return errNoLeaderRead
	}
	m.issuerName = resolveIssuerName(m.issuerUrl, m.ms.InstanceId)
	set, err := m.loadSigningKeys(ctx)
	if err != nil {
		return err
	}
	m.applyKeys(set)
	m.refreshKV = refreshKV
	m.codesKV = codesKV
	if m.credentials == nil {
		return errNoCredentialChecker
	}

	// The provider realm starts empty. Only a separate operator bootstrap provisions its
	// accounts; a viewer role or a wildcard administrator is never seeded.
	if m.providerOnly {
		return nil
	}
	return m.seed(ctx)
}

// applyKeys installs a loaded signing-key set: it rebuilds the issuer on the
// active key and publishes the full retained public-key set to the validator
// (in place, so handlers holding the pointer see it) and the JWKS.
func (m *Manager) applyKeys(set *signingKeySet) {
	keyMap := make(map[string]*rsa.PublicKey, len(set.publicKeys))
	for _, p := range set.publicKeys {
		keyMap[auth.Thumbprint(p)] = p
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.issuer = auth.NewIssuer(set.active, m.issuerName, m.accessTTL, m.refreshTTL)
	if m.validator == nil {
		m.validator = auth.NewRefreshingValidator(keyMap, m.refreshSigningKeys, signingKeyFollowMinInterval)
	} else {
		m.validator.SetKeys(keyMap)
	}
	m.publicKeys = set.publicKeys
	m.activeKey = set.active
	m.activeKid = auth.Thumbprint(&set.active.PublicKey)
}

// RotateSigningKey rotates the instance signing key: the previous active key is
// retained (and still served in the JWKS) until past retention, after which it
// is pruned. New tokens are signed by the new key immediately; tokens signed by
// the retained key keep verifying until they expire.
func (m *Manager) RotateSigningKey(ctx context.Context, retention time.Duration) error {
	m.followMu.Lock()
	defer m.followMu.Unlock()
	// A retired key must outlive every token it signed, so never prune sooner
	// than the refresh-token lifetime regardless of how retention was configured.
	if retention <= m.refreshTTL {
		retention = m.refreshTTL + 24*time.Hour
	}
	set, err := m.rotateSigningKey(ctx, retention)
	if err != nil {
		return err
	}
	m.applyKeys(set)
	return nil
}

// MaybeRotateOnAge checks the age under the distributed lock and adopts the
// current set even when another replica already rotated it.
func (m *Manager) MaybeRotateOnAge(ctx context.Context, maxAge, retention time.Duration) error {
	if maxAge <= 0 {
		return nil
	}
	m.followMu.Lock()
	defer m.followMu.Unlock()
	if retention <= m.refreshTTL {
		retention = m.refreshTTL + 24*time.Hour
	}
	var set *signingKeySet
	err := m.locker.WithLock(ctx, m.ms.FunctionalArea, func(ctx context.Context) error {
		var err error
		set, _, err = m.rotateIfOlderThanLocked(ctx, maxAge, retention)
		return err
	})
	if err != nil {
		return err
	}
	m.applyKeys(set)
	return nil
}

// Validator returns the access-token validator built from the local public keys
// (user-management validates its own API requests without a network fetch). The
// pointer is stable for the manager's lifetime; a rotation updates its key set
// in place.
func (m *Manager) Validator() *auth.Validator { return m.validator }

// JWKS returns the JWK Set of every retained public key, served so other services
// can select the right key by kid across a rotation.
//
// When the key store cannot be read, an ordinary instance serves the last known keys. The
// provider refuses: its one reader keeps its own copy and dates it by the last success, so
// old keys presented as fresh would extend that copy for as long as the outage lasts.
func (m *Manager) JWKS(ctx context.Context) ([]byte, error) {
	_, _ = m.followSigningKeys(ctx) // Failures are logged by follow.
	if m.providerOnly {
		m.followMu.Lock()
		err := m.lastFollowErr
		m.followMu.Unlock()
		if err != nil {
			return nil, ErrSigningKeysUnconfirmed
		}
	}
	m.mu.RLock()
	publics := m.publicKeys
	m.mu.RUnlock()
	return auth.BuildJWKS(publics)
}

// IdentityAuth is the result of a successful email/password login (ADR-033): an
// instance-scoped identity token plus the tenants the identity may act in. No
// tenant is chosen yet — the client picks one and exchanges it via SelectTenant
// for a tenant-scoped token pair.
type IdentityAuth struct {
	IdentityToken string
	ExpiresAt     time.Time
	Superuser     bool
	Memberships   []MembershipInfo
}

// MembershipInfo names a tenant the identity belongs to and the role tokens it
// holds there (carried for the tenant picker / display).
type MembershipInfo struct {
	Tenant string
	Roles  []string
	// SsoRequired marks a tenant that requires single sign-on, listed to a PASSWORD sign-in
	// so the person is told why it cannot enter instead of the tenant silently vanishing.
	// The grant itself is still refused (admitTenant). Always false for a superuser, whose
	// password sign-in is let through, and for a single sign-on.
	SsoRequired bool
	// MfaRequired marks a tenant that requires a second factor when this password sign-in did
	// not use one, so selectTenant refuses it (MFA_REQUIRED, or MFA_ENROLLMENT_REQUIRED when the
	// identity has no factor to present). Always false for a superuser, who is let in, and for
	// a sign-in that already used a second factor.
	MfaRequired bool
	TenantName  *string
	// unavailable marks a tenant or membership that cannot be entered even after SSO or MFA.
	unavailable bool
}

// Login verifies an email/password and returns an identity token plus the
// identity's memberships (ADR-033). Failures are uniform (unknown email, bad
// password, or disabled) and timing-equalized so the API does not reveal whether
// an email exists.
//
// The compare runs through the credential checker, so repeated failures on one
// email are slowed down (see CredentialPolicies). Two failures are reported
// distinctly from ErrInvalidCredentials, and neither says anything about the account:
//
//   - *credential.ThrottledError: the attempt was not evaluated, because the email's
//     delay is still running. No lookup ran and NO AUDIT ROW is written — otherwise an
//     attacker held at the cap could still drive a database write per request. The
//     checker's outcome counter is where these show.
//   - *credential.UnavailableError: the attempt store could not be reached, and the
//     check failed closed. A FULL store is not this: the checker evaluates the
//     attempt without its backoff and returns its normal result.
//   - *credential.RequestBudgetError: the request had already made as many credential
//     checks as its budget allows (one, by default, on GraphQL), so this sign-in was not
//     evaluated. Refused before the email is looked at, like a throttle, and with no
//     audit row.
func (m *Manager) Login(ctx context.Context, email, password string) (*IdentityAuth, error) {
	if m.credentials == nil {
		return nil, errNoCredentialChecker
	}
	// A malformed address (or one whose domain is not valid IDNA) cannot name an identity:
	// refused as any other failed sign-in, with no lookup and no attempt recorded against it.
	email, err := normalizeEmail(email)
	if err != nil {
		return nil, ErrInvalidCredentials
	}
	var id *iam.Identity
	err = m.credentials.Check(ctx, credential.Principal{Kind: credential.KindIdentity, ID: email}, password,
		func(ctx context.Context) (string, error) {
			found, err := m.iam.IdentityByEmail(ctx, email)
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return "", err
			}
			if found == nil || !found.Enabled {
				// Unknown or disabled: the checker compares a dummy hash, at the same cost.
				return "", nil
			}
			// A stored email not in canonical form authenticates nowhere. Treated as
			// unknown (dummy compare, ErrInvalidCredentials), so the answer never says
			// whether the password was right.
			if admitStoredEmail(found) != nil {
				return "", nil
			}
			id = found
			return found.PasswordHash, nil
		})
	switch {
	case err == nil:
	case errors.Is(err, credential.ErrMismatch):
		m.recordAuth(ctx, rdb.AuditOpLoginFailed, email, "")
		return nil, ErrInvalidCredentials
	default:
		return nil, err
	}
	// The password was right. An identity with a second factor does not get a token yet: it gets
	// a challenge, and the token is minted by verifyMfa once the code is accepted. NOTHING below
	// this point runs for it -- no session record, no token -- so a client that ignores the
	// challenge holds nothing.
	_, ferr := m.iam.ActiveMfaFactorFor(ctx, id.ID)
	switch {
	case ferr == nil:
		return nil, m.beginMfaChallenge(ctx, id)
	case errors.Is(ferr, iam.ErrMfaFactorNotFound):
	default:
		return nil, ferr
	}
	m.recordAuthLabeled(ctx, rdb.AuditOpLogin, id.Email, "", mfaLoginLabelPassword)
	return m.completeSignIn(ctx, id, auth.AmrPasswordOnly())
}

// completeSignIn starts the sign-in of an identity whose credentials have all been checked and
// mints its identity token. amr is what the sign-in presented, and is recorded on the session
// record (the only place a later token reads it from).
func (m *Manager) completeSignIn(ctx context.Context, id *iam.Identity, amr []string) (*IdentityAuth, error) {
	m.mu.RLock()
	issuer := m.issuer
	m.mu.RUnlock()
	// Login authenticates with the password, not with a previously issued
	// credential, so it does not go through sessionIdentity: it STARTS a session under
	// the identity's current epoch. A row with no epoch (inserted by a pod from before
	// the column existed) is refused at the mint rather than handed a token no later
	// step will accept; the log names the cause and the remedy. The CALLER is told
	// only ErrInvalidCredentials, the same as every other sign-in failure: this branch
	// is reached only after the password matched, so a distinct error would tell
	// whoever sent it that the password was right.
	sid, err := m.startSession(id.Email, id.SessionEpoch, amr)
	if err != nil {
		return nil, err
	}
	// The identity was read before the session was recorded, and a credential check (a bcrypt
	// compare, a second-factor transaction) may lie between. A disable, a password reset or
	// "sign out everywhere" rotates the epoch first and then ends every RECORDED session, so one
	// that this re-read does not see will still find and end the session just recorded; one it
	// does see refuses here, before a token is minted from the epoch it ended. That matters most
	// for an administrator, whose identity token the admin plane accepts on its signature alone.
	now, err := m.iam.IdentityByEmail(ctx, id.Email)
	if err != nil || now.ID != id.ID || !now.Enabled || now.SessionEpoch != id.SessionEpoch ||
		(m.providerOnly && (now.PasswordFromInvitation || len(now.SystemRoles) != 0 || len(now.Memberships) != 0)) {
		m.discardSession(id.Email, sid)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		return nil, ErrInvalidCredentials
	}
	id = now
	tok, err := issuer.IssueIdentity(id.Email, auth.SessionEpoch(id.SessionEpoch), sid, roleTokens(id.SystemRoles), id.SystemAuthorities(), uuid.NewString(), auth.WithAmr(amr))
	if err != nil {
		if errors.Is(err, auth.ErrNoSessionEpoch) {
			log.Error().Str("email", id.Email).
				Msg("Identity has no session epoch, so no session can be started for it; an administrator must reset its password.")
			return nil, ErrInvalidCredentials
		}
		return nil, err
	}
	// The same list Memberships returns, so a person is not offered a tenant that requires
	// single sign-on when they signed in with a password.
	memberships, err := m.sessionMemberships(ctx, sid, id)
	if err != nil {
		return nil, err
	}
	return &IdentityAuth{
		IdentityToken: tok.Token,
		ExpiresAt:     tok.ExpiresAt,
		Superuser:     isSuperuser(id),
		Memberships:   memberships,
	}, nil
}

// IssueServiceToken mints a short-lived instance-scoped service token (ADR-044
// amendment) for a machine caller making a synchronous cross-service call. It
// signs the requested subject + authorities with the instance key so any service's
// JWKS validator accepts it. Authorization is the shared-secret check at the mint
// endpoint that calls this — this method assumes the caller is already trusted.
func (m *Manager) IssueServiceToken(subject string, authorities []string) (auth.IssuedToken, error) {
	if m.providerOnly {
		return auth.IssuedToken{}, errInstanceOnly
	}
	m.mu.RLock()
	issuer := m.issuer
	m.mu.RUnlock()
	return issuer.IssueService(subject, authorities, uuid.NewString())
}

// IssueReadinessEvidenceToken uses the signer held by this user-management pod.
// It is used only in-process and does not expose a mint endpoint.
func (m *Manager) IssueReadinessEvidenceToken(tenant, area, writerUID string) (auth.IssuedToken, error) {
	if m.providerOnly {
		return auth.IssuedToken{}, errInstanceOnly
	}
	m.mu.RLock()
	issuer := m.issuer
	m.mu.RUnlock()
	if issuer == nil {
		return auth.IssuedToken{}, errors.New("readiness evidence signer is unavailable")
	}
	return issuer.IssueReadinessEvidence(tenant, area, writerUID, uuid.NewString())
}

// SelectTenant exchanges a valid identity token for a tenant-scoped token pair
// (ADR-033). The identity must hold an (enabled) membership in the tenant, unless
// it is a superuser — which may enter any tenant with full authority, marked
// actingAsSuperuser on the token for audit.
//
// The identity token must belong to the identity's CURRENT session
// (sessionIdentity): an identity token minted before a password reset, disable or
// delete is refused here, so it cannot be turned into a fresh refresh chain.
func (m *Manager) SelectTenant(ctx context.Context, identityToken, tenant string) (*TokenPair, error) {
	if m.providerOnly {
		return nil, errInstanceOnly
	}
	claims, err := m.validator.ValidateIdentity(identityToken)
	if err != nil {
		return nil, ErrInvalidToken
	}
	id, err := m.sessionIdentity(ctx, claims.Email, claims.SessionEpoch, claims.SessionID)
	if err != nil {
		if errors.Is(err, errSessionEnded) {
			return nil, sessionRefusal(err)
		}
		return nil, err
	}

	// Reject a tenant token that violates the grammar before it is spliced into the
	// minted access token's claims and the per-tenant NATS subjects. The superuser
	// branch below grants any tenant string with no membership lookup, so this is
	// the one authorization path that would otherwise skip the grammar the rest of
	// the system relies on (defense-in-depth for ADR-042; tenant creation already
	// enforces it). Audited as a failed login, matching the no-membership denial.
	if err := core.ValidateToken(tenant); err != nil {
		m.recordAuth(ctx, rdb.AuditOpLoginFailed, id.Email, tenant)
		return nil, ErrInvalidCredentials
	}

	su := isSuperuser(id)
	mem := findMembership(id.Memberships, tenant)
	if mem == nil && !su {
		m.recordAuth(ctx, rdb.AuditOpLoginFailed, id.Email, tenant)
		return nil, ErrInvalidCredentials
	}

	roles, authorities, scope, amr, err := m.resolveTenantGrant(ctx, claims.SessionID, id, tenant, mem, su)
	if err != nil {
		// Named only to a member (the non-member refusal above comes first): see
		// SsoRequiredError for why that leaks nothing.
		if errors.Is(err, errSsoRequired) {
			m.recordAuth(ctx, rdb.AuditOpLoginFailed, id.Email, tenant)
			return nil, ErrSsoRequired
		}
		if mfaErr := mfaRefusalError(err); mfaErr != nil {
			m.recordAuth(ctx, rdb.AuditOpLoginFailed, id.Email, tenant)
			return nil, mfaErr
		}
		if errors.Is(err, errTenantAccessDenied) {
			m.recordAuth(ctx, rdb.AuditOpLoginFailed, id.Email, tenant)
			return nil, ErrInvalidCredentials
		}
		if errors.Is(err, errSessionEnded) {
			return nil, sessionRefusal(err)
		}
		return nil, err
	}
	m.recordAuth(ctx, rdb.AuditOpLogin, id.Email, tenant)
	return m.issueTenantTokens(tenant, id.Email, auth.SessionEpoch(id.SessionEpoch), claims.SessionID, roles, authorities, scope, su, amr)
}

// Memberships re-reads the live memberships for the identity a valid identity
// token names (ADR-033). It lets the console refresh its cached membership list
// mid-session — after a membership is added or removed — without a re-login,
// since the identity token carries no memberships and login only returns a
// snapshot. The token is validated internally (as SelectTenant does, session epoch
// included), so this can run on the unauthenticated main endpoint before any tenant
// is selected.
func (m *Manager) Memberships(ctx context.Context, identityToken string) ([]MembershipInfo, error) {
	claims, err := m.validator.ValidateIdentity(identityToken)
	if err != nil {
		return nil, ErrInvalidToken
	}
	id, err := m.sessionIdentity(ctx, claims.Email, claims.SessionEpoch, claims.SessionID)
	if err != nil {
		if errors.Is(err, errSessionEnded) {
			return nil, sessionRefusal(err)
		}
		return nil, err
	}
	return m.sessionMemberships(ctx, claims.SessionID, id)
}

// IdentitySubject is the authenticated subject an identity token names: its email
// and the session epoch it was minted under.
type IdentitySubject struct {
	Email        string
	SessionEpoch auth.SessionEpoch
	SessionID    auth.SessionID
}

// IdentitySubject validates an identity-tier token's signature, expiry and type and
// returns the subject it names. Used by the OAuth authorize consent step (ADR-047)
// to recover the authenticated subject from the identity token carried across the
// login → consent POSTs. It does NOT check the session is still current — that is
// IssueAuthorizationCode's job, through sessionIdentity, which is why the epoch is
// part of what this returns rather than dropped here.
func (m *Manager) IdentitySubject(identityToken string) (IdentitySubject, error) {
	claims, err := m.validator.ValidateIdentity(identityToken)
	if err != nil {
		return IdentitySubject{}, ErrInvalidToken
	}
	return IdentitySubject{Email: claims.Email, SessionEpoch: claims.SessionEpoch, SessionID: claims.SessionID}, nil
}

// CurrentTenant resolves the control-plane tenant record the caller is acting
// within, keyed by the tenant token carried in their access token. It reads the
// tenant-unscoped control-plane table (iam.Store uses the system context), so it
// works from a tenant-scoped data-plane request.
func (m *Manager) CurrentTenant(ctx context.Context, token string) (*iam.Tenant, error) {
	t, pending, err := m.iam.TenantForTraffic(ctx, token)
	if pending && !t.PurgeState.Deleted() {
		t.PurgeState = iam.PurgeCreationPending
	}
	return t, err
}

// SetTenantBranding writes the caller's own tenant white-labeling THEME override
// (ADR-038 Phase 2), keyed by the tenant token from the caller's access token —
// so it is inherently self-scoped (the caller can only rebrand the tenant they
// are acting within). It is a full replace of the theme columns: a nil field
// CLEARS that column, re-inheriting the operator/code default. It deliberately does
// NOT touch branding_logo (managed by SetTenantLogo / the upload endpoint, ADR-058)
// — otherwise a theme save, which cannot carry back an object-store logo reference,
// would wipe an uploaded logo. Reads the tenant-unscoped control-plane table (like
// CurrentTenant), returning the reloaded tenant so the resolver can hand back the
// freshly-resolved branding.
func (m *Manager) SetTenantBranding(ctx context.Context, token string, b branding.Branding) (*iam.Tenant, error) {
	t, err := m.iam.TenantByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	fields := map[string]any{
		"branding_title":           b.Title,
		"branding_logo_max_height": b.LogoMaxHeight,
		"branding_primary":         b.Primary,
		"branding_background":      b.Background,
		"branding_foreground":      b.Foreground,
		"branding_accent":          b.Accent,
	}
	if err := m.iam.UpdateTenantFields(ctx, t, fields); err != nil {
		return nil, err
	}
	return m.iam.TenantByToken(ctx, token)
}

// SetTenantBasemap writes the caller's own tenant basemap override (ADR-079), keyed
// by the tenant token from the caller's access token — so it is inherently
// self-scoped, exactly like SetTenantBranding above. It is a full replace of the five
// basemap columns: a nil field CLEARS that column, re-inheriting the operator's
// `basemap.default`.
//
// 🔴 Full replace is the RIGHT semantics here specifically because the tile source is
// atomic. A partial update that could set tileUrl while leaving attribution untouched
// is the one shape this feature must not have: it would leave a stored credit line
// describing a provider the tenant just stopped using. The whole value moves at once,
// and basemap.Validate has already refused any combination where one half is set
// without the other.
func (m *Manager) SetTenantBasemap(ctx context.Context, token string, b basemap.Basemap) (*iam.Tenant, error) {
	t, err := m.iam.TenantByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	fields := map[string]any{
		"basemap_tile_url":    b.TileURL,
		"basemap_attribution": b.Attribution,
		"basemap_center_lat":  b.CenterLat,
		"basemap_center_lon":  b.CenterLon,
		"basemap_zoom":        b.Zoom,
	}
	if err := m.iam.UpdateTenantFields(ctx, t, fields); err != nil {
		return nil, err
	}
	return m.iam.TenantByToken(ctx, token)
}

// SetTenantLocale writes the caller's own tenant default locale (ADR-066
// sub-workstream d), keyed by the tenant token from the caller's access token — so it
// is inherently self-scoped, exactly like SetTenantBranding and SetTenantBasemap
// above. A nil locale CLEARS the column, re-inheriting the operator's
// `locale.default`.
//
// One column rather than a block, so "full replace" and "partial update" are the same
// operation here and the trap SetTenantBasemap documents cannot arise. What DOES carry
// over is the reason nil is spelled as nil: the caller normalizes first, so a client
// that means "clear this" by sending "" arrives here as nil rather than as a stored
// blank that would win the cascade and mask the operator's default.
func (m *Manager) SetTenantLocale(ctx context.Context, token string, l *string) (*iam.Tenant, error) {
	t, err := m.iam.TenantByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	if err := m.iam.UpdateTenantFields(ctx, t, map[string]any{"locale": l}); err != nil {
		return nil, err
	}
	return m.iam.TenantByToken(ctx, token)
}

// TenantByToken loads a tenant by its token (the tenant-unscoped control-plane
// table). Exposed for the branding-logo HTTP handlers (ADR-058), which need the
// caller's own tenant row to read/replace its object-store logo reference.
func (m *Manager) TenantByToken(ctx context.Context, token string) (*iam.Tenant, error) {
	return m.iam.TenantByToken(ctx, token)
}

// ListTenantTokens returns every tenant token on the instance, ordered.
//
// It exists for services that must act ACROSS tenants and cannot discover which
// tenants exist any other way — broker-asserted presence reconciliation is the first:
// it compares the broker's live connection inventory against what each tenant's
// projection believes, and a tenant whose entire fleet dropped appears in neither the
// inventory nor any recent traffic, so it is nameable only from a list.
//
// 🔑 IT RETURNS TOKENS AND NOTHING ELSE. The caller needs an iteration key, not tenant
// records, and every field not returned is one that cannot leak through a query whose
// whole purpose is to be cross-tenant. The resolver gates it on the SYSTEM-tier
// tenant:read authority, so an ordinary tenant subject — including one holding "*",
// which means "every TENANT-tier authority" — cannot enumerate the instance's tenants.
func (m *Manager) ListTenantTokens(ctx context.Context) ([]string, error) {
	tenants, err := m.iam.ListTenants(ctx)
	if err != nil {
		return nil, err
	}
	tokens := make([]string, 0, len(tenants))
	for _, t := range tenants {
		tokens = append(tokens, t.Token)
	}
	return tokens, nil
}

// TenantAdmissions pages through every tenant's token and creation time, for a service that
// reports on all of them.
func (m *Manager) TenantAdmissions(ctx context.Context, after string) ([]iam.Tenant, *string, error) {
	return m.iam.TenantAdmissions(ctx, after)
}

// SetTenantLogo writes ONLY the caller's own branding_logo column and returns its
// PREVIOUS value, so the caller can garbage-collect an orphaned object-store blob
// when the reference changes (ADR-058). Unlike SetTenantBranding it does not touch
// any other branding column. A ref of "" clears the logo. Self-scoped by the token
// from the caller's access token.
func (m *Manager) SetTenantLogo(ctx context.Context, token, ref string) (prev *string, err error) {
	t, err := m.iam.TenantByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	prev = t.BrandingLogo
	var value any
	if ref != "" {
		value = ref
	} // else nil → SQL NULL (clear)
	if err := m.iam.UpdateTenantFields(ctx, t, map[string]any{"branding_logo": value}); err != nil {
		return nil, err
	}
	return prev, nil
}

// CurrentUser resolves the global identity making the request, keyed by the
// email carried as the access token's subject. It reads the tenant-unscoped
// control-plane table (iam.Store uses the system context), so it works from a
// tenant-scoped data-plane request. Used to show the signed-in user's name.
func (m *Manager) CurrentUser(ctx context.Context, email string) (*iam.Identity, error) {
	return m.iam.IdentityByEmail(ctx, email)
}

// ProfileUpdateRequest is the self-service profile edit: the signed-in identity's
// display name, and nothing else. Its email and credentials are immutable here, and the
// identity itself is named by the caller's own token rather than by anything in the
// payload — so editing someone else's profile is unrepresentable, not merely refused.
//
// The names are ordinary nullable display text, folded with ApplyToNullString like every
// other name on the platform:
//
//	omitted                  leave the stored name alone, byte for byte
//	null, "" or whitespace   clear it to NULL
//	a value                  set it, trimmed
//
// ApplyToRequired would be the wrong fold: it REFUSES a blank, and clearing a display name
// is a capability this mutation has always offered. The columns have always been
// nullable; the model now holds sql.NullString, so the clear is a NULL rather than the
// empty string a bare `string` model could only write.
type ProfileUpdateRequest struct {
	FirstName dcgraphql.OptionalString
	LastName  dcgraphql.OptionalString
}

// UpdateProfile applies a partial update to the signed-in identity's display name,
// keyed by the email carried as the token subject. Email and credentials are not
// affected — this is the self-service profile edit for a tenant user.
//
// Only the columns the caller actually mentioned are written: the field map carries a
// key per SET field, so an update naming neither name touches no column at all rather
// than rewriting both from what it happened to load.
func (m *Manager) UpdateProfile(ctx context.Context, email string, request *ProfileUpdateRequest) (*iam.Identity, error) {
	id, err := m.iam.IdentityByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	fields := map[string]any{}
	if request.FirstName.Set {
		id.FirstName = request.FirstName.ApplyToNullString(id.FirstName)
		fields["first_name"] = id.FirstName
	}
	if request.LastName.Set {
		id.LastName = request.LastName.ApplyToNullString(id.LastName)
		fields["last_name"] = id.LastName
	}
	if err := m.iam.UpdateIdentityFields(ctx, id, fields); err != nil {
		return nil, err
	}
	return id, nil
}

// recordAuth writes an authentication audit event (ADR-019) best-effort: a
// failure to record is logged but never fails the authentication itself.
func (m *Manager) recordAuth(ctx context.Context, operation, actor, tenant string) {
	if err := m.db.RecordAuthEvent(ctx, operation, actor, tenant); err != nil {
		log.Error().Err(err).Str("operation", operation).Msg("Failed to record auth audit event")
	}
}

// Refresh exchanges a valid, unrevoked tenant refresh token for a new pair,
// rotating it. Authorities are re-resolved from the identity's current
// membership, so a role change takes effect on the next refresh. The token must
// also belong to the identity's current session (sessionIdentity), so a password
// reset, disable or delete ends it — and every other refresh token of that
// identity — at its next use.
//
// 🔑 EVERY READ HAPPENS BEFORE THE TOKEN IS CONSUMED. The claim (a revision-checked
// delete) used to come first, so a database blip while the grant was re-checked burned a
// perfectly good token and signed the user out. Now the outcome decides:
//
//   - a DEFINITE denial (the session ended, the membership is gone, the tenant refuses)
//     still burns the token, so it cannot come back to life if the membership or tenant
//     is re-enabled before it expires, and returns ErrInvalidToken;
//   - a store error leaves the token unconsumed and returns ErrRefreshUnavailable, so the
//     same token works once the platform recovers;
//   - otherwise the token is claimed, and only one of N concurrent refreshes wins it.
//
// The cost of reading first is that N concurrent refreshes of one token each do the reads
// before the one winning claim; the losers are refused at the claim as before.
func (m *Manager) Refresh(ctx context.Context, refreshToken string) (*TokenPair, error) {
	if m.providerOnly {
		return nil, errInstanceOnly
	}
	claims, err := m.validator.ValidateRefresh(refreshToken)
	if err != nil {
		return nil, ErrInvalidToken
	}
	// An OAuth 2.1 refresh token (ADR-047) carries a scope: it must be redeemed at
	// the /oauth/token endpoint, which re-caps authorities to that scope and
	// preserves the scope/audience binding. This ordinary refresh path re-resolves
	// the identity's *full* authorities and mints an unscoped, unbound pair — so
	// accepting a scoped token here would let a read-only, audience-bound session
	// escalate to a full-authority one in a single hop. Reject it, fail-closed.
	if claims.Scope != "" {
		return nil, ErrInvalidToken
	}
	entry, err := m.refreshKV.Get(claims.ID)
	if err != nil {
		if errors.Is(err, nats.ErrKeyNotFound) {
			return nil, ErrInvalidToken // rotated, revoked or expired
		}
		log.Error().Err(err).Msg("Refresh could not read the refresh-token store; the token is left unconsumed.")
		return nil, ErrRefreshUnavailable
	}
	rev := entry.Revision()

	// The refresh token's subject is the identity email; the tenant is its claim.
	id, err := m.sessionIdentity(ctx, claims.Username, claims.SessionEpoch, claims.SessionID)
	if err != nil {
		return nil, m.refuseRefresh(claims.ID, rev, err)
	}
	su := isSuperuser(id)
	mem := findMembership(id.Memberships, claims.Tenant)
	if mem == nil && !su {
		return nil, m.refuseRefresh(claims.ID, rev, errNotAMember)
	}
	if err := m.admitRefreshTenant(ctx, claims); err != nil {
		return nil, m.refuseRefresh(claims.ID, rev, err)
	}
	// 🔴 amr COMES FROM THE SESSION RECORD resolveTenantGrant read, never from claims.Amr: a
	// refresh token is a credential the caller holds, and what it says about how the person
	// signed in is exactly what must not be believed.
	roles, authorities, scope, amr, err := m.resolveTenantGrant(ctx, claims.SessionID, id, claims.Tenant, mem, su)
	if err != nil {
		return nil, m.refuseRefresh(claims.ID, rev, err)
	}

	// Rotate atomically: a revision-checked delete claims the token, so only one
	// of N concurrent refreshes wins. A replayed or stolen refresh token can't
	// mint two sessions — the losing delete fails and that refresh is rejected.
	if err := m.refreshKV.Delete(claims.ID, nats.LastRevision(rev)); err != nil {
		if errors.Is(err, nats.ErrKeyRevisionMismatch) {
			return nil, ErrInvalidToken // another refresh of this token won
		}
		log.Error().Err(err).Msg("Refresh could not claim the refresh token; it is left unconsumed.")
		return nil, ErrRefreshUnavailable
	}
	m.recordAuth(ctx, rdb.AuditOpRefresh, id.Email, claims.Tenant)
	return m.issueTenantTokens(claims.Tenant, id.Email, auth.SessionEpoch(id.SessionEpoch), claims.SessionID, roles, authorities, scope, su, amr)
}

// refuseRefresh turns a failed re-check of a refresh grant into the error Refresh returns.
// A definite denial (errSessionEnded, errNotAMember, errTenantAccessDenied) burns the
// token, with the same revision-checked delete a successful refresh claims it with, and is
// ErrInvalidToken. Anything else is a store error: the token is left unconsumed, the cause
// is logged, and the caller gets ErrRefreshUnavailable, which does not carry it.
func (m *Manager) refuseRefresh(jti string, rev uint64, cause error) error {
	if isRefreshDenial(cause) {
		// Best effort. Revision-checked, so it can only ever delete the token this refresh
		// read; if it fails the token outlives the denial, and every later use of it is
		// re-checked and denied the same way until it expires.
		if err := m.refreshKV.Delete(jti, nats.LastRevision(rev)); err != nil && !errors.Is(err, nats.ErrKeyRevisionMismatch) {
			log.Warn().Err(err).Msg("A denied refresh could not burn its token; it stays denied at every later use.")
		}
		// The tenant has started requiring single sign-on under a password session. The
		// token is burned like any denial, but the caller (a member: Refresh refuses a
		// non-member first) is told why, so it can send the person to their provider.
		if errors.Is(cause, errSsoRequired) {
			return ErrSsoRequired
		}
		// Likewise a tenant that has started requiring a second factor under a password
		// session that did not use one.
		if mfaErr := mfaRefusalError(cause); mfaErr != nil {
			return mfaErr
		}
		return sessionRefusal(cause)
	}
	log.Error().Err(cause).Msg("Refresh could not re-check the grant; the token is left unconsumed.")
	return ErrRefreshUnavailable
}

// admitRefreshTenant refuses a refresh token issued before the tenant it names was created.
//
// Before deleted tokens were retired for good, a new tenant could be created with one, and
// such tenants remain. A refresh token names its tenant by token alone and lives for days, so
// without this a token issued to the earlier tenant would be redeemed against the later one
// for anyone who is a member of both, or a superuser. The tenant row's creation time is
// what tells the two apart: every token issued for the later tenant was issued after its
// row was created.
//
// It reads the row for every caller, superuser included — resolveTenantGrant does not read
// it for a superuser at all. A tenant that no longer exists is a denial for the same
// reason: the token belongs to a tenant that is gone.
//
// A missing issued-at is a denial, not a pass: every token this service issues carries one,
// so a token without one is not a token this check can place.
func (m *Manager) admitRefreshTenant(ctx context.Context, claims *auth.Claims) error {
	if claims.IssuedAt == nil {
		return errTenantAccessDenied
	}
	t, err := m.iam.TenantByToken(ctx, claims.Tenant)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errTenantAccessDenied
		}
		return err
	}
	if issuedBeforeTenant(claims.IssuedAt.Time, t.CreatedAt) {
		return errTenantAccessDenied
	}
	return nil
}

// issuedBeforeTenant reports whether a token issued at iat predates a tenant row created at
// created.
//
// 🔴 THE COMPARISON IS AT THE TOKEN'S PRECISION, WHOLE SECONDS, and the rounding is chosen
// rather than inherited. A JWT carries its issued-at truncated to the second, so a token
// issued a moment AFTER the row was created, in the same second, carries an issued-at
// earlier than created. Comparing at full precision would refuse it — and a sign-in in the
// second a tenant is created is ordinary for automation that creates a tenant and then
// enters it. So created is truncated to its second as well, and a token is refused only
// when it was issued in an EARLIER second than the row.
//
// What that admits is a token issued earlier in the creation second, before the row
// existed. For the earlier tenant at the same token that needs a token issued for it in
// the second the new tenant was created, after its deletion completed: its members lost
// their grants before the deletion began, so only a superuser could hold one, and a
// superuser is admitted to the new tenant anyway. Both timestamps come from this service —
// the issuer's clock, and the creation time this service writes — so the skew that remains
// is between replicas of one service.
func issuedBeforeTenant(iat, created time.Time) bool {
	return iat.Before(created.Truncate(time.Second))
}

// isRefreshDenial reports whether a refresh re-check failed on POLICY rather than on a store
// error: the only failures that may burn a refresh token.
func isRefreshDenial(err error) bool {
	return errors.Is(err, errSessionEnded) || errors.Is(err, errNotAMember) ||
		errors.Is(err, errTenantAccessDenied)
}

// errTenantAccessDenied marks a regular member's denial from a tenant (tenant
// disabled, membership disabled, or tenant missing). Callers translate it to the
// invalid-credentials error of their surface.
var errTenantAccessDenied = errors.New("tenant access denied")

// resolveTenantGrant computes the roles + authorities an identity receives when
// acting in tenant, enforcing the disabled-tenant and disabled-membership gates.
// A superuser breaks glass into any tenant — even a disabled one, or where its
// own membership is disabled — with full authority, since it may need to enter to
// remediate (actingAsSuperuser is recorded for audit). A regular member is denied
// if the tenant or its membership is disabled. mem is non-nil for a non-superuser
// (callers reject non-members first).
//
// It also returns the membership's SCOPE (ADR-081), read from the membership as stored
// now — so a scope narrowed since the last mint is the scope the next token carries,
// whichever of the three mints (select, refresh, OAuth) asks. A superuser is never
// scoped. A stored scope that does not parse is a DENIAL, never the whole tenant: a
// membership whose bound cannot be read must not be minted unbounded.
func (m *Manager) resolveTenantGrant(ctx context.Context, sid auth.SessionID, id *iam.Identity, tenant string, mem *iam.Membership, su bool) (roles, authorities []string, scope auth.Scope, amr *signIn, err error) {
	rec, err := m.loadSession(sid, id.Email)
	if err != nil {
		return nil, nil, auth.Scope{}, nil, err
	}
	return m.resolveTenantGrantRecord(ctx, rec, id, tenant, mem, su)
}

// resolveTenantGrantRecord reuses the sign-in read before a decision's snapshot.
func (m *Manager) resolveTenantGrantRecord(ctx context.Context, rec *sessionRecord, id *iam.Identity, tenant string, mem *iam.Membership, su bool) (roles, authorities []string, scope auth.Scope, amr *signIn, err error) {
	// The sign-in's own terms come first: a session that may not enter this tenant gets no
	// grant from the identity's memberships, superuser or not (admitTenant says which
	// sessions a superuser's break-glass still applies to). It also hands back the sign-in's
	// amr, which the caller mints into every token.
	amr, err = m.admitTenantRecord(ctx, rec, id, tenant, su)
	if err != nil {
		return nil, nil, auth.Scope{}, nil, err
	}
	if su {
		if mem != nil {
			roles = roleTokens(mem.TenantRoles)
		}
		// 🔴 A superuser may still enter a PURGING tenant, and that is a decision rather
		// than an oversight (ADR-077): operating a purge that has stuck is exactly the
		// job break-glass exists for, and it is already audited as actingAsSuperuser.
		// The cost is real and belongs with the sweep's design — a break-glass session
		// can write rows into a tenant an area has already swept, which is why slice 2's
		// fences are epoch-bounded rather than "swept once".
		return roles, []string{string(auth.AuthorityAll)}, auth.Scope{}, amr, nil
	}
	t, err := m.iam.TenantByToken(ctx, tenant)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, auth.Scope{}, nil, errTenantAccessDenied
		}
		return nil, nil, auth.Scope{}, nil, err
	}
	scope, err = memberTenantScope(t, mem, false)
	if err != nil {
		return nil, nil, auth.Scope{}, nil, err
	}
	held := mem.TenantAuthorities()
	// A switch-off preserves the stored roles. Apply the same policy on mint,
	// refresh and session standing, including after a scope or role edit.
	held = slices.DeleteFunc(held, func(grant string) bool {
		return auth.IsDiagnosticAuthority(grant) && (!m.previews.Diagnostics || scope.IsScoped() ||
			isSuperuser(id) || !explicitTenantGrant(mem, grant))
	})
	return roleTokens(mem.TenantRoles), held, scope, amr, nil
}

// memberTenantScope checks the membership and tenant state used by a grant and
// by name disclosure. A superuser's roster also withholds inactive tenant names.
func memberTenantScope(tenant *iam.Tenant, mem *iam.Membership, superuser bool) (auth.Scope, error) {
	if tenant.PurgeState.Deleted() || !tenant.Enabled {
		return auth.Scope{}, errTenantAccessDenied
	}
	if !superuser && !mem.Enabled {
		return auth.Scope{}, errTenantAccessDenied
	}
	if !superuser && mem.IsScoped() {
		scope, err := auth.NewScope(mem.Scope)
		if err != nil {
			log.Error().Err(err).Str("tenant", tenant.Token).Uint("membership", mem.ID).
				Msg("A membership's stored scope does not parse; it is refused rather than minted unscoped.")
			return auth.Scope{}, errTenantAccessDenied
		}
		return scope, nil
	}
	return auth.Scope{}, nil
}

// amrOptions is the mint option that stamps a sign-in's "amr" on a token, or none when the
// sign-in recorded none (a single sign-on, or a session written before amr was recorded).
func amrOptions(amr []string) []auth.MintOption {
	if len(amr) == 0 {
		return nil
	}
	return []auth.MintOption{auth.WithAmr(amr)}
}

// viewerAuthorities is the read-only baseline every enabled tenant member
// receives in addition to their assigned roles: read access to the domain
// objects (ADR-008). Writes stay role-gated.
//
// A device's POSITION is the second documented exception, and like the first it is
// an absence rather than an entry. location:read exists precisely so that knowing
// where a vehicle or a person is can be granted separately from knowing how warm it
// is, and listing it here would make that split ceremonial — every enabled member
// would receive it on top of their roles and nobody would ever have chosen to grant
// it. That is the same defect the credential exception below describes, arrived at
// from the other direction.
//
// 🔴 TestViewerAuthoritiesAreReadOnly does NOT protect this. location:read ends in
// ":read", so it satisfies that test trivially — the test constrains what MAY be in
// this list, never what must be absent from it. The absence needs its own test, and
// has one: TestLocationReadIsNotInTheViewerBaseline.
//
// Device CREDENTIALS are the documented exception, and it is not an oversight:
// device-management gates the queries returning one on device:write, because for
// an ACCESS_TOKEN the readable credentialId IS the bearer the device
// authenticates with, so reading a credential confers impersonation. That gate
// holds only while this list stays free of write authorities —
// TestViewerAuthoritiesAreReadOnly enforces it.
//
// This one list is the single source of truth: it backs the token-issuance grant
// (issueTenantTokens) and seeds the built-in `viewer` role, which EnsureRole re-syncs
// from it on every startup so the access is visible in the admin catalog.
//
// 🔴 "Can't drift" is what this comment used to say, and nothing enforces it. Seeding the
// role from a truncated copy of this list leaves every test in this module green — the
// tokens carry the baseline regardless, so only the admin catalog would lie about what a
// viewer holds. Stated rather than asserted because it is a display defect, not an access
// one; if that changes, it needs a test, not a firmer sentence.
var viewerAuthorities = []string{
	string(auth.DeviceRead),
	string(auth.EventRead),
	string(auth.StateRead),
	string(auth.CommandRead),
	string(auth.AlarmRead),
	// A dashboard is a tenant's own saved arrangement of the data above, so a member
	// who may read the data may open the view of it. Its absence here was an omission
	// rather than a decision, and it had a visible cost: dashboard-management gates
	// every read on dashboard:read, so an ordinary member — and every OAuth read-only
	// token — opened the console or the /dash viewer and was refused by all three
	// queries, with no role able to explain why.
	string(auth.DashboardRead),
}

// unionStrings returns the de-duplicated union of two string slices, preserving
// first-seen order.
func unionStrings(a, b []string) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, group := range [][]string{a, b} {
		for _, s := range group {
			if _, ok := seen[s]; ok {
				continue
			}
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}

// issueTenantTokens mints a tenant access + refresh pair for a global identity
// and records the refresh jti in the server-side store. epoch is the identity's
// current session epoch, embedded in the refresh token so the next Refresh can check
// it; the access token does not carry it.
//
// A SCOPED membership's access token carries its scope as the "scp" claim and lives for
// the scoped access lifetime (ADR-081). The refresh token never carries it: every refresh
// re-reads the membership, so a scope on it would be one nothing reads (and the validator
// refuses "scp" on a refresh token).
//
// amr is the sign-in's, read from its session record by the caller (see admitTenant). It is
// stamped on both tokens; an empty one (a single sign-on, or a record from before amr was
// recorded) writes no claim.
func (m *Manager) issueTenantTokens(tenant, email string, epoch auth.SessionEpoch, sid auth.SessionID, roles, authorities []string, scope auth.Scope, sudo bool, amr *signIn) (*TokenPair, error) {
	// Every enabled tenant member can view the domain objects by default (the
	// `viewer` baseline); writes stay role-gated, as does reading a device
	// credential (see viewerAuthorities). Superusers already hold `*`.
	if !sudo {
		authorities = unionStrings(authorities, viewerAuthorities)
	}

	m.mu.RLock()
	issuer := m.issuer
	m.mu.RUnlock()

	var access auth.IssuedToken
	var err error
	if scope.IsScoped() && !sudo {
		access, err = issuer.IssueScopedTenantAccess(tenant, email, roles, authorities, scope, uuid.NewString(), append(amr.options(), auth.WithSessionID(sid))...)
	} else {
		access, err = issuer.IssueTenantAccess(tenant, email, roles, authorities, sudo, uuid.NewString(), append(amr.options(), auth.WithSessionID(sid))...)
	}
	if err != nil {
		return nil, err
	}
	refreshJti := uuid.NewString()
	refresh, err := issuer.IssueRefresh(tenant, email, epoch, sid, roles, authorities, refreshJti, amr.options()...)
	if err != nil {
		return nil, err
	}
	// On a refresh this runs AFTER the old token was claimed, so a signing or Put failure
	// here still consumes it. That is accepted: it is rare, and it fails toward signing in
	// again rather than toward replay. Putting the new jti before claiming the old one
	// would close it, at the price of two live tokens for one session.
	if _, err := m.refreshKV.Put(refreshJti, []byte(email)); err != nil {
		return nil, err
	}
	return &TokenPair{AccessToken: access.Token, RefreshToken: refresh.Token, ExpiresAt: access.ExpiresAt}, nil
}

// seed runs startup seeding under a single distributed lock so replicas seed
// exactly once. It always keeps the built-in `viewer` tenant role in sync with
// the code (idempotent upsert), and — only on first startup, when no identity
// exists — creates the bootstrap superuser. The bootstrap is tenant-less (ADR-033
// phase 4): no scaffold tenant or membership is created; the superuser lands in
// the admin console and creates the first tenant there. A convenience
// `tenant-admin` tenant role is also seeded so the admin has a full-authority
// role to assign.
func (m *Manager) seed(ctx context.Context) error {
	return m.locker.WithLock(ctx, m.ms.FunctionalArea, func(ctx context.Context) error {
		// Re-sync the read-only `viewer` baseline role from viewerAuthorities so
		// the catalog always reflects the current code.
		if err := m.iam.EnsureRole(ctx, iam.ScopeTenant, iam.ViewerRoleToken, "Viewer", viewerAuthorities); err != nil {
			return err
		}

		// Re-sync configured OAuth clients on every boot (idempotent upsert) —
		// independent of the identity count below, so a redeploy re-provisions a
		// bootstrap client (e.g. Grafana SSO) with its freshly-minted secret hash.
		if err := m.seedOAuthClients(ctx); err != nil {
			return err
		}

		n, err := m.iam.CountIdentities(ctx)
		if err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		// 🔴 NO PASSWORD, NO SUPERUSER — and no stand-in either. This is the only point
		// at which the seed password is needed, so it is the only point at which its
		// absence is an error: an instance whose superuser already exists starts without
		// one. A default here would be the same credential on every instance ever built,
		// holding authority `*`, which is what this refusal replaced.
		// Blank includes whitespace-only: a hand-made Secret holding a newline is no
		// more a password than an absent one, and seeding it would be a credential
		// anyone could guess.
		if strings.TrimSpace(m.bootstrap.SuperuserPassword) == "" {
			return ErrNoSuperuserSeedPassword
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(m.bootstrap.SuperuserPassword), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		email, err := normalizeEmail(m.bootstrap.SuperuserEmail)
		if err != nil {
			return fmt.Errorf("auth.superuserEmail: %w", err)
		}
		all := []string{string(auth.AuthorityAll)}
		if err := m.iam.SeedSuperuser(ctx, email, string(hash), all, all); err != nil {
			return err
		}
		// The password is never logged, not even in part.
		log.Info().Str("email", email).
			Msg("Seeded superuser (system role=superuser, authority=*) from the supplied seed password.")
		return nil
	})
}

// seedOAuthClients reconciles each configured bootstrap OAuth client (ADR-047).
// Config is the source of truth for the provisioned fields (redirect URIs, scopes,
// secret hash): a missing client is created (enabled), an existing one is re-synced
// ONLY when one of those fields drifted. It deliberately never rewrites `enabled`
// after creation — an admin who disables a compromised seeded client must not be
// overridden on the next boot — and it writes nothing on a steady-state boot, so a
// rollout does not spew phantom audit rows. The secret arrives pre-hashed; nothing
// here handles cleartext.
func (m *Manager) seedOAuthClients(ctx context.Context) error {
	for _, sc := range m.bootstrap.SeedClients {
		existing, err := m.iam.OAuthClientByClientId(ctx, sc.ClientId)
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			if err := m.iam.CreateOAuthClient(ctx, &iam.OAuthClient{
				ClientId:     sc.ClientId,
				RedirectURIs: sc.RedirectURIs,
				Scopes:       sc.Scopes,
				SecretHash:   sc.SecretHash,
				Enabled:      true,
			}); err != nil {
				return fmt.Errorf("seed oauth client %q: %w", sc.ClientId, err)
			}
			log.Info().Str("clientId", sc.ClientId).Bool("confidential", sc.SecretHash != "").
				Msg("Seeded OAuth client from config")
		case err != nil:
			return fmt.Errorf("seed oauth client %q: %w", sc.ClientId, err)
		default:
			if provisionedFieldsMatch(existing, sc) {
				continue // in sync — no write, no audit row
			}
			existing.RedirectURIs = sc.RedirectURIs
			existing.Scopes = sc.Scopes
			existing.SecretHash = sc.SecretHash
			if err := m.iam.UpdateOAuthClientProvisioned(ctx, existing); err != nil {
				return fmt.Errorf("re-sync oauth client %q: %w", sc.ClientId, err)
			}
			log.Info().Str("clientId", sc.ClientId).Msg("Re-synced OAuth client from config")
		}
	}
	return nil
}

// provisionedFieldsMatch reports whether an existing client already matches the
// config-managed fields of a seed entry (secret hash + redirect URIs + scopes), so
// the reconcile skips a no-op write. `enabled` is intentionally NOT compared — it is
// runtime-owned after creation.
func provisionedFieldsMatch(existing *iam.OAuthClient, sc SeedOAuthClient) bool {
	return existing.SecretHash == sc.SecretHash &&
		stringSlicesEqual(existing.RedirectURIs, sc.RedirectURIs) &&
		stringSlicesEqual(existing.Scopes, sc.Scopes)
}

// stringSlicesEqual reports order-sensitive slice equality (redirect URIs and scopes
// are exact-match allowlists, so order is not normalized).
func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ErrEmailInvalid refuses an email that is not a well-formed address (including one whose
// domain is not valid IDNA). It is emailaddr.ErrInvalid, the error the one canonical form
// returns.
var ErrEmailInvalid = emailaddr.ErrInvalid

// normalizeEmail returns the canonical form of an email (emailaddr.Canonical) so lookups,
// uniqueness and the per-identity session index all agree across spellings. The auth and
// admin paths share that one definition.
func normalizeEmail(e string) (string, error) { return emailaddr.Canonical(e) }

// roleTokens projects roles to their token strings.
func roleTokens(roles []iam.Role) []string {
	out := make([]string, 0, len(roles))
	for _, r := range roles {
		out = append(out, r.Token)
	}
	return out
}

// isSuperuser reports whether the identity holds the superuser system role.
func isSuperuser(id *iam.Identity) bool {
	for _, r := range id.SystemRoles {
		if r.Token == iam.SuperuserRoleToken {
			return true
		}
	}
	return false
}

// findMembership returns the identity's membership in the tenant, or nil.
func findMembership(ms []iam.Membership, tenant string) *iam.Membership {
	for i := range ms {
		if ms[i].TenantId == tenant {
			return &ms[i]
		}
	}
	return nil
}
