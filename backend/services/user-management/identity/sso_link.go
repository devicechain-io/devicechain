// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"

	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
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
	CodeSsoLinkStepUpRequired   = "SSO_LINK_STEP_UP_REQUIRED"
	CodeSsoLinkMfaRequired      = "SSO_LINK_MFA_REQUIRED"
	CodeSsoLinkStepUpFailed     = "SSO_LINK_STEP_UP_FAILED"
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
	linkErrorBrowser         = "link_browser_mismatch"
	linkErrorStepUpRequired  = "link_step_up_required"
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
	// ErrSsoLinkStepUpRequired refuses a link begun without the password, for an identity whose
	// password was set by redeeming an invitation (see linkStepUp).
	ErrSsoLinkStepUpRequired error = &SsoLinkError{
		Code:    CodeSsoLinkStepUpRequired,
		Message: "enter your password again to link an account",
	}
	// ErrSsoLinkMfaRequired refuses a step-up that gave the password but not the code of the
	// second factor the identity has enrolled.
	ErrSsoLinkMfaRequired error = &SsoLinkError{
		Code:    CodeSsoLinkMfaRequired,
		Message: "enter your password and a code from your authenticator to link an account",
	}
	// ErrSsoLinkStepUpFailed refuses a step-up whose password or code was not right. It does not
	// say which.
	ErrSsoLinkStepUpFailed error = &SsoLinkError{
		Code:    CodeSsoLinkStepUpFailed,
		Message: "the password or code is not correct",
	}
)

// SsoLinkReauth is the fresh sign-in a link may need (linkStepUp): the password, and a code
// from the second factor when one is enrolled. Both are optional on the wire.
type SsoLinkReauth struct {
	Password string
	MfaCode  string
	// PasswordGiven is whether the request carried a password at all: one given, even empty,
	// is checked.
	PasswordGiven bool
}

// The cookie that binds a link to the browser that began it. beginSsoLink sets it on its own
// response, the provider's return to the callback carries it back, and the state record holds
// only its hash: a return that arrives in any other browser carries no cookie and links
// nothing. Over https it is a __Host- cookie, which a sibling host cannot set or overwrite;
// that prefix requires Secure and the path "/", so both flavours use "/".
const (
	ssoLinkCookie       = "dc_sso_link"
	ssoLinkSecureCookie = "__Host-dc_sso_link"
)

// SsoLinkCookieName is the name of the link's browser cookie on this instance.
func (m *Manager) SsoLinkCookieName() string {
	if m.ssoLinkCookieSecure() {
		return ssoLinkSecureCookie
	}
	return ssoLinkCookie
}

func (m *Manager) ssoLinkCookieSecure() bool {
	u, err := url.Parse(m.issuerUrl)
	return err == nil && strings.EqualFold(u.Scheme, "https")
}

// linkBrowserBound is whether a link state's return arrived in the browser that began it.
//
// 🔴 COEXISTENCE SHIM -- REMOVE IN v1.16. A "link" state was written by a release that did not
// bind links (v1.14 and earlier), whose pods share the state bucket during a rolling upgrade;
// it is completed as that release would have completed it (finishLink still refuses it for an
// invitation password, which was never stepped up). This release writes only ssoKindBoundLink,
// so the window closes SsoStateTTL after the last older pod stops serving beginSsoLink. v1.16
// refuses a "link" state.
func linkBrowserBound(st ssoState, browserSecret string) bool {
	if st.Kind == ssoKindLink {
		return true
	}
	return st.CodeChallenge != "" && browserSecret != "" && verifyPKCE(browserSecret, st.CodeChallenge)
}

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
	case SsoOutcomeRefusedLinkBrowser:
		return linkErrorBrowser
	case SsoOutcomeRefusedLinkStepUp:
		return linkErrorStepUpRequired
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
//
// The flow is bound to the browser that called this: the answer sets a short-lived HttpOnly
// cookie on the response carrying ctx (gqlcore.SetResponseCookie), and the provider's return is
// linked only when it brings that cookie back. A caller with no response to set it on is
// refused, never answered with a flow that any browser could complete.
//
// An identity whose password was set by redeeming an invitation must also step up: reauth
// carries the password again, and a code when the identity has a second factor (linkStepUp).
func (m *Manager) BeginSsoLink(ctx context.Context, identityToken, returnTo string, reauth SsoLinkReauth, source string) (*SsoBegin, error) {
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
	// A request with no response to carry the cookie (a websocket, a call outside a handler)
	// is refused before anything is spent or written: a link it began could never complete.
	if !gqlcore.CanSetResponseCookie(ctx) {
		log.Error().Msg("beginSsoLink has no response to bind the browser with; refusing.")
		return nil, ErrSsoUnavailable
	}
	secret, err := randomKey()
	if err != nil {
		return nil, ErrSsoUnavailable
	}
	sum := sha256.Sum256([]byte(secret))
	stepUp := id.PasswordFromInvitation || reauth.PasswordGiven || reauth.Password != ""
	// A step-up missing what it needs (the password, or the code of an enrolled factor) is
	// refused before the state is written: those refusals spend nothing, and they are how a
	// client learns what to ask for, so each would otherwise write and remove a state record.
	var withFactor bool
	if stepUp {
		if withFactor, err = m.linkStepUpPresent(ctx, id, reauth); err != nil {
			return nil, err
		}
	}
	// The state is written BEFORE the step-up is checked, so a begin the store refuses spends no
	// password attempt and no recovery code. Until the step-up passes it is inert: it is bound to
	// the secret above, which leaves this function only in the cookie, set only after the step-up.
	begun, key, err := m.beginWithState(ctx, conn, ssoState{
		Kind: ssoKindBoundLink, ReturnTo: checked, LinkSession: subject.SessionID, LinkEmail: id.Email,
		CodeChallenge: base64.RawURLEncoding.EncodeToString(sum[:]), StepUp: stepUp,
	})
	if err != nil {
		// No cookie for a begin that wrote no state: it would replace the binding of a link
		// this browser already has under way.
		return nil, err
	}
	// Last of the checks, so a request refused for another reason spends no password compare.
	if stepUp {
		if err := m.verifyLinkStepUp(ctx, id, reauth, withFactor, source); err != nil {
			if derr := m.ssoStateKV.Delete(key); derr != nil {
				log.Warn().Err(derr).Msg("beginSsoLink could not remove the state of a refused step-up; it expires unused.")
			}
			return nil, err
		}
	}
	// The cookie only once the state is written and the step-up passed. Should it still be
	// refused, the state is left to expire: no return can complete it.
	if !gqlcore.SetResponseCookie(ctx, &http.Cookie{
		Name: m.SsoLinkCookieName(), Value: secret, Path: "/", MaxAge: int(SsoStateTTL.Seconds()),
		HttpOnly: true, Secure: m.ssoLinkCookieSecure(), SameSite: http.SameSiteLaxMode,
	}) {
		log.Error().Msg("beginSsoLink could not set the browser binding cookie; refusing.")
		return nil, ErrSsoUnavailable
	}
	return begun, nil
}

// linkStepUp is the fresh sign-in a link needs from an identity whose password was set by
// redeeming an invitation. Such a password proves only that whoever chose it held a code a
// tenant administrator also held, so the password session alone is not enough to attach a way
// in through the address's own identity provider: the password is checked again here, with a
// code from the second factor when one is enrolled (a TOTP or a recovery code, through the same
// locks and budget as the self-service second-factor changes). A wrong password or code is one
// refusal, ErrSsoLinkStepUpFailed; a throttle or an unavailable store passes through.
func (m *Manager) linkStepUp(ctx context.Context, id *iam.Identity, reauth SsoLinkReauth, source string) error {
	withFactor, err := m.linkStepUpPresent(ctx, id, reauth)
	if err != nil {
		return err
	}
	return m.verifyLinkStepUp(ctx, id, reauth, withFactor, source)
}

// linkStepUpPresent is the half of linkStepUp that spends nothing: whether the step-up carries
// the password, and a code when the identity has an active second factor (withFactor).
func (m *Manager) linkStepUpPresent(ctx context.Context, id *iam.Identity, reauth SsoLinkReauth) (withFactor bool, err error) {
	if reauth.Password == "" {
		if reauth.PasswordGiven {
			return false, ErrSsoLinkStepUpFailed
		}
		return false, ErrSsoLinkStepUpRequired
	}
	_, err = m.iam.ActiveMfaFactorFor(ctx, id.ID)
	switch {
	case errors.Is(err, iam.ErrMfaFactorNotFound):
		return false, nil
	case err != nil:
		return false, err
	case compactCode(reauth.MfaCode) == "":
		return true, ErrSsoLinkMfaRequired
	}
	return true, nil
}

// verifyLinkStepUp is the half of linkStepUp that compares, and spends: the password alone, or
// the password and the code when linkStepUpPresent found a factor.
func (m *Manager) verifyLinkStepUp(ctx context.Context, id *iam.Identity, reauth SsoLinkReauth, withFactor bool, source string) error {
	var err error
	if withFactor {
		err = m.reauthenticateWithCode(ctx, id, reauth.Password, reauth.MfaCode, source)
		// The factor was removed after it was found: reauthenticateWithCode has checked the
		// password by then, and with no factor the password is the whole step-up.
		if errors.Is(err, ErrMfaNotEnabled) {
			err = nil
		}
	} else {
		err = m.checkPassword(ctx, id, reauth.Password)
	}
	if errors.Is(err, ErrInvalidCredentials) || errors.Is(err, ErrMfaInvalidCode) {
		return ErrSsoLinkStepUpFailed
	}
	return err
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
	// An invitation password links only after the step-up at the begin, judged on the identity
	// as it is NOW: a begin without one (a release that did not ask for it, or an identity whose
	// password came from an invitation meanwhile) links nothing.
	if id.PasswordFromInvitation && !st.StepUp {
		return finish(SsoOutcomeRefusedLinkStepUp, c.Email, nil)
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
	// Written under the sign-in that began it: the epoch and the step-up are judged again in
	// the link's own transaction, with the identity row held, so a password reset or a revoke
	// that lands after the checks above either commits first and refuses the link, or waits for
	// it. One that waits ends the SIGN-IN, not the link: the link was made by its owner while
	// that sign-in was open, as one completed a moment earlier would have been.
	link := &iam.IdentityLink{IdentityID: id.ID, ConnectionID: conn.ID, Subject: c.Subject, CreatedBy: id.Email}
	err = m.iam.CreateSelfServiceLink(ctx, link, rec.Epoch, st.StepUp)
	switch {
	case errors.Is(err, iam.ErrLinkSessionEnded):
		return finish(SsoOutcomeRefusedLinkSession, c.Email, nil)
	case errors.Is(err, iam.ErrLinkStepUpMissing):
		return finish(SsoOutcomeRefusedLinkStepUp, c.Email, nil)
	case errors.Is(err, iam.ErrSubjectLinked), errors.Is(err, iam.ErrIdentityAlreadyLinked):
		return finish(SsoOutcomeRefusedAlreadyLinked, c.Email, nil)
	case err != nil:
		log.Error().Err(err).Msg("Single sign-on could not record a link.")
		return finish(SsoOutcomeServerError, c.Email, nil)
	}
	// Signing out of that one session ends it without rotating the epoch, so the link's
	// transaction cannot see it: the session is read again now the link is written, and a link
	// whose session ended meanwhile is taken back. A sign-out after this read comes after the
	// link, as it would after a link completed a moment earlier.
	//
	// The link taken back is the one written here, by its id: an operator's unlink and relink in
	// between makes another row, which is theirs. A store that cannot be read says nothing about
	// the sign-in, so the link is taken back all the same (it cannot be shown to stand on an open
	// sign-in) and the failure is the server's. A link that cannot be taken back stands, and is
	// journalled as made.
	if rec, err := m.loadSession(st.LinkSession, st.LinkEmail); err != nil || rec.Method != SessionMethodPassword {
		storeFailed := err != nil && !errors.Is(err, errSessionEnded)
		if storeFailed {
			log.Error().Err(err).Msg("Single sign-on could not read again the sign-in a link was written under; taking the link back.")
		}
		// Not bound to the request: a browser that gives up now must not leave the link standing
		// (or standing unjournalled) because its context was cancelled.
		bg := context.WithoutCancel(ctx)
		if _, derr := m.iam.DeleteIdentityLinkByID(bg, link.ID); derr != nil {
			log.Error().Err(derr).Msg("Single sign-on could not take back a link whose sign-in could not be shown to be open.")
			m.recordAuth(bg, rdb.AuditOpIdentityLinked, id.Email, "")
			return finish(SsoOutcomeServerError, c.Email, nil)
		}
		if storeFailed {
			return finish(SsoOutcomeServerError, c.Email, nil)
		}
		return finish(SsoOutcomeRefusedLinkSession, c.Email, nil)
	}
	m.recordAuth(ctx, rdb.AuditOpIdentityLinked, id.Email, "")
	m.countSso(conn.Token, SsoOutcomeLinked)
	return SsoCallbackResult{Location: withQuery(returnTo, url.Values{"linked": {"1"}}), Outcome: SsoOutcomeLinked}
}
