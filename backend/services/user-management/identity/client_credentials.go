// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/sourcelimit"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// The OAuth 2.1 client_credentials grant (RFC 6749 §4.4), for a tenant's SERVICE ACCOUNTS:
// an integration presents its client id and secret and receives an ordinary short-lived
// tenant access token, with no person's refresh token anywhere in the chain.
//
// 🔑 THE GRANT TYPE DECIDES WHICH PRINCIPAL AUTHENTICATES. A client_credentials request is
// authenticated against iam_service_accounts and nothing else, and every other grant against
// iam_oauth_clients and nothing else — so an operator's OAuth client can never obtain a token
// on this grant, an account can never be used to redeem a code, and no client-id prefix or
// reserved-name list has to keep the two apart.
//
// What the token carries is decided here, from the account as stored now: its tenant (a
// request cannot name another), its roles' authorities (no viewer baseline), its scope as
// "scp", and — when a resource indicator was sent — the RFC 8707 audience. There is no
// refresh token: the account mints again, and every mint re-reads the account, so a disable,
// a role change or the end of a secret's overlap reaches the next token. One already issued
// lives the scoped access lifetime, five minutes.

// errInvalidTarget is RFC 8707 §2's error for a resource indicator the AS refuses.
func errInvalidTarget(desc string) *oauthError {
	return &oauthError{Code: "invalid_target", Desc: desc, Status: http.StatusBadRequest}
}

// errClientAuthFailed is the ONE answer for every authentication failure of this grant —
// unknown client, wrong secret, expired secret, disabled account — so a caller cannot probe
// which of them it hit.
func errClientAuthFailed() *oauthError { return errInvalidClient("client authentication failed") }

// The token endpoint's client_credentials limits, in-process per replica (the beginSso
// shape, sso_limiter.go):
//
//   - every ATTEMPT charges its source BEFORE the secret is compared, which bounds what one
//     sender can make the endpoint do — the compare is unthrottled per principal
//     (CredentialPolicies says why). An IPv6 source is keyed by its /64, the block one
//     subscriber is routinely given, so walking addresses inside it buys nothing;
//   - an attempt from a source that has not minted recently also charges a GLOBAL bucket,
//     which bounds a sender who varies the source. A source that HAS minted recently (a
//     running integration) is exempt from it: the global bucket is shared by every tenant,
//     so charging it for everyone would let a stranger who sprays from enough addresses
//     hold every tenant's integrations at the limit without knowing a single client id;
//   - every AUTHENTICATED mint charges the account's own bucket, which bounds a runaway
//     integration without letting a stranger who knows its client id starve it: failed
//     attempts never touch that bucket.
var (
	serviceAccountAttemptLimits = sourcelimit.Limits{
		Burst: 20, Every: 3 * time.Second, MaxKeys: 10000,
	}
	// serviceAccountGlobalLimits is one bucket (a single key) for attempts from sources
	// with no recent mint.
	serviceAccountGlobalLimits = sourcelimit.Limits{
		Burst: 200, Every: 100 * time.Millisecond, MaxKeys: 1,
	}
	serviceAccountMintLimits = sourcelimit.Limits{
		Burst: 10, Every: 30 * time.Second, MaxKeys: 10000,
	}
)

// serviceAccountTrustedSourceTTL is how long a source that minted stays exempt from the
// global bucket. Longer than a token's lifetime, so an integration that mints once per
// token stays exempt for as long as it keeps running.
const serviceAccountTrustedSourceTTL = time.Hour

// trustedSources remembers which sources minted recently. The zero value is ready to use.
type trustedSources struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

// trustedSourcesMax bounds the map; past it, entries that have aged out are dropped, and if
// that frees nothing the map is cleared — forgetting only ever puts a source back under the
// global bucket.
const trustedSourcesMax = 10000

func (t *trustedSources) has(key string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	at, ok := t.seen[key]
	return ok && now.Sub(at) < serviceAccountTrustedSourceTTL
}

func (t *trustedSources) mark(key string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.seen == nil {
		t.seen = map[string]time.Time{}
	}
	if _, ok := t.seen[key]; !ok && len(t.seen) >= trustedSourcesMax {
		for k, at := range t.seen {
			if now.Sub(at) >= serviceAccountTrustedSourceTTL {
				delete(t.seen, k)
			}
		}
		if len(t.seen) >= trustedSourcesMax {
			t.seen = map[string]time.Time{}
		}
	}
	t.seen[key] = now
}

// errSlowDown is the rate-limit refusal: HTTP 429 with a Retry-After of at least one
// second (the header counts whole seconds, so a sub-second refill rounds up rather than
// down to no header at all).
func errSlowDown(retryAfter time.Duration) *oauthError {
	secs := int((retryAfter + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	return &oauthError{Code: "slow_down", Desc: "too many token requests; retry later",
		Status: http.StatusTooManyRequests, RetryAfter: secs}
}

// maxResourceLen bounds a resource indicator.
const maxResourceLen = 2048

// ClientCredentialsRequest is a parsed client_credentials token request.
type ClientCredentialsRequest struct {
	ClientID  string
	Secret    string
	Presented bool
	Scope     string
	Resources []string
	// Source is the request's source address, the attempt limiter's key.
	Source string
}

// ValidateResource checks an RFC 8707 resource indicator: an absolute URI with no fragment,
// https — or http for a loopback host only, the carve-out redirect URIs have.
func ValidateResource(resource string) error {
	if len(resource) > maxResourceLen {
		return errInvalidTarget("resource is too long")
	}
	u, err := url.Parse(resource)
	if err != nil || !u.IsAbs() || u.Host == "" || u.Fragment != "" || strings.Contains(resource, "#") {
		return errInvalidTarget("resource must be an absolute URI without a fragment")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if h := u.Hostname(); h != "localhost" && h != "127.0.0.1" && h != "::1" {
			return errInvalidTarget("resource must use https")
		}
	default:
		return errInvalidTarget("resource must use https")
	}
	return nil
}

// ClientCredentials implements the client_credentials grant for a service account. Every
// authentication failure is the same invalid_client after the same work — one keyed
// compare, against the account's live secret whose hint the presented secret matches, or
// against the kind's dummy — so an unknown client, a disabled account, an expired secret
// and a wrong secret cannot be told apart by answer or by cost.
func (m *Manager) ClientCredentials(ctx context.Context, req ClientCredentialsRequest) (*OAuthTokens, error) {
	if m.providerOnly {
		return nil, errInstanceOnly
	}
	source := sourcelimit.SourceKey(req.Source)
	if !m.saAttempts.Allow(source) {
		return nil, errSlowDown(serviceAccountAttemptLimits.Every)
	}
	if !m.saTrusted.has(source, m.clock()) && !m.saGlobal.Allow("") {
		return nil, errSlowDown(serviceAccountGlobalLimits.Every)
	}
	if req.ClientID == "" || !req.Presented {
		return nil, errInvalidClient("client authentication required")
	}
	if len(req.Resources) > 1 {
		return nil, errInvalidTarget("at most one resource may be requested")
	}
	rp := m.resourcePolicy()
	var audience []string
	// With no resource there is nothing to judge: class none, accepted.
	rc := rp.check("", 0)
	if len(req.Resources) == 1 {
		if err := ValidateResource(req.Resources[0]); err != nil {
			return nil, err
		}
		audience = []string{req.Resources[0]}
		// The allowlist (rule 1), judged here and ACTED ON below, after the secret check: a
		// sender that has not authenticated cannot move the counter, put a client_id of its
		// choosing into the log, or learn anything but the one invalid_client every
		// authentication failure gets. The syntax and multiplicity refusals above are shipped
		// behaviour and stay unconditional.
		rc = rp.check(req.Resources[0], 1)
	}
	var allow, actScopes []string
	if scope := strings.TrimSpace(req.Scope); scope != "" {
		var read []string
		read, actScopes = splitScope(scope)
		if len(actScopes) > 0 && !m.agentActuation {
			return nil, errInvalidScope(errActRefused)
		}
		if len(read) > 0 {
			var err error
			if allow, err = scopeAllowance(strings.Join(read, " ")); err != nil {
				return nil, errInvalidScope(err.Error())
			}
		} else {
			// Only act:* scopes were asked for: the token carries no read authority, exactly as an
			// OAuth grant of only act:* scopes does.
			allow = []string{}
		}
	}

	acct, err := m.iam.ServiceAccountByClientId(ctx, req.ClientID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		log.Error().Err(err).Msg("Could not load a service account at the token endpoint.")
		return nil, errServer(errGrantUnavailable)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		acct = nil
	}
	now := m.clock()
	secret, err := m.checkServiceAccountSecret(ctx, acct, req.ClientID, req.Secret, now)
	if err != nil {
		return nil, err
	}
	// The sender has authenticated: from here the request may be counted, and refused.
	if rc.Refused() {
		rp.record(GrantClientCredentials, acct.ClientId, acct.TenantId, rc)
		return nil, errInvalidTarget(rc.Desc)
	}
	unscoped := unscopedRequest(req.Resources, req.Scope)
	if unscoped && rp.enforceUnscoped {
		rp.metrics.countUnscoped(auth.VerdictRejected)
		return nil, errInvalidScope("specify a scope when requesting a resource")
	}
	if !m.saMints.Allow(acct.ClientId) {
		return nil, errSlowDown(serviceAccountMintLimits.Every)
	}

	t, err := m.iam.TenantByToken(ctx, acct.TenantId)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return nil, errInvalidGrant("tenant access denied")
	case err != nil:
		log.Error().Err(err).Msg("Could not load a service account's tenant at the token endpoint.")
		return nil, errServer(errGrantUnavailable)
	case t.PurgeState.Deleted() || !t.Enabled:
		return nil, errInvalidGrant("tenant access denied")
	}

	scope := auth.Scope{}
	if acct.IsScoped() {
		if scope, err = auth.NewScope(acct.Scope); err != nil {
			log.Error().Err(err).Str("tenant", acct.TenantId).Uint("serviceAccount", acct.ID).
				Msg("A service account's stored scope does not parse; it is refused rather than minted unscoped.")
			return nil, errInvalidGrant("tenant access denied")
		}
	}
	authorities, oerr := m.serviceAccountAuthorities(ctx, acct, scope.IsScoped(), allow, actScopes)
	if oerr != nil {
		return nil, oerr
	}

	m.mu.RLock()
	issuer := m.issuer
	m.mu.RUnlock()
	subject := auth.ServiceAccountSubject(acct.Token)
	access, err := issuer.IssueServiceAccountAccess(acct.TenantId, subject, roleTokens(acct.Roles), authorities,
		strings.TrimSpace(req.Scope), audience, scope, acct.ClientId, uuid.NewString())
	if err != nil {
		return nil, errServer(err.Error())
	}
	if err := m.iam.TouchServiceAccountSecret(ctx, secret.ID, now); err != nil {
		log.Warn().Err(err).Msg("Could not record a service account secret's last use.")
	}
	m.saTrusted.mark(source, now)
	// Only count observed requests once the token is minted.
	rp.record(GrantClientCredentials, acct.ClientId, acct.TenantId, rc)
	if unscoped {
		rp.recordUnscoped(acct.ClientId, acct.TenantId)
	}
	m.recordAuth(ctx, rdb.AuditOpServiceAccountToken, subject, acct.TenantId)
	return &OAuthTokens{
		AccessToken: access.Token,
		Scope:       strings.TrimSpace(req.Scope),
		ExpiresIn:   expiresInSeconds(access.ExpiresAt, time.Now()),
	}, nil
}

// checkServiceAccountSecret authenticates a presented secret for acct (nil when the client
// id names no account), returning the secret row that matched.
//
// The candidate is the live secret whose hint — its last four characters, which the console
// shows — the presented secret ends with: at most two secrets are ever live, and the hint
// picks the one to compare without comparing twice. A disabled account, an unknown one, an
// expired secret or a hint that matches nothing compares against the dummy instead, which
// costs the same and never matches.
func (m *Manager) checkServiceAccountSecret(ctx context.Context, acct *iam.ServiceAccount, clientID, presented string, now time.Time) (*iam.ServiceAccountSecret, error) {
	if m.credentials == nil {
		return nil, errNoCredentialChecker
	}
	var candidates []*iam.ServiceAccountSecret
	tenant := ""
	if acct != nil && acct.Enabled {
		tenant = acct.TenantId
		for i := range acct.Secrets {
			s := &acct.Secrets[i]
			if s.Live(now) && s.Hint != "" && strings.HasSuffix(presented, s.Hint) {
				candidates = append(candidates, s)
			}
		}
	}
	principal := credential.Principal{Kind: credential.KindServiceAccount, ID: clientID, Tenant: tenant}
	if len(candidates) == 0 {
		err := m.credentials.Check(ctx, principal, presented, func(context.Context) (string, error) { return "", nil })
		return nil, serviceAccountCheckResult(err)
	}
	// Two live secrets sharing a hint is a one-in-sixteen-million coincidence; each is tried
	// in turn rather than leaving the older one unusable for its overlap.
	for _, c := range candidates {
		err := m.credentials.Check(ctx, principal, presented, func(context.Context) (string, error) { return c.Digest, nil })
		if err == nil {
			return c, nil
		}
		if !errors.Is(err, credential.ErrMismatch) {
			return nil, serviceAccountCheckResult(err)
		}
	}
	return nil, errClientAuthFailed()
}

// serviceAccountCheckResult maps a failed check: a mismatch is the one invalid_client; any
// other error (the request budget, an unavailable store should the policy ever change) is a
// server_error, loud rather than mistaken for a wrong secret.
func serviceAccountCheckResult(err error) error {
	if err == nil || errors.Is(err, credential.ErrMismatch) {
		return errClientAuthFailed()
	}
	log.Warn().Err(err).Msg("A service account secret could not be checked.")
	return errServer(errGrantUnavailable)
}

// TokenEndpoint is the absolute URL of this instance's OAuth token endpoint, where a service
// account obtains its tokens, or "" when the instance has no OAuth issuer and so serves none.
func (m *Manager) TokenEndpoint() string {
	if m.issuerUrl == "" {
		return ""
	}
	return m.issuerUrl + TokenPath
}

// serviceAccountAuthorities is what an account's token carries.
//
// An ordinary account: its roles' authorities, capped to the read scopes when any were requested.
// It may not ask for an act:* scope: it holds raw writes, and a proposal authority beside them
// would mean nothing.
//
// 🔴 An AGENT account (the immutable flag) never carries a raw write. Its token holds read
// authorities only (its roles' reads, capped to the requested read scopes, or to every read scope
// when none was asked for) plus, when act:* scopes are requested AND admitted (admitActScopes),
// the proposal authorities DERIVED from its roles' writes. The admission is the same one an OAuth
// grant passes, read now: the instance flag, the operator's suspension, and the tenant's published
// policy enabling actuation and listing this account's client id.
func (m *Manager) serviceAccountAuthorities(ctx context.Context, acct *iam.ServiceAccount, scoped bool, allow, actScopes []string) ([]string, *oauthError) {
	roleAuthorities := acct.Authorities()
	if !acct.Agent {
		if len(actScopes) > 0 {
			return nil, errInvalidScope(errActRefused)
		}
		// The tenant's serviceAccounts.agentFlagRequiredFor, applied to the roles as they are NOW:
		// a role edited after the account was created can make it hold a listed authority, and
		// the checks at creation and at access changes cannot see that. A store error, or a
		// published policy that cannot be read, refuses the mint (see requiredAgentFlags).
		required, err := requiredAgentFlags(ctx, m.iam, acct.TenantId)
		if err != nil {
			log.Error().Err(err).Msg("Could not read the agent policy to check a service account mint; refused.")
			return nil, errServer(errGrantUnavailable)
		}
		for _, r := range required {
			if slices.Contains(roleAuthorities, r) || slices.Contains(roleAuthorities, string(auth.AuthorityAll)) {
				return nil, errInvalidGrant("this tenant requires a service account holding " + r + " to be an agent account")
			}
		}
		if allow != nil {
			return auth.IntersectAuthorities(roleAuthorities, allow), nil
		}
		// An uncapped machine grant still carries only machine-eligible authorities.
		return slices.DeleteFunc(roleAuthorities, auth.IsDelegatedAlarmAckAuthority), nil
	}
	if allow == nil {
		var err error
		if allow, err = scopeAllowance(strings.Join(auth.SupportedScopes, " ")); err != nil {
			return nil, errServer(err.Error())
		}
	}
	out := auth.IntersectAuthorities(roleAuthorities, allow)
	if len(actScopes) == 0 {
		return out, nil
	}
	if oerr := m.admitActScopes(ctx, acct.TenantId, acct.ClientId, strings.Join(actScopes, " "), false, true); oerr != nil {
		return nil, oerr
	}
	ceiling, err := actCeiling(actScopes)
	if err != nil {
		return nil, errInvalidScope(err.Error())
	}
	return unionStrings(out, auth.DeriveProposalAuthorities(roleAuthorities, ceiling, scoped)), nil
}
