// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/google/uuid"
	nats "github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// A SIGN-IN SESSION is the server-side record of one successful login. Its id (the "sid"
// claim) rides the identity token and every refresh token minted from it -- the first
// tenant, each tenant switched to, each rotation, and any OAuth grant authorized from
// it -- so deleting the record (Logout) ends every chain of that sign-in at once, while
// another sign-in of the same identity is untouched. The session epoch stays the
// per-identity switch ("sign out everywhere": password reset, disable, delete).
//
// The record lives in the refresh-token KV bucket under a key no token id can take
// (jtis are bare UUIDs), so it shares that bucket's lifetime: a sign-in lasts at most
// the refresh TTL, after which the identity signs in again.

// sessionKeyPrefix keeps session records apart from refresh jtis in the shared bucket.
const sessionKeyPrefix = "sid."

func sessionKey(sid auth.SessionID) string { return sessionKeyPrefix + string(sid) }

// A sign-in record is keyed by its sid, which a token carries but an administrator does not
// know. "Sign this person out everywhere" starts from an email, so each sign-in also writes
// an INDEX entry, sidx.<hash of the email>.<sid>, and revoking lists the entries under the
// email's prefix with a filtered watch. One key per (identity, sign-in) rather than one
// list per identity on purpose: a list needs a read-modify-write that two concurrent
// sign-ins would race on, while a key per sign-in needs only a put, and the bucket's own
// expiry removes it with the record it points at. The hash keeps the email, which is not a
// legal key, out of the key space.
const sessionIndexPrefix = "sidx."

func sessionIndexPattern(email string) string { return sessionIndexPrefix + emailKey(email) + ".*" }

func sessionIndexKey(email string, sid auth.SessionID) string {
	return sessionIndexPrefix + emailKey(email) + "." + string(sid)
}

func emailKey(email string) string {
	sum := sha256.Sum256([]byte(email))
	return hex.EncodeToString(sum[:])
}

// Sign-in methods a session record carries.
const (
	// SessionMethodPassword is a sign-in that compared a password.
	SessionMethodPassword = "password"
	// SessionMethodSso is a sign-in vouched for by an external identity provider.
	SessionMethodSso = "sso"
)

// sessionRecord is what a sign-in's KV entry holds. Email names the owner. Method says how
// the person proved who they are, and for a single sign-on the connection it came through
// and the moment OUR callback accepted it (Anchor: never the provider's optional
// auth_time, which a provider may omit or backdate).
type sessionRecord struct {
	// Epoch is the identity's session epoch this sign-in was STARTED under: the epoch every
	// token minted from it carries. A proposal's standing compares it with the identity's
	// epoch NOW, because ending the sign-in's record after a rotation (password reset, MFA
	// reset or disable, enrolment, identity disable) is best-effort while the rotation itself
	// is a database write. Every rotation path starts a NEW sign-in for whoever continues, so
	// no sid ever legitimately moves to a new epoch. A record written before this field
	// existed has none, and reads as ended wherever the epoch is checked.
	Epoch          string      `json:"epoch,omitempty"`
	Email          string      `json:"email"`
	Method         string      `json:"method"`
	ConnectionID   uint        `json:"connection_id,omitempty"`
	ConnectionKind iam.IdpKind `json:"connection_kind,omitempty"`
	// LinkID is the identity link a SINGLE SIGN-ON rested on: the row, not the connection.
	// Unlinking deletes that row and linking again creates another, so the sign-ins the
	// removed link admitted stay ended even if the identity is relinked on the same
	// connection, to the same external account or another. Zero for a password sign-in and
	// for a single sign-on recorded by v1.14, which is admitted only on a link that
	// predates the callback and within the session ceiling. An instance can finish
	// upgrading to v1.15 and start its v1.16 rollout while such a session is still live.
	LinkID uint      `json:"link_id,omitempty"`
	Anchor time.Time `json:"anchor"`
	// Ends is when a SAML provider said that its own session ends. Nothing is exchanged for
	// this session after it, and no token minted from it expires later (signIn).
	Ends *time.Time `json:"ends,omitempty"`
	// SamlKey is the digest of the key that signed the assertion a SAML sign-in rests on. The
	// session ends when that key is retired, whatever other keys the connection trusts.
	SamlKey string `json:"saml_key,omitempty"`
	// Amr is how a PASSWORD sign-in proved who the person is (auth.AmrPasswordOnly,
	// AmrPasswordOTP, AmrPasswordRecovery). Written by startSession and advanced by StepUp,
	// every token minted from this sign-in takes its "amr" claim from HERE and nowhere else: never
	// from a token the caller presented, which a forged or older refresh token could
	// overstate. A record written by a build that predates it has none and reads as no
	// second factor, so a tenant that requires one refuses it. A single sign-on records none.
	Amr []string `json:"amr,omitempty"`
	// MfaAt is when this sign-in last VERIFIED a second factor: the code that completed it. Every
	// token minted from the sign-in carries it as "mfa_time", copied unchanged through every
	// refresh until StepUp advances it. A step-up check reads when a person presented a factor,
	// rather than when a token was minted. Nil when the sign-in presented none, and for a record
	// written before it existed, which reads as "no recent factor".
	MfaAt *time.Time `json:"mfa_at,omitempty"`
}

// signIn is what a minted token takes from its sign-in's RECORD, and from nothing a credential
// carries: the amr, the second-factor time, and the moment the sign-in was accepted.
type signIn struct {
	amr    []string
	mfaAt  *time.Time
	anchor time.Time
	// ends is when the provider ends its session, nil if it did not say.
	ends *time.Time
}

// bound keeps a token from outliving the provider's session.
func (s *signIn) bound() []auth.MintOption {
	if s.ends == nil {
		return nil
	}
	return []auth.MintOption{auth.WithNotAfter(*s.ends)}
}

// options are the mint options that stamp the sign-in's facts on a token.
func (s *signIn) options() []auth.MintOption {
	if s == nil {
		return nil
	}
	opts := append(amrOptions(s.amr), s.bound()...)
	if s.mfaAt != nil && slices.Contains(s.amr, auth.AmrMFA) {
		opts = append(opts, auth.WithMfaTime(*s.mfaAt))
	}
	return opts
}

// oauthOptions are the sign-in facts an OAuth (third-party client) token carries: the amr, and
// the moment past which it may not live.
//
// 🔴 NEVER mfa_time. When the person last presented a second factor is a fact about the person's
// own console session; a token handed to a third-party client must not carry it, and a step-up
// never accepts an agent-origin token anyway (auth.StepUpFresh).
func (s *signIn) oauthOptions() []auth.MintOption {
	if s == nil {
		return nil
	}
	return append(amrOptions(s.amr), s.bound()...)
}

func (r *sessionRecord) signIn() *signIn {
	return &signIn{amr: r.Amr, mfaAt: r.MfaAt, anchor: r.Anchor, ends: r.Ends}
}

// secondFactor reports whether the sign-in passed a second factor.
func (r *sessionRecord) secondFactor() bool { return slices.Contains(r.Amr, auth.AmrMFA) }

// startSession records a new password sign-in for email and returns its id. amr is what the
// sign-in presented: the password alone, or with a code (see sessionRecord.Amr).
func (m *Manager) startSession(email string, epoch string, amr []string) (auth.SessionID, error) {
	rec := sessionRecord{Email: email, Epoch: epoch, Method: SessionMethodPassword, Anchor: time.Now().UTC(), Amr: amr}
	if slices.Contains(amr, auth.AmrMFA) {
		// The factor was verified by the very step that is starting this session.
		at := rec.Anchor
		rec.MfaAt = &at
	}
	return m.putSession(rec)
}

// startSsoSession records a new single sign-on for email through conn and the link it rests
// on, anchored at the moment the callback accepted it. saml is what a SAML sign-in rests on
// besides, nil for any other.
func (m *Manager) startSsoSession(email string, epoch string, conn *iam.IdpConnection, link *iam.IdentityLink, anchor time.Time, saml *samlCode) (auth.SessionID, error) {
	rec := sessionRecord{
		Email: email, Epoch: epoch, Method: SessionMethodSso,
		ConnectionID: conn.ID, ConnectionKind: conn.Kind, LinkID: link.ID, Anchor: anchor.UTC(),
	}
	if saml != nil {
		rec.Ends, rec.SamlKey = saml.SessionEnds, saml.KeyDigest
	}
	return m.putSession(rec)
}

// discardSession removes a session record this request just wrote and its index entry, for a
// sign-in refused after the record was written: a record no token was ever minted from must not
// be left for "sign out everywhere" to count. Best effort; both expire with the bucket.
func (m *Manager) discardSession(email string, sid auth.SessionID) {
	for _, key := range []string{sessionIndexKey(email, sid), sessionKey(sid)} {
		if err := m.refreshKV.Delete(key); err != nil && !errors.Is(err, nats.ErrKeyNotFound) {
			log.Warn().Err(err).Msg("A refused sign-in could not remove the session record it wrote; it expires with the bucket.")
		}
	}
}

func (m *Manager) putSession(rec sessionRecord) (auth.SessionID, error) {
	b, err := json.Marshal(rec)
	if err != nil {
		return "", err
	}
	sid := auth.SessionID(uuid.NewString())
	if _, err := m.refreshKV.Put(sessionKey(sid), b); err != nil {
		return "", err
	}
	// The index is written AFTER the record and the sign-in is refused if it cannot be: a
	// session that "sign out everywhere" could not find would be one it could not end.
	if _, err := m.refreshKV.Put(sessionIndexKey(rec.Email, sid), []byte(sid)); err != nil {
		if derr := m.refreshKV.Delete(sessionKey(sid)); derr != nil && !errors.Is(derr, nats.ErrKeyNotFound) {
			log.Warn().Err(derr).Msg("A sign-in whose index entry could not be written left its record behind; it expires with the bucket.")
		}
		return "", err
	}
	return sid, nil
}

// loadSession is the ONE check that a credential's sign-in is still open, and it hands back
// the record so the admission rules can read what kind of sign-in it is. It is called from
// sessionIdentity, which every exchange of a previously issued credential (refresh, tenant
// selection, membership read, authorization code issue and redemption, OAuth refresh)
// already goes through, so no path can skip it.
//
// A credential with no sid is refused, not treated as an older kind: this build
// issues none, and a refused one simply signs in again. A missing or deleted record is
// errSessionEnded; so is one this build cannot read, since a record that cannot be
// interpreted cannot be admitted. A store error is returned as-is so the caller can tell an
// outage (retryable) from a closed session (terminal).
//
// The record is read from the bucket's stream LEADER (leaderReader), never with the store's
// own Get. Get is a direct get, which any replica of the bucket answers, and a follower that
// has not yet applied a sign-out still holds the record: on replicated messaging a session
// ended a moment ago could be read back as open. The leader has every acknowledged write, so
// a sign-out holds on the very next load. A store without a leader read is refused as a
// store error, never read some other way.
func (m *Manager) loadSession(sid auth.SessionID, email string) (*sessionRecord, error) {
	if sid == "" {
		return nil, errSessionEnded
	}
	store, ok := m.refreshKV.(leaderReader)
	if !ok {
		return nil, errNoLeaderRead
	}
	entry, err := store.LeaderGet(sessionKey(sid))
	if err != nil {
		if errors.Is(err, nats.ErrKeyNotFound) {
			return nil, errSessionEnded
		}
		return nil, err
	}
	var rec sessionRecord
	if err := json.Unmarshal(entry.Value(), &rec); err != nil {
		return nil, errSessionEnded
	}
	// The record names its owner; a sid presented with another identity's email is not
	// this sign-in.
	if rec.Email != email {
		return nil, errSessionEnded
	}
	if m.providerOnly {
		// The session loader also gates provider code redemption, which
		// does not go through standingSession. Its KV API has no context.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var count int64
		if err := m.db.DB(core.WithSystemContext(ctx)).Model(&providerAction{}).Where("operation = ? AND principal = ? AND sid_hash = ?", "revoke-session", email, sidHash(string(sid))).Count(&count).Error; err != nil {
			return nil, err
		}
		if count != 0 {
			return nil, errSessionEnded
		}
	}
	// A password sign-in has an absolute lifetime of one refresh TTL from its anchor. The
	// record's own expiry is a per-message KV TTL that any rewrite (a step-up) restarts, so the
	// ceiling is enforced HERE, on every load, and not left to the bucket. Single sign-on
	// carries its own ceiling (admitSsoSession).
	if rec.Method == SessionMethodPassword && !rec.Anchor.IsZero() && m.clock().Sub(rec.Anchor) > m.sessionCeiling() {
		return nil, errSessionEnded
	}
	return &rec, nil
}

// sessionCeiling is the absolute lifetime of a password sign-in.
func (m *Manager) sessionCeiling() time.Duration {
	if m.refreshTTL <= 0 {
		return auth.DefaultRefreshTTL
	}
	return m.refreshTTL
}

// sessionLive reports whether the sign-in a credential names is still open.
func (m *Manager) sessionLive(sid auth.SessionID, email string) error {
	_, err := m.loadSession(sid, email)
	return err
}

// admitTenant decides whether the sign-in sid may be turned into a session in tenant. It is
// the ONE place the sign-in's own terms are applied to a tenant grant, and every path that
// mints one calls it -- tenant selection, refresh, the authorization-code issue, and OAuth
// redemption and refresh (the last through resolveTenantGrant) -- so a rule added here
// cannot be skipped by one of them.
//
// A PASSWORD sign-in is admitted wherever the identity's memberships allow, except into a
// tenant that requires single sign-on (Tenant.SsoEnforced): there it is refused, unless the
// identity is a superuser, who is let through so an identity-provider outage cannot lock the
// operator out, and the entry is audited. This is also what keeps the MCP authorize page's
// password form from reaching an enforced tenant, since consent mints its code through here.
//
// The rules below bind a single sign-on (admitSsoSession):
//
//   - the connection it came through must still exist and be enabled, and the identity must
//     still be linked on it, so deleting or disabling a connection, or unlinking the
//     identity, ends its sessions at their next exchange;
//   - the sign-in must be younger than the connection's session ceiling, counted from the
//     moment OUR callback accepted it and never extended by a refresh;
//   - through a TENANT connection the session reaches only the tenants that connection
//     serves, and never an identity that holds a system role. The second rule is checked
//     here as well as at sign-in because a role granted AFTER the link was made must stop
//     working at once, not at the next sign-in;
//   - through an INSTANCE connection a tenant is entered only by a superuser breaking glass,
//     and each entry is audited with the connection. The operator's identity provider
//     authenticates the operator; it does not give ordinary membership access, which is the
//     tenant's own sign-in to give.
//
// su is whether the identity is a superuser. The denials are errTenantAccessDenied (the
// sign-in is open but may not enter this tenant) and errSessionEnded (it is over).
//
// It returns the sign-in's "amr" (nil for a single sign-on), read from the SESSION RECORD. A
// caller that mints tokens takes the claim from this and from nothing a credential carries.
func (m *Manager) admitTenant(ctx context.Context, sid auth.SessionID, id *iam.Identity, tenant string, su bool) (*signIn, error) {
	rec, err := m.loadSession(sid, id.Email)
	if err != nil {
		return nil, err
	}
	return m.admitTenantRecord(ctx, rec, id, tenant, su)
}

// admitTenantRecord applies admission to a sign-in already loaded by the caller.
func (m *Manager) admitTenantRecord(ctx context.Context, rec *sessionRecord, id *iam.Identity, tenant string, su bool) (*signIn, error) {
	if rec == nil || rec.Email != id.Email {
		return nil, errSessionEnded
	}
	if control.Enforced {
		_, pending, err := m.iam.TenantForTraffic(ctx, tenant)
		if errors.Is(err, gorm.ErrRecordNotFound) || pending {
			return nil, errTenantAccessDenied
		}
		if err != nil {
			return nil, err
		}
	}
	if rec.Method != SessionMethodSso {
		if err := m.admitPasswordSession(ctx, rec, id, tenant, su); err != nil {
			return nil, err
		}
		return rec.signIn(), nil
	}
	// A single sign-on records no amr; its facts are only when it began and must end.
	sso := &signIn{anchor: rec.Anchor, ends: rec.Ends}
	conn, err := m.admitSsoSession(ctx, rec, id)
	if err != nil {
		return nil, err
	}
	switch conn.Kind {
	case iam.IdpKindTenant:
		served, err := m.iam.ConnectionTenants(ctx, conn.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range served {
			if t == tenant {
				return sso, nil
			}
		}
		return nil, errTenantAccessDenied
	case iam.IdpKindInstance:
		if su {
			m.recordAuthLabeled(ctx, rdb.AuditOpSsoBreakGlass, id.Email, tenant, conn.Token)
			return sso, nil
		}
		return nil, errTenantAccessDenied
	}
	// A kind this build does not know is not admitted: fail closed.
	return nil, errSessionEnded
}

// admitPasswordSession applies the tenant's own sign-in requirements to a password sign-in:
// first single sign-on, then a second factor.
//
// The order matters. A superuser is let through single sign-on enforcement (audited) and then
// meets the second-factor rule, which lets them through too (audited): the admin plane is not
// gated on a second factor in v1, so refusing a superuser's tenant entry would protect nothing,
// and it would lock the operator out of the very tenant they need to repair.
func (m *Manager) admitPasswordSession(ctx context.Context, rec *sessionRecord, id *iam.Identity, tenant string, su bool) error {
	// An invitation password enters only the tenants that vouched for it, superuser or not:
	// it is checked first, and nothing below can let it through.
	if err := m.admitInvitedPassword(ctx, id, tenant); err != nil {
		return err
	}
	t, err := m.iam.TenantByToken(ctx, tenant)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// No such tenant: nothing to enforce here. The grant itself refuses a member (and
			// admits a superuser, as it always has).
			return nil
		}
		return err
	}
	if t.SsoEnforced {
		if !su {
			return errSsoRequired
		}
		m.recordAuthLabeled(ctx, rdb.AuditOpSsoEnforcementBypassed, id.Email, tenant, "")
	}
	if t.MfaEffectivelyRequired() && !rec.secondFactor() {
		if su {
			m.recordAuthLabeled(ctx, rdb.AuditOpMfaEnforcementBypassed, id.Email, tenant, "")
			return nil
		}
		return m.mfaRefusal(ctx, id)
	}
	return nil
}

// admitInvitedPassword refuses a password sign-in into a tenant that did not vouch for the
// identity's invitation password (iam.Identity.PasswordFromInvitation).
//
// 🔴 THIS IS THE CROSS-TENANT GUARD. Identities are global by address, and an invitation
// code is held by the administrator who issued it as well as by the person invited. A
// password set through tenant A's code therefore says nothing about who owns the address,
// and tenant B attaching a membership to that address (its own invitation, revoked and
// enabled by hand; an operator adding it; a provider link) must not hand that membership
// to whoever chose the password. The membership is read from the store, never from the
// identity's preloaded list, so a caller that loaded it without memberships is refused,
// not admitted.
func (m *Manager) admitInvitedPassword(ctx context.Context, id *iam.Identity, tenant string) error {
	if !id.PasswordFromInvitation {
		return nil
	}
	mem, err := m.iam.MembershipByIdentityTenant(ctx, id.ID, tenant)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errTenantAccessDenied
		}
		return err
	}
	if !mem.AdmitsInvitedPassword {
		return errTenantAccessDenied
	}
	return nil
}

// mfaRefusal is the refusal of a password sign-in that lacks the second factor a tenant
// requires: errMfaEnrollmentRequired when the identity has no factor to present (it must
// enrol first), errMfaRequired when it has one and this sign-in simply did not use it (it must
// sign in again). Both are errTenantAccessDenied, so every grant point that does not name them
// treats them as the denial it always was.
func (m *Manager) mfaRefusal(ctx context.Context, id *iam.Identity) error {
	_, err := m.iam.ActiveMfaFactorFor(ctx, id.ID)
	switch {
	case err == nil:
		return errMfaRequired
	case errors.Is(err, iam.ErrMfaFactorNotFound):
		return errMfaEnrollmentRequired
	}
	return err
}

// errSsoRequired is admitPasswordSession's refusal. It IS an errTenantAccessDenied, so every
// grant point that does not name it (OAuth redemption and refresh, the authorize step)
// treats it exactly as before; SelectTenant and Refresh turn it into ErrSsoRequired.
var errSsoRequired = fmt.Errorf("%w: the tenant requires single sign-on", errTenantAccessDenied)

// CodeSsoRequired is the GraphQL extension code of ErrSsoRequired.
const CodeSsoRequired = "SSO_REQUIRED"

// SsoRequiredError is the typed refusal of a password session in a tenant that requires
// single sign-on, so a client can send the person to their identity provider instead of
// reporting a wrong password or an expired session.
//
// It is only ever returned to a caller that has ALREADY proved who it is (a valid identity
// or refresh token) and is a member of the tenant: SelectTenant and Refresh refuse a
// non-member before admitTenant is reached. So it tells a member something about their own
// tenant, which the membership list already shows (MembershipInfo.SsoRequired), and never
// tells an unauthenticated caller or an outsider whether a tenant enforces single sign-on.
type SsoRequiredError struct{}

func (SsoRequiredError) Error() string {
	return "this tenant requires single sign-on; sign in through your identity provider"
}

// Extensions makes the refusal machine-readable: graphql-go copies it onto `extensions`.
func (SsoRequiredError) Extensions() map[string]any {
	return map[string]any{"code": CodeSsoRequired}
}

// ErrSsoRequired is the one SsoRequiredError value (errors.Is matches it).
var ErrSsoRequired error = SsoRequiredError{}

// admitSsoSession applies the rules that bind a single sign-on whatever tenant it is headed
// for, and returns the connection it came through. It is shared by admitTenant and the
// membership listing, so a sign-in that has ended is refused by both even when the
// identity has no membership for the per-tenant rules to look at.
func (m *Manager) admitSsoSession(ctx context.Context, rec *sessionRecord, id *iam.Identity) (*iam.IdpConnection, error) {
	conn, err := m.iam.IdpConnectionByID(ctx, rec.ConnectionID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errSessionEnded
		}
		return nil, err
	}
	// A session on a connection of a protocol this build does not know is one it cannot judge.
	switch conn.Protocol {
	case iam.IdpProtocolOidc:
		if !conn.Enabled {
			return nil, errSessionEnded
		}
	case iam.IdpProtocolSaml:
		// The trust may have changed since, as when the provider takes a new key. But there must
		// be some, and the key that vouched for this sign-in must not have been withdrawn: it may
		// have been somebody else's by then.
		d, err := m.samlForSignIn(ctx, conn.ID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errSessionEnded
		}
		if err != nil {
			return nil, err
		}
		if rec.SamlKey == "" || d.KeyRetired(rec.SamlKey) {
			return nil, errSessionEnded
		}
	default:
		return nil, errSessionEnded
	}
	if rec.Ends != nil && !m.clock().Before(*rec.Ends) {
		return nil, errSessionEnded
	}
	// The link the sign-in rested on must still exist: unlinking an identity ends the
	// sessions it signed in with, and a later relink on the same connection is a different
	// link that does not revive them. A record with no link id predates it and is held to
	// what its build checked, some link on the connection, as long as that link existed when
	// the sign-in began: one created since is a relink, which revives nothing.
	var linked bool
	if rec.LinkID != 0 {
		linked, err = m.iam.IdentityLinkStands(ctx, rec.LinkID, id.ID, conn.ID)
	} else {
		var link *iam.IdentityLink
		link, err = m.iam.IdentityLinkOn(ctx, id.ID, conn.ID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = nil
		}
		linked = err == nil && link != nil && linkPredates(link, rec.Anchor)
	}
	if err != nil {
		return nil, err
	}
	if !linked {
		return nil, errSessionEnded
	}
	// The ceiling is counted from OUR callback time (rec.Anchor), so a provider that omits
	// or backdates its own auth_time changes nothing, and it is never moved by a refresh:
	// the record is written once, at sign-in. A ceiling that is not positive ends the
	// session rather than lasting forever. The stored value is capped again here by the
	// same bound the API applies, so a refresh lifetime configured shorter AFTER a connection
	// was given a longer ceiling shortens its sessions instead of being outlived by them.
	maxAge := time.Duration(conn.SessionMaxAgeSeconds) * time.Second
	if limit := m.MaxSessionMaxAge(); maxAge > limit {
		maxAge = limit
	}
	if !m.clock().Before(rec.Anchor.Add(maxAge)) {
		return nil, errSessionEnded
	}
	if conn.Kind == iam.IdpKindTenant && len(id.SystemRoles) > 0 {
		return nil, errSessionEnded
	}
	return conn, nil
}

// standingSession loads the sign-in an identity token names and, for a single sign-on, applies
// the rules that bind it whatever it is used for (admitSsoSession), so a caller that changes
// something on the token's say-so refuses a single sign-on that has ended BEFORE it does.
// errSessionEnded for one that has.
func (m *Manager) standingSession(ctx context.Context, sid auth.SessionID, id *iam.Identity) (*sessionRecord, error) {
	rec, err := m.loadSession(sid, id.Email)
	if err != nil {
		return nil, err
	}
	if rec.Method == SessionMethodSso {
		if _, err := m.admitSsoSession(ctx, rec, id); err != nil {
			return nil, err
		}
	}
	return rec, nil
}

// linkPredates reports whether link existed at anchor, the callback time a record WITHOUT a link
// id (written by v1.14) was made at: the only link such a record can have rested
// on. A link created after it is a relink.
func linkPredates(link *iam.IdentityLink, anchor time.Time) bool {
	return !link.CreatedAt.After(anchor)
}

// sessionMemberships preserves the choices each sign-in was already shown.
// Password sign-ins also see SSO and MFA requirements on entries they cannot enter.
func (m *Manager) sessionMemberships(ctx context.Context, sid auth.SessionID, id *iam.Identity) ([]MembershipInfo, error) {
	rec, err := m.loadSession(sid, id.Email)
	if err != nil {
		if errors.Is(err, errSessionEnded) {
			return nil, ErrInvalidToken
		}
		return nil, err
	}
	if rec.Method != SessionMethodSso {
		return m.projectMemberships(ctx, rec, id, nil)
	}

	out := []MembershipInfo{}
	err = m.iam.ReadSnapshot(ctx, func(ctx context.Context) error {
		conn, err := m.admitSsoSession(ctx, rec, id)
		if err != nil {
			return err
		}
		if conn.Kind != iam.IdpKindTenant {
			return nil // Instance SSO uses break-glass instead of membership choices.
		}
		tokens, err := m.iam.ConnectionTenants(ctx, conn.ID)
		if err != nil {
			return err
		}
		served := make(map[string]bool, len(tokens))
		for _, token := range tokens {
			served[token] = true
		}
		out, err = m.projectMemberships(ctx, rec, id, served)
		return err
	})
	if errors.Is(err, errSessionEnded) {
		return nil, ErrInvalidToken
	}
	return out, err
}

func (m *Manager) projectMemberships(ctx context.Context, rec *sessionRecord, id *iam.Identity, served map[string]bool) ([]MembershipInfo, error) {
	out := make([]MembershipInfo, 0, len(id.Memberships))
	if len(id.Memberships) == 0 {
		return out, nil
	}
	tenants, err := m.iam.MembershipTenants(ctx, id.ID)
	if err != nil {
		return nil, err
	}
	sso := rec.Method == SessionMethodSso
	superuser := isSuperuser(id)
	for _, mem := range id.Memberships {
		if (sso && !served[mem.TenantId]) || (!sso && id.PasswordFromInvitation && !mem.AdmitsInvitedPassword) {
			continue
		}
		info := MembershipInfo{Tenant: mem.TenantId, Roles: roleTokens(mem.TenantRoles), unavailable: true}
		if tenant := tenants[mem.TenantId]; tenant != nil {
			if !sso && !superuser {
				info.SsoRequired = tenant.SsoEnforced
				info.MfaRequired = !rec.secondFactor() && tenant.MfaEffectivelyRequired()
			}
			info.setTenantChoice(tenant, &mem, superuser)
		}
		out = append(out, info)
	}
	return out, nil
}

func (info *MembershipInfo) setTenantChoice(tenant *iam.Tenant, mem *iam.Membership, superuser bool) {
	_, err := memberTenantScope(tenant, mem, superuser)
	info.unavailable = err != nil || core.ValidateToken(info.Tenant) != nil
	if info.canChooseTenant() && tenant.Name.Valid && strings.TrimSpace(tenant.Name.String) != "" {
		info.TenantName = &tenant.Name.String
	}
}

func (info MembershipInfo) canChooseTenant() bool {
	return !info.unavailable && !info.SsoRequired && !info.MfaRequired
}

// clock is the current time, from the manager's injectable source.
func (m *Manager) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// recordAuthLabeled is recordAuth for an event that names something besides the actor and
// the tenant. Best-effort, like recordAuth.
func (m *Manager) recordAuthLabeled(ctx context.Context, operation, actor, tenant, label string) {
	if err := m.db.RecordAuthEventLabeled(ctx, operation, actor, tenant, label); err != nil {
		log.Error().Err(err).Str("operation", operation).Msg("Failed to record auth audit event")
	}
}

// ErrIdentityNotFound is returned by a call that names an identity there is none of.
var ErrIdentityNotFound = rdb.NewNotFound("identity not found")

// RevokeSessions ends every sign-in the identity has, wherever it is: password or single
// sign-on, console, dashboard or MCP grant. It is the administrator's "sign out everywhere".
//
// Two things end the sessions, and both are needed. Rotating the identity's session epoch
// kills every refresh token, identity token and authorization code minted under the old
// one at its next exchange, and is the part that cannot be missed. Deleting the sign-in
// records (found through the per-identity index) is what ends them by name, so each is
// gone for every path that checks the record and not only those that compare the epoch.
// The password is untouched: the person can sign in again at once. It returns how many
// sign-in records it ended.
//
// Access tokens and identity tokens already issued run on until they expire (the configured
// access-token lifetime, fifteen minutes by default), because they are verified by
// signature and expiry alone -- on the admin API too. That bound is the same one a logout
// has.
//
// The audit row is written as soon as the epoch has rotated, before the records are
// deleted: from that moment every session is ended, so a failure deleting the records
// must not leave the revoke unrecorded.
func (m *Manager) RevokeSessions(ctx context.Context, email string) (int, error) {
	// An administrator action: IdentityForAdmin also finds an identity whose stored email
	// is not canonical, so its sessions can be ended.
	id, err := m.iam.IdentityForAdmin(ctx, email)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, ErrIdentityNotFound
		}
		return 0, err
	}
	if err := m.iam.RotateSessionEpoch(ctx, id); err != nil {
		return 0, err
	}
	m.recordAuthLabeled(ctx, rdb.AuditOpSessionsRevoked, actor(ctx), "", id.Email)
	return m.endSessionRecords(id.Email)
}

// ErrClearPasswordNoOtherWayIn refuses removing the password of an identity that has no
// other way to sign in.
var ErrClearPasswordNoOtherWayIn = errors.New("the identity is not linked to an enabled identity provider connection it can sign in through, so removing its password would leave it no way in; link it first")

// ClearPassword removes an identity's password and ends its sessions, leaving it able to
// sign in only through single sign-on. An empty stored hash never matches a password (the
// compare runs against a dummy at the same cost as an unknown email), and the epoch
// rotates in the same write, so every session the old password opened ends.
//
// It is refused for an identity with no link it could sign in through -- an enabled
// connection, and for an identity holding a system role an INSTANCE one, since a tenant
// connection never reaches such an identity -- because the result would be an identity
// nobody can use until someone sets a password again. Like RevokeSessions, the audit row
// is written as soon as the password is gone.
func (m *Manager) ClearPassword(ctx context.Context, email string) (*iam.Identity, error) {
	// An administrator action (see RevokeSessions).
	id, err := m.iam.IdentityForAdmin(ctx, email)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrIdentityNotFound
		}
		return nil, err
	}
	err = m.iam.InTransaction(ctx, func(tx *iam.Store) error {
		if err := tx.LockIdentity(ctx, id.ID); err != nil {
			return err
		}
		locked, err := tx.IdentityByID(ctx, id.ID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrIdentityNotFound
		}
		if err != nil {
			return err
		}
		ok, err := m.hasSsoWayIn(ctx, tx, locked)
		if err != nil {
			return err
		}
		if !ok {
			return ErrClearPasswordNoOtherWayIn
		}
		if err := tx.SetPasswordHash(ctx, locked, ""); err != nil {
			return err
		}
		// The second factor protects only password sign-ins. Remove it, seed included,
		// in the same transaction as the password.
		if _, err := tx.RemoveMfa(ctx, m.secrets, locked.ID); err != nil {
			return err
		}
		id = locked
		return nil
	})
	if err != nil {
		return nil, err
	}
	m.recordAuthLabeled(ctx, rdb.AuditOpPasswordCleared, actor(ctx), "", id.Email)
	if _, err := m.endSessionRecords(id.Email); err != nil {
		return nil, err
	}
	return id, nil
}

// hasSsoWayIn reports whether the identity is linked to a usable connection that would
// let it sign in.
func (m *Manager) hasSsoWayIn(ctx context.Context, tx *iam.Store, id *iam.Identity) (bool, error) {
	links, err := tx.LinksForIdentity(ctx, id.ID)
	if err != nil {
		return false, err
	}
	for _, l := range links {
		conn, err := tx.IdpConnectionByID(ctx, l.ConnectionID)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return false, err
		}
		// The same test a sign-in's start applies: a connection that cannot begin one is
		// no way in, whether it is disabled or its discovery approval was withdrawn.
		usable := usableConnection(conn)
		if conn.Protocol == iam.IdpProtocolSaml && m.samlPreview {
			_, err := tx.SamlForSignIn(ctx, conn.ID)
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return false, err
			}
			usable = err == nil
		}
		if !usable {
			continue
		}
		if conn.Kind == iam.IdpKindInstance || (conn.Kind == iam.IdpKindTenant && len(id.SystemRoles) == 0) {
			return true, nil
		}
	}
	return false, nil
}

// SetSessionStore installs the session store supplied by Initialize, allowing an
// embedded manager to use session administration without initializing token issuance.
// A store without a leader read (leaderReader) is accepted here, but every load of a
// sign-in through it is refused as a store error.
func (m *Manager) SetSessionStore(store nats.KeyValue) { m.refreshKV = store }

// leaderReader is a session store that can read a key from its bucket's stream leader.
// messaging.LeaderReadKV is the one the service opens.
type leaderReader interface {
	LeaderGet(key string) (nats.KeyValueEntry, error)
}

// errNoLeaderRead is a session or code store that cannot read from its leader. It is a store error,
// not errSessionEnded: it says nothing about the session, and is a wiring fault to fix.
var errNoLeaderRead = errors.New("identity: the store has no leader read")

// endSessionRecords deletes every sign-in record the index lists for email, and the index
// entries with them. Deleting what is already gone is not an error, so a retry after a
// partial failure finishes the job.
func (m *Manager) endSessionRecords(email string) (int, error) {
	w, err := m.refreshKV.Watch(sessionIndexPattern(email), nats.IgnoreDeletes(), nats.MetaOnly())
	if err != nil {
		return 0, err
	}
	defer func() { _ = w.Stop() }()
	var keys []string
	timeout := time.After(10 * time.Second)
collect:
	for {
		select {
		case e := <-w.Updates():
			if e == nil {
				// nil marks the end of the entries that existed when the watch began.
				break collect
			}
			keys = append(keys, e.Key())
		case <-timeout:
			return 0, errors.New("listing the identity's sessions timed out; try again")
		}
	}
	ended := 0
	prefix := sessionIndexPrefix + emailKey(email) + "."
	for _, k := range keys {
		sid := auth.SessionID(strings.TrimPrefix(k, prefix))
		// Count only a record that was still there: deleting an absent key succeeds, and a
		// revoke that reports sessions it did not end would mislead whoever reads the count.
		if _, err := m.refreshKV.Get(sessionKey(sid)); err == nil {
			ended++
		} else if !errors.Is(err, nats.ErrKeyNotFound) {
			return ended, err
		}
		if err := m.refreshKV.Delete(sessionKey(sid)); err != nil && !errors.Is(err, nats.ErrKeyNotFound) {
			return ended, err
		}
		if err := m.refreshKV.Delete(k); err != nil && !errors.Is(err, nats.ErrKeyNotFound) {
			return ended, err
		}
	}
	return ended, nil
}

// Logout ends the sign-in a token belongs to: it deletes the session record, which ends
// every refresh chain, OAuth grant and identity token minted from that sign-in at its
// next exchange, and it burns the presented refresh token. token is a refresh token or an
// identity token (a user who has not yet picked a tenant holds only the latter).
//
// Only the SIGNATURE and the token type are checked, not the expiry: an identity token
// that lapsed fifteen minutes into the sign-in still names a sign-in whose refresh chains
// and OAuth grants may be live, and signing out with it must end them. A token whose
// signature is not ours, or that names no sign-in, is ErrInvalidToken - the same answer
// as garbage.
//
// It is idempotent: ending a sign-in that has already ended (or whose record has run
// out) succeeds. A store error is returned (the caller may retry) because reporting
// success for a sign-in that is still open would be the one wrong answer.
//
// Access tokens and identity tokens already issued are not revoked: they are verified by
// signature and expiry alone (identity tokens on the admin API included), so each runs
// on for at most its own lifetime.
func (m *Manager) Logout(ctx context.Context, token string) error {
	_, err := m.endSignIn(ctx, token)
	return err
}

// endSignIn is Logout, handing back the record it ended so SignOut can tell how the person
// signed in. The record is nil when it could not be read (already ended, run out, or
// unreadable); the sign-in is ended all the same.
func (m *Manager) endSignIn(ctx context.Context, token string) (*sessionRecord, error) {
	claims, err := m.validator.ParseSignatureOnly(token)
	if err != nil {
		return nil, ErrInvalidToken
	}
	if claims.TokenType != auth.TokenTypeRefresh && claims.TokenType != auth.TokenTypeIdentity {
		return nil, ErrInvalidToken
	}
	if claims.SessionID == "" {
		return nil, ErrInvalidToken
	}
	// The record names its owner, which is what finds the index entry that points at it.
	// Read before the delete; an unreadable record only costs the entry its early removal,
	// because it expires with the bucket.
	var owner string
	var ended *sessionRecord
	if entry, err := m.refreshKV.Get(sessionKey(claims.SessionID)); err == nil {
		var rec sessionRecord
		if json.Unmarshal(entry.Value(), &rec) == nil {
			owner = rec.Email
			ended = &rec
		}
	}
	if err := m.refreshKV.Delete(sessionKey(claims.SessionID)); err != nil && !errors.Is(err, nats.ErrKeyNotFound) {
		log.Error().Err(err).Msg("Logout could not end the sign-in's session record.")
		return nil, ErrLogoutUnavailable
	}
	if owner != "" {
		if err := m.refreshKV.Delete(sessionIndexKey(owner, claims.SessionID)); err != nil && !errors.Is(err, nats.ErrKeyNotFound) {
			log.Warn().Err(err).Msg("Logout ended the session but could not remove its index entry; it expires with the bucket.")
		}
	}
	// The presented refresh token's own jti, so the token itself is dead even to a path
	// that read it before the record was gone. Best effort: the session record is what
	// every exchange checks.
	if claims.TokenType == auth.TokenTypeRefresh && claims.ID != "" {
		if err := m.refreshKV.Delete(claims.ID); err != nil && !errors.Is(err, nats.ErrKeyNotFound) {
			log.Warn().Err(err).Msg("Logout ended the session but could not burn the presented refresh token.")
		}
	}
	// The sign-out is filed under the token's tenant only if the token belongs to that
	// tenant's current incarnation. A refresh token issued for an earlier tenant at the same
	// token (deleted, then re-created) has already ended its sign-in above, as logout must,
	// but filing it would put the earlier tenant's event in the new tenant's journal. An
	// identity token names no tenant and is filed as before.
	//
	// A store error while placing the tenant also leaves the sign-out unfiled. Filing it
	// anyway would be the same cross-tenant write whenever the token is a predecessor's,
	// and nothing can tell which it is without the row; the tenant row and the journal live
	// in one database, so the write would most likely fail too. A dropped audit row is
	// logged at the level recordAuth uses for one.
	if claims.TokenType == auth.TokenTypeRefresh {
		if err := m.admitRefreshTenant(ctx, claims); err != nil {
			if !errors.Is(err, errTenantAccessDenied) {
				log.Error().Err(err).Msg("Logout ended the sign-in but could not place its token's tenant; the sign-out is not audited.")
			}
			return ended, nil
		}
	}
	m.recordAuth(ctx, rdb.AuditOpLogout, claims.Username, claims.Tenant)
	return ended, nil
}

// ErrLogoutUnavailable is Logout's failure when the session store could not be written. Its
// text carries no cause (the mutation returns it verbatim); the sign-in is still open, so
// the caller should retry.
var ErrLogoutUnavailable = errors.New("could not sign out right now; try again")
