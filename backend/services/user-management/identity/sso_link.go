// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/url"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// Linking an external account to an identity. EXPLICIT ONLY.
//
// The only way a sign-in reaches an identity is a row in iam_identity_links that a person
// made on purpose: a superuser (linkIdentity, or approving a request), or the identity's own
// owner from a password sign-in (beginSsoLink). Nothing matches an email address to an
// existing identity and links it, because an email claim is only as trustworthy as the
// provider's habit of letting its own users edit it. A sign-in that arrives with no link,
// for an address that already has an identity, leaves a REQUEST for a superuser instead and
// is refused.

// SsoOutcomeLinked is the outcome of a completed user-initiated link.
const SsoOutcomeLinked = "linked"

// The GraphQL extension codes of beginSsoLink's refusals. Every one of them is about the
// caller's OWN identity and its OWN email domain, so naming which check failed tells the
// caller nothing about anyone else.
const (
	CodeSsoLinkSessionRequired  = "SSO_LINK_SESSION_REQUIRED"
	CodeSsoLinkPasswordRequired = "SSO_LINK_PASSWORD_REQUIRED"
	CodeSsoLinkNotAllowed       = "SSO_LINK_NOT_ALLOWED"
	CodeSsoLinkNoConnection     = "SSO_LINK_NO_CONNECTION"
	CodeSsoLinkAlreadyLinked    = "SSO_LINK_ALREADY_LINKED"
)

// The `error` classes a link's provider return carries. A link is begun by a signed-in
// person for their own identity, and the connection is the one their own domain names, so
// these say which of THEIR checks failed; a sign-in's return keeps its coarse classes.
const (
	linkErrorEmailMismatch   = "link_email_mismatch"
	linkErrorUnverifiedEmail = "link_unverified_email"
	linkErrorSessionEnded    = "link_session_ended"
	linkErrorAlreadyLinked   = "link_already_linked"
	linkErrorNotAllowed      = "link_not_allowed"
)

// SsoLinkError is a typed beginSsoLink refusal. graphql-go copies Extensions onto the error,
// so a client branches on the code and says what to do in its own language. Two values are
// the same refusal (errors.Is) when their codes match.
type SsoLinkError struct {
	Code    string
	Message string
}

func (e *SsoLinkError) Error() string { return e.Message }

// Extensions is what a GraphQL client branches on.
func (e *SsoLinkError) Extensions() map[string]any { return map[string]any{"code": e.Code} }

// Is matches another SsoLinkError with the same code.
func (e *SsoLinkError) Is(target error) bool {
	t, ok := target.(*SsoLinkError)
	return ok && t.Code == e.Code
}

var (
	// ErrSsoLinkSessionRequired refuses an identity token that is invalid, expired, or names
	// a sign-in that has ended: sign in with the password again, then link.
	ErrSsoLinkSessionRequired error = &SsoLinkError{
		Code:    CodeSsoLinkSessionRequired,
		Message: "your sign-in has ended; sign in with your password again to link an account",
	}
	// ErrSsoLinkNeedsPassword refuses a link begun from a session that is itself a single
	// sign-on. Linking is how a password-holder adds a second way in; a session that came in
	// through a provider has nothing to prove it is the identity's owner but that provider.
	ErrSsoLinkNeedsPassword error = &SsoLinkError{
		Code:    CodeSsoLinkPasswordRequired,
		Message: "sign in with your password to link an account",
	}
	// ErrSsoLinkNotAllowed refuses an identity that holds a system role: a tenant connection
	// never reaches one, and an instance connection is linked only by a superuser.
	ErrSsoLinkNotAllowed error = &SsoLinkError{
		Code:    CodeSsoLinkNotAllowed,
		Message: "an account with an instance administration role cannot link single sign-on itself; a superuser links it",
	}
	// ErrSsoLinkNoConnection refuses an identity whose email domain no enabled, approved
	// tenant connection has been verified for.
	ErrSsoLinkNoConnection error = &SsoLinkError{
		Code:    CodeSsoLinkNoConnection,
		Message: "no single sign-on connection is set up for your email domain",
	}
	// ErrSsoAlreadyLinked refuses a second link for an identity on the same connection.
	ErrSsoAlreadyLinked error = &SsoLinkError{
		Code:    CodeSsoLinkAlreadyLinked,
		Message: "your account is already linked to your organization's identity provider",
	}
)

// linkErrorClass is the `error` a link's provider return carries for a refusal outcome, or
// "" for an outcome that keeps the sign-in's own class (the provider failing, a token that
// does not verify).
func linkErrorClass(outcome string) string {
	switch outcome {
	case SsoOutcomeRefusedLinkMismatch:
		return linkErrorEmailMismatch
	case SsoOutcomeRefusedUnverifiedEmail, SsoOutcomeRefusedUnverifiedDomain:
		return linkErrorUnverifiedEmail
	case SsoOutcomeRefusedLinkSession:
		return linkErrorSessionEnded
	case SsoOutcomeRefusedAlreadyLinked:
		return linkErrorAlreadyLinked
	case SsoOutcomeRefusedSystemRole:
		return linkErrorNotAllowed
	}
	return ""
}

// resolveSsoIdentity applies rule C to a login-kind sign-in. It returns the identity to sign
// in and the link it was reached through, or a refusal outcome, or an error for a store
// failure. Exactly one of the three is set.
func (m *Manager) resolveSsoIdentity(ctx context.Context, conn *iam.IdpConnection, c *ssoClaims) (*iam.Identity, *iam.IdentityLink, string, error) {
	link, err := m.iam.LinkBySubject(ctx, conn.ID, c.Subject)
	switch {
	case err == nil:
		return m.linkedSsoIdentity(ctx, conn, link)
	case !errors.Is(err, gorm.ErrRecordNotFound):
		return nil, nil, "", err
	}

	// C.2: no link. The provider must vouch for the address, and the address must be in a
	// domain a superuser asserted for THIS connection.
	if outcome, err := m.checkAddressForConnection(ctx, conn, c); outcome != "" || err != nil {
		return nil, nil, outcome, err
	}

	// C.4: no link and NO identity with this address, on a tenant connection that provisions:
	// create the identity and its link. This is the only automatic write, and an address that
	// already has an identity never reaches it.
	if conn.Kind == iam.IdpKindTenant && conn.JitEnabled {
		_, err := m.iam.IdentityByEmail(ctx, c.Email)
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			// The sign-in rests on the EXACT link it inserted: read back by subject, it could
			// already be a replacement made by an unlink and relink since.
			link, perr := m.provisionIdentity(ctx, conn, c)
			if perr == nil {
				return m.linkedSsoIdentity(ctx, conn, link)
			}
			// Two first sign-ins of one person can race: the loser finds the winner's link and
			// is held to the same rules as any link, so it is not let past a disable or a
			// system role granted in between. If another route took the address meanwhile,
			// this falls through to a request below.
			if link, lerr := m.iam.LinkBySubject(ctx, conn.ID, c.Subject); lerr == nil {
				return m.linkedSsoIdentity(ctx, conn, link)
			}
			if _, ierr := m.iam.IdentityByEmail(ctx, c.Email); ierr != nil {
				return nil, nil, "", perr
			}
		case err != nil:
			return nil, nil, "", err
		}
	}

	// C.3: never link automatically. Leave a request for a superuser (whether or not an
	// identity with this address exists yet -- the request is how the superuser learns the
	// external subject to link) and refuse.
	if err := m.iam.UpsertLinkRequest(ctx, &iam.SsoLinkRequest{
		ConnectionID: conn.ID, Subject: c.Subject, Email: c.Email, ClaimsDigest: claimsDigest(c),
	}); err != nil {
		return nil, nil, "", err
	}
	return nil, nil, SsoOutcomeRefusedLinkRequired, nil
}

// linkedSsoIdentity is rule C.1 for a sign-in that reached an identity through link.
func (m *Manager) linkedSsoIdentity(ctx context.Context, conn *iam.IdpConnection, link *iam.IdentityLink) (*iam.Identity, *iam.IdentityLink, string, error) {
	id, err := m.iam.IdentityByID(ctx, link.IdentityID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, SsoOutcomeRefusedLinkRequired, nil
		}
		return nil, nil, "", err
	}
	// C.1. A tenant connection never reaches an identity that holds a system role --
	// including one that was linked BEFORE the role was granted.
	if conn.Kind == iam.IdpKindTenant && len(id.SystemRoles) > 0 {
		return nil, nil, SsoOutcomeRefusedSystemRole, nil
	}
	if !id.Enabled {
		return nil, nil, SsoOutcomeRefusedIdentityDisabled, nil
	}
	return id, link, "", nil
}

// checkAddressForConnection is rule C.2: the provider vouches for the address and the
// address's domain belongs to this connection.
func (m *Manager) checkAddressForConnection(ctx context.Context, conn *iam.IdpConnection, c *ssoClaims) (string, error) {
	if !c.Verified {
		return SsoOutcomeRefusedUnverifiedEmail, nil
	}
	owner, err := m.iam.IdpConnectionByDomain(ctx, c.Domain)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return SsoOutcomeRefusedUnverifiedDomain, nil
		}
		return "", err
	}
	if owner.ID != conn.ID {
		return SsoOutcomeRefusedUnverifiedDomain, nil
	}
	return "", nil
}

// BeginSsoLink starts the user-initiated link of an external account to the signed-in
// identity. It needs a PASSWORD sign-in (an identity token whose session record says so) and
// an identity with no system role. The connection is not chosen by the caller: it is the
// tenant connection a superuser verified the identity's OWN email domain for, found by the
// same lookup a sign-in by email uses, and it must be enabled and approved. An identity
// already linked on it is refused. Every refusal but an unusable instance or a malformed
// return address is a typed SsoLinkError.
func (m *Manager) BeginSsoLink(ctx context.Context, identityToken, returnTo, source string) (*SsoBegin, error) {
	if !m.SsoReady() {
		return nil, ErrSsoUnavailable
	}
	if !m.ssoLimiter.allow(source) {
		m.countSso("unknown", SsoOutcomeRateLimited)
		return nil, ErrSsoRateLimited
	}
	if len(returnTo) > maxSsoField {
		return nil, ErrSsoInvalidRequest
	}
	checked, err := m.checkReturnTo(returnTo)
	if err != nil {
		return nil, ErrSsoInvalidRequest
	}
	subject, err := m.IdentitySubject(identityToken)
	if err != nil {
		return nil, ErrSsoLinkSessionRequired
	}
	id, err := m.sessionIdentity(ctx, subject.Email, subject.SessionEpoch, subject.SessionID)
	if err != nil {
		if errors.Is(err, errEmailNotCanonical) {
			// Signing in again cannot help this identity; say what can.
			return nil, ErrIdentityEmailNotCanonical
		}
		if errors.Is(err, errSessionEnded) {
			return nil, ErrSsoLinkSessionRequired
		}
		return nil, err
	}
	rec, err := m.loadSession(subject.SessionID, id.Email)
	if err != nil {
		if errors.Is(err, errSessionEnded) {
			return nil, ErrSsoLinkSessionRequired
		}
		return nil, err
	}
	if rec.Method != SessionMethodPassword {
		return nil, ErrSsoLinkNeedsPassword
	}
	if len(id.SystemRoles) > 0 {
		return nil, ErrSsoLinkNotAllowed
	}
	conn, err := m.connectionForEmail(ctx, id.Email)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, ErrSsoInvalidRequest):
		return nil, ErrSsoLinkNoConnection
	case err != nil:
		log.Error().Err(err).Msg("beginSsoLink could not resolve its connection.")
		return nil, ErrSsoUnavailable
	}
	// An instance connection is linked only by a superuser; a disabled or unapproved one
	// cannot begin anything. To the person, all three are "no connection for your domain".
	if conn.Kind != iam.IdpKindTenant || !usableConnection(conn) {
		return nil, ErrSsoLinkNoConnection
	}
	links, err := m.iam.LinksForIdentity(ctx, id.ID)
	if err != nil {
		return nil, err
	}
	for _, l := range links {
		if l.ConnectionID == conn.ID {
			return nil, ErrSsoAlreadyLinked
		}
	}
	return m.beginWithState(ctx, conn, ssoState{
		Kind: ssoKindLink, ReturnTo: checked, LinkSession: subject.SessionID, LinkEmail: id.Email,
	})
}

// finishLink completes a link-kind state: the provider has vouched for an account, and the
// password session that began the flow is still open.
func (m *Manager) finishLink(ctx context.Context, conn *iam.IdpConnection, st ssoState, c *ssoClaims,
	returnTo string, finishRefusal func(string, string, url.Values) SsoCallbackResult) SsoCallbackResult {

	// A link's refusals name the check that failed on the return address (see
	// linkErrorClass); anything else keeps the sign-in's coarse class.
	finish := func(outcome, email string, params url.Values) SsoCallbackResult {
		if class := linkErrorClass(outcome); class != "" {
			params = url.Values{"error": {class}}
		}
		return finishRefusal(outcome, email, params)
	}
	if conn.Kind != iam.IdpKindTenant {
		// Unreachable from beginSsoLink, which picks only tenant connections; refused rather
		// than trusted all the same.
		return finishRefusal(SsoOutcomeRefusedLinkMismatch, c.Email, url.Values{"error": {linkErrorNotAllowed}})
	}
	// The session that began the flow must still be open, and still a password session.
	rec, err := m.loadSession(st.LinkSession, st.LinkEmail)
	if err != nil || rec.Method != SessionMethodPassword {
		return finish(SsoOutcomeRefusedLinkSession, c.Email, nil)
	}
	// Open means of THIS identity's current epoch: a password reset or a disable rotates the
	// epoch and leaves the record, and a delete and re-create of the address makes another
	// identity. Either ends the sign-in that began the flow.
	id, err := m.iam.IdentityByEmail(ctx, st.LinkEmail)
	if err != nil || !id.Enabled || id.SessionEpoch == "" || rec.Epoch != id.SessionEpoch {
		return finish(SsoOutcomeRefusedLinkSession, c.Email, nil)
	}
	if len(id.SystemRoles) > 0 {
		return finish(SsoOutcomeRefusedSystemRole, c.Email, nil)
	}
	if outcome, err := m.checkAddressForConnection(ctx, conn, c); outcome != "" || err != nil {
		if err != nil {
			log.Error().Err(err).Msg("Single sign-on could not check the address for a link.")
			return finish(SsoOutcomeServerError, c.Email, nil)
		}
		return finish(outcome, c.Email, nil)
	}
	// The provider's address must be the identity's own. Without this a victim who signs in
	// at the provider through a link an attacker began would bind the victim's account to
	// the ATTACKER's identity.
	if c.Email != id.Email {
		return finish(SsoOutcomeRefusedLinkMismatch, c.Email, nil)
	}
	err = m.iam.CreateIdentityLink(ctx, &iam.IdentityLink{
		IdentityID: id.ID, ConnectionID: conn.ID, Subject: c.Subject, CreatedBy: id.Email,
	})
	switch {
	case errors.Is(err, iam.ErrSubjectLinked), errors.Is(err, iam.ErrIdentityAlreadyLinked):
		return finish(SsoOutcomeRefusedAlreadyLinked, c.Email, nil)
	case err != nil:
		log.Error().Err(err).Msg("Single sign-on could not record a link.")
		return finish(SsoOutcomeServerError, c.Email, nil)
	}
	m.recordAuth(ctx, rdb.AuditOpIdentityLinked, id.Email, "")
	m.countSso(conn.Token, SsoOutcomeLinked)
	return SsoCallbackResult{Location: withQuery(returnTo, url.Values{"linked": {"1"}}), Outcome: SsoOutcomeLinked}
}
