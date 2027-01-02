// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package auth provides token and authorization rules.
//
// Pattern: check whether a token could represent a signed-in alarm operator
// Use: IsAlarmOwnerSession
// Replaces: separate token, agent, service account, session and superuser checks in each service
// Example: backend/services/user-management/identity/alarm_owners.go auth.IsAlarmOwnerSession(c)
// Not for: proving live session standing or granting alarm access
package auth

import (
	"slices"
	"strings"

	"github.com/golang-jwt/jwt/v5"
)

// Token type values carried in the "typ" claim. Access tokens authorize
// tenant-scoped data-plane calls; refresh tokens are exchanged at the
// user-management /refresh mutation and never accepted by the request
// middleware. Identity tokens are the instance-scoped tier (ADR-033): they carry
// no tenant, carry the subject's *system* authorities, and authorize the admin
// API + the tenant-selection exchange — the data-plane validator rejects them
// precisely because they have no tenant claim.
// Service tokens (ADR-044 amendment) are the instance-scoped *machine* tier: a
// short-lived credential one service presents on a synchronous cross-service call
// (core/svcclient). Like an identity token they carry no tenant — a service acts
// across tenants on the platform's behalf and passes the tenant explicitly — but
// they carry the caller's requested authorities so the callee still gates each
// operation. They are minted only by user-management, only on presentation of the
// shared service secret, so a client cannot obtain one.
const (
	TokenTypeAccess   = "access"
	TokenTypeRefresh  = "refresh"
	TokenTypeIdentity = "identity"
	TokenTypeService  = "service"
)

// Claims is the DeviceChain JWT payload (ADR-008). The Tenant claim is the
// authoritative source of request tenancy, replacing the temporary trusted
// X-DC-Tenant gateway header: a verified token's tenant cannot be forged by a
// client because the signature covers it.
type Claims struct {
	// Tenant is the tenant the subject is acting within. Stamped into the
	// request context (core.WithTenant) so the fail-closed DB scope applies.
	Tenant string `json:"tenant"`
	// Username is the human-readable subject identifier (mirrors sub).
	Username string `json:"username"`
	// Email is the global identity's email (ADR-033). Carried on identity tokens
	// (and tenant tokens minted from one) as the stable cross-tenant principal id.
	Email string `json:"email,omitempty"`
	// ActingAsSuperuser (the "sudo" claim) marks a token whose subject holds the
	// superuser system role — set on ANY tenant/OAuth token minted for a superuser,
	// whether or not they are a member of the selected tenant (its most visible use
	// is the break-glass case of a superuser entering a non-member tenant). Derived
	// from a fresh isSuperuser() DB lookup at every mint, so a revoked role stops
	// propagating at the next mint/refresh. Carried for audit (the log shows a
	// superuser acted, not a phantom tenant-admin) and as the operator/superuser-tier
	// signal a login client reads via userinfo (ADR-047 SSO). It identifies WHO the
	// subject is, not what the token may do — an OAuth scope cap narrows Authorities
	// but deliberately leaves sudo set — so never treat it as an authorization.
	ActingAsSuperuser bool `json:"sudo,omitempty"`
	// Roles are the subject's assigned role names. Carried for display/audit;
	// enforcement is on Authorities, not role names (ADR-008 RBAC).
	Roles []string `json:"roles,omitempty"`
	// Authorities are the subject's effective capabilities — the union of their
	// roles' granted authorities, expanded at token-issue time. Resolvers gate on
	// these (see Authorize); a holder of AuthorityAll ("*") passes ordinary checks.
	// A token minted through the OAuth 2.1 authorization-code flow (ADR-047) carries
	// the *intersection* of the subject's authorities with what the granted Scope
	// permits — never a superset — so an OAuth session cannot exceed its scope even
	// for a subject who holds "*".
	Authorities []string `json:"authorities,omitempty"`
	// Scope is the space-delimited OAuth 2.1 scope set granted to a token minted via
	// the authorization-code flow (ADR-047); empty on every non-OAuth token. It is
	// carried for audit/introspection — enforcement is on Authorities, which are
	// already capped to the scope at issue time. The audience a scoped token is
	// bound to (RFC 8707) rides the standard "aud" registered claim.
	Scope string `json:"scope,omitempty"`
	// ScopeAnchors (the "scp" claim) is the membership's SCOPE (ADR-081): the anchors —
	// "customer:<token>" or "group:<token>", at most MaxScopeAnchors — that bound which of
	// the tenant's device-derived rows the bearer may see. Absent means the whole tenant.
	//
	// 🔴 IT IS NOT Scope, AND THE TWO MUST NEVER BE CONFLATED. Scope above is the OAuth
	// 2.1 scope string, which caps AUTHORITIES (what the bearer may do); this caps ROWS
	// (which of the tenant's records it may do it to). A token can carry both.
	//
	// It rides tenant ACCESS tokens only; Validator.Parse refuses it on a refresh, identity
	// or service token, refuses it beside the superuser marker, and refuses a
	// present-but-malformed or empty list. Read it through ScopeFromContext, never
	// directly: a non-nil list is scoped whatever it holds, and that reading lives in one
	// place.
	ScopeAnchors []string `json:"scp,omitempty"`
	// ClientId is the OAuth 2.1 client the token was minted for (ADR-047 / RFC 9068);
	// empty on non-OAuth tokens. It binds the refresh grant to its client so a token
	// minted for a confidential client can only be refreshed by that same
	// authenticated client — a stolen refresh token is useless without the secret.
	ClientId string `json:"client_id,omitempty"`
	// SessionEpoch (the "sep" claim) is the subject identity's session value at the
	// moment the token was minted. It rides only the two tiers that can be exchanged
	// for new credentials — refresh tokens (tenant and OAuth) and identity tokens —
	// and is never set on an access or service token, so the 15-minute data-plane tier
	// is unchanged by it.
	//
	// It is not a secret: the signature is what makes it trustworthy, and it names
	// nothing but a random value. Only the ISSUING service compares it, against the
	// value currently stored on the identity, whenever a refresh token or identity
	// token is exchanged; a password reset, a disable or a delete changes the stored
	// value and so ends every session minted before it. The data-plane validator
	// never reads it, and nor does the admin plane's identity-token check — a token
	// already issued keeps working there until it expires.
	SessionEpoch SessionEpoch `json:"sep,omitempty"`
	// SessionID (the "sid" claim) names the server-side record of the sign-in this token
	// descends from. It rides identity tokens and
	// refresh tokens (tenant and OAuth). Every refresh chain minted from one sign-in -
	// the first tenant, each tenant switched to, each rotation - carries the sign-in's
	// sid, so ending that record (logout) ends them all at once, where the epoch ends
	// every sign-in of an identity. It names nothing but a random value; only the issuing
	// service looks it up, whenever one of those tokens is exchanged. A token without it
	// is refused rather than treated as an older kind.
	//
	// OAuth and console tenant ACCESS tokens carry it too (WithSessionID), so the audit
	// journal and a gate can name the sign-in a data-plane call descends from. Ordinary
	// calls use it for correlation; approval decisions validate the named sign-in. An
	// access token minted before its binding existed reads as "session unknown", never
	// as a match (SameSession).
	SessionID SessionID `json:"sid,omitempty"`
	// Amr (the "amr" claim, RFC 8176) records how the sign-in this token descends from
	// authenticated: ["pwd"], ["pwd","otp","mfa"] or ["pwd","mfa"] (a recovery code). It
	// rides the tiers a sign-in session mints (access, refresh, identity) and is never
	// retroactive: it is written from the session record at mint time, so a refresh keeps
	// the sign-in's value. Validator.Parse refuses it on a service token and on a service
	// account's token. Read it through Mfa, never by indexing.
	Amr []string `json:"amr,omitempty"`
	// MfaTime (the "mfa_time" claim) is when this token's sign-in last VERIFIED a second factor:
	// the TOTP code or recovery code that completed the sign-in, or a later step-up. It is written
	// from the session record at mint time, exactly as Amr is, so a refresh copies it unchanged and
	// a token's own issue time never counts as freshness. Only a new factor verification advances
	// it. It rides only beside an amr that proves a second factor; Validator.Parse refuses it
	// anywhere else. Read it through StepUpFresh, never directly.
	MfaTime *jwt.NumericDate `json:"mfa_time,omitempty"`
	// TokenType distinguishes access from refresh tokens (see TokenType*).
	TokenType string `json:"typ"`
	// Readiness is signed only by user-management's in-process evidence issuer.
	Readiness *ReadinessBinding `json:"control_readiness,omitempty"`

	jwt.RegisteredClaims
}

// ReadinessBinding limits an evidence credential to one tenant and writer pod.
type ReadinessBinding struct {
	Tenant    string `json:"tenant"`
	Area      string `json:"area"`
	WriterUID string `json:"writer_uid"`
}

const ReadinessCaller = "user-management-control-readiness"

// SessionEpoch is an identity's session value as carried on a token (see
// Claims.SessionEpoch). A distinct type rather than a bare string so an epoch can
// never be passed where the positional tenant, email or jti strings of the issue
// methods are expected, or the other way round.
type SessionEpoch string

// SessionID names one sign-in's server-side record (see Claims.SessionID). A distinct
// type for the same reason as SessionEpoch: it must never be passed where the issue
// methods' positional strings are expected.
type SessionID string

// HasAuthority reports whether the claims grant the required authority. A subject holding
// the super-authority AuthorityAll ("*") passes checks for ordinary authorities.
//
// 🔴 IT IS NOT AN AUTHORIZATION. It answers "does the token name this authority?" and
// nothing else: not the tier (ADR-065), and not the scope (ADR-081). Gate on Authorize,
// AuthorizeAny, AuthorizeScoped or AuthorizeCatalogue — a gate written on HasAuthority
// admits a scoped member to an operation that refuses every scoped caller elsewhere.
//
// 🔴 "*" NEVER SATISFIES A PROPOSAL AUTHORITY. A proposal authority is held only when a token
// literally carries it, which only DeriveProposalAuthorities puts there; a console token whose
// subject holds "*" is a human acting directly, not an agent asking, and must not pass a gate that
// exists for agents. Any ":propose"-shaped string is treated this way, defined or not.
func (c *Claims) HasAuthority(required Authority) bool {
	if IsDiagnosticAuthority(string(required)) {
		return c.IsPersonalSession() && !scopeOf(c).IsScoped() && slices.Contains(c.Authorities, string(required))
	}
	if IsDelegatedAlarmAckAuthority(string(required)) {
		// These tenant role grants are explicit and usable only on a person's own console token.
		return c.TokenType == TokenTypeAccess && !c.ActingAsSuperuser && !IsAgentOrigin(c) &&
			!strings.HasPrefix(c.Username, ServiceAccountSubjectPrefix) && !strings.HasPrefix(c.Subject, ServiceAccountSubjectPrefix) &&
			slices.Contains(c.Authorities, string(required))
	}
	proposal := looksLikeProposal(string(required))
	for _, held := range c.Authorities {
		if (held == string(AuthorityAll) && !proposal) || held == string(required) {
			return true
		}
	}
	return false
}

// IsAlarmOwnerSession checks the local claims required for alarm ownership.
// User-management also verifies the live session and tenant membership.
func IsAlarmOwnerSession(c *Claims) bool { return c.IsPersonalSession() }

// IsPersonalSession checks the local claims for a person's own console sign-in.
// The caller still needs live session standing.
func (c *Claims) IsPersonalSession() bool {
	return c != nil && c.TokenType == TokenTypeAccess && !c.ActingAsSuperuser && !IsAgentOrigin(c) &&
		c.Username != "" && c.SessionID != "" && !strings.HasPrefix(c.Username, ServiceAccountSubjectPrefix) &&
		!strings.HasPrefix(c.Subject, ServiceAccountSubjectPrefix)
}
