// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// SamlAcsPattern is the address a provider has the browser post its answer to, one per connection.
//
// 🔴 NOTHING SERVES IT YET. It is registered together with the switch that turns a connection on.
const SamlAcsPattern = "POST " + samlPathPrefix + "{connectionToken}" + samlAcsSuffix

const (
	// maxSamlAcsBody holds the largest answer the reader takes, with the escapes a form needs.
	maxSamlAcsBody = 512 << 10

	// samlMaxAuthnAge bounds how long ago the person may have authenticated at the provider. How
	// long its own session lasts is the provider's decision, and some keep one for weeks; ours is
	// counted from our own answer, as with OpenID Connect. This refuses only what cannot be meant.
	samlMaxAuthnAge = 90 * 24 * time.Hour
)

// samlCode is what a login code carries of a SAML sign-in: the tenant and the trust it was judged
// under, which must still be the same when the code is redeemed, and when the provider's own
// session ends.
type samlCode struct {
	TenantIncarnation uint       `json:"tenant_incarnation"`
	TrustRevision     int64      `json:"trust_revision"`
	SessionEnds       *time.Time `json:"session_ends,omitempty"`
}

// samlUnchanged is whether a connection is still what a sign-in was begun or judged under.
func samlUnchanged(d *iam.SamlDetail, incarnation uint, revision int64) bool {
	return d.Settings.TenantIncarnation == incarnation && d.Settings.TrustRevision == revision
}

// SamlAcsHandler takes a provider's answer, which the browser posts from the provider's page. It
// answers as SsoCallbackHandler does. No cookie is read or set: a browser sends none of ours with
// a post from another site, and the code in the redirect can only be redeemed by the browser that
// began.
func SamlAcsHandler(m *Manager) http.Handler {
	return BoundRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !m.samlLimiter.allow(gqlcore.RequestSourceAddr(r)) {
			m.countSso("unknown", SsoOutcomeRateLimited)
			http.Error(w, "Too many sign-in attempts. Try again shortly.", http.StatusTooManyRequests)
			return
		}
		// BoundRequests hands on a body that is too long, cut one byte past the bound.
		r.Body = http.MaxBytesReader(w, r.Body, maxSamlAcsBody)
		response, relayState, status := samlForm(r)
		if status != http.StatusOK {
			http.Error(w, "This is not an answer from an identity provider.", status)
			return
		}
		res := m.HandleSamlResponse(r.Context(), r.PathValue("connectionToken"), response, relayState)
		switch {
		case res.Location != "":
			// 303: what follows is a GET, and the answer is not posted on.
			http.Redirect(w, r, res.Location, http.StatusSeeOther)
		case res.Outcome == SsoOutcomeServerError:
			http.Error(w, "Sign-in is unavailable right now. Go back and try again in a moment.", http.StatusServiceUnavailable)
		default:
			http.Error(w, "This sign-in is not valid or has already been used. Start the sign-in again.", http.StatusBadRequest)
		}
	}), maxSamlAcsBody)
}

// samlForm reads the two fields from the body of a form post, each of which must be there once.
// What stands in the address is not looked at, and a
// body of another type leaves PostForm empty. Any status but 200 is a refusal.
func samlForm(r *http.Request) (response, relayState string, status int) {
	if err := r.ParseForm(); err != nil {
		if tooLong := (*http.MaxBytesError)(nil); errors.As(err, &tooLong) {
			return "", "", http.StatusRequestEntityTooLarge
		}
		return "", "", http.StatusBadRequest
	}
	responses, states := r.PostForm["SAMLResponse"], r.PostForm["RelayState"]
	if len(responses) != 1 || len(states) != 1 {
		return "", "", http.StatusBadRequest
	}
	return responses[0], states[0], http.StatusOK
}

// HandleSamlResponse finishes the sign-in relayState names with the answer posted at
// connectionToken's address. Both are untrusted in their entirety.
//
// The record is consumed BEFORE the answer is looked at. So one begun sign-in buys one check of a
// signature, whoever posts, and a refused answer cannot be followed by a better one.
func (m *Manager) HandleSamlResponse(ctx context.Context, connectionToken, response, relayState string) SsoCallbackResult {
	refuse := func(connection, outcome string) SsoCallbackResult {
		m.countSso(connection, outcome)
		return SsoCallbackResult{Outcome: outcome}
	}
	if !m.SsoReady() || !m.samlPreview {
		return refuse("unknown", SsoOutcomeStateInvalid)
	}
	entry, ok, err := peekKV(m.ssoStateKV, relayState)
	if err != nil {
		log.Error().Err(err).Msg("The single sign-on state store could not be read.")
		return refuse("unknown", SsoOutcomeServerError)
	}
	if !ok {
		return refuse("unknown", SsoOutcomeStateInvalid)
	}
	// A record of another protocol is left alone: it is not this address's to spend.
	var st samlState
	if err := json.Unmarshal(entry.Value(), &st); err != nil || st.Kind != ssoKindSaml {
		return refuse("unknown", SsoOutcomeStateInvalid)
	}
	conn, err := m.iam.IdpConnectionByToken(ctx, connectionToken)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		// Nothing was judged, so nothing is spent.
		log.Error().Err(err).Msg("A SAML answer's connection could not be loaded.")
		return refuse("unknown", SsoOutcomeServerError)
	}
	label := "unknown"
	if err == nil {
		label = conn.Token
	}
	if consumed, err := consumeEntry(m.ssoStateKV, entry); err != nil {
		log.Error().Err(err).Msg("The single sign-on state store could not be written.")
		return refuse(label, SsoOutcomeServerError)
	} else if !consumed {
		return refuse(label, SsoOutcomeStateInvalid)
	}
	// The connection that was asked is the one whose address this is, as HandleSsoCallback says.
	returnTo, returnErr := m.samlReturnTo(&st)
	if conn == nil || st.ConnectionID != conn.ID || returnErr != nil || time.Since(st.BeganAt) > SsoStateTTL {
		return refuse(label, SsoOutcomeStateInvalid)
	}
	finish := func(outcome, email string) SsoCallbackResult {
		return m.ssoRefusal(ctx, conn, outcome, email, returnTo, nil)
	}
	d, err := m.samlForSignIn(ctx, conn.ID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		log.Error().Err(err).Str("connection", conn.Token).Msg("A SAML connection could not be read.")
		return finish(SsoOutcomeServerError, "")
	}
	if err != nil || !samlUnchanged(d, st.TenantIncarnation, st.TrustRevision) {
		return finish(SsoOutcomeRefusedConnectionUnusable, "")
	}
	// The certificates and the time come from the one read.
	said, err := verifySamlResponse(response, samlExpected{
		Issuer: conn.Issuer, Audience: m.samlEntityID(conn.Token), AcsURL: m.samlAcsURL(conn.Token), RequestID: st.RequestID,
		Trusted: d.Trusted(), Now: d.ReadAt, MaxAuthnAge: samlMaxAuthnAge,
	})
	if err != nil {
		log.Warn().Err(err).Str("connection", conn.Token).Msg("A SAML answer was refused.")
		if errors.Is(err, errSamlDeclined) {
			return finish(SsoOutcomeIdpError, "")
		}
		return finish(SsoOutcomeRefusedTokenInvalid, "")
	}
	if !slices.Contains(d.Settings.AllowedAuthnContexts, said.AuthnContext) {
		log.Warn().Str("connection", conn.Token).Str("authnContext", said.AuthnContext).
			Msg("A SAML sign-in used a way of authenticating the connection does not accept.")
		return finish(SsoOutcomeRefusedRequiredClaim, "")
	}
	if err := m.iam.UseSamlAssertion(ctx, d.Settings, said.ID, said.ReplayUntil); err != nil {
		if errors.Is(err, iam.ErrSamlReplayed) {
			return finish(SsoOutcomeRefusedReplay, "")
		}
		log.Error().Err(err).Str("connection", conn.Token).Msg("A SAML assertion could not be recorded.")
		return finish(SsoOutcomeServerError, "")
	}
	return m.finishSaml(ctx, conn, &st, said, returnTo, finish)
}

// samlReturnTo is where the browser goes next, by the record alone.
func (m *Manager) samlReturnTo(st *samlState) (string, error) {
	switch st.Purpose {
	case ssoKindLogin:
		return m.checkReturnTo(st.ReturnTo)
	case ssoKindAuthorize:
		return m.authorizeReturnURL()
	}
	return "", ErrSsoInvalidRequest
}

// finishSaml writes the login code of the person the subject is linked to. Only a link that
// somebody made is followed: nothing else in the assertion names anybody here, and an address in
// it is not even read.
func (m *Manager) finishSaml(ctx context.Context, conn *iam.IdpConnection, st *samlState, said *samlAssertion, returnTo string,
	finish func(outcome, email string) SsoCallbackResult) SsoCallbackResult {

	link, err := m.iam.LinkBySubject(ctx, conn.ID, said.Subject)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return finish(SsoOutcomeRefusedLinkRequired, "")
	}
	var id *iam.Identity
	var outcome string
	if err == nil {
		id, link, outcome, err = m.linkedSsoIdentity(ctx, conn, link)
	}
	if err != nil {
		log.Error().Err(err).Str("connection", conn.Token).Msg("A SAML sign-in could not resolve an identity.")
		return finish(SsoOutcomeServerError, "")
	}
	if outcome != "" {
		return finish(outcome, "")
	}
	// Where the directory's groups decide the roles, a sign-in brings them up to date.
	directory, err := m.iam.ScimGrantDirectory(ctx, conn.ID)
	if err == nil && directory != 0 {
		err = m.iam.SyncScimLogin(ctx, directory, link)
	}
	if errors.Is(err, iam.ErrScimDenied) {
		return finish(SsoOutcomeRefusedConnectionUnusable, id.Email)
	}
	if err != nil {
		log.Error().Err(err).Str("connection", conn.Token).Msg("A SAML sign-in could not apply the directory's groups.")
		return finish(SsoOutcomeServerError, id.Email)
	}
	rec := ssoCode{
		Kind: st.Purpose, ConnectionID: conn.ID, Email: id.Email, LinkID: link.ID, Epoch: id.SessionEpoch,
		CodeChallenge: st.CodeChallenge, Anchor: time.Now().UTC(), Authorize: st.Authorize,
		Saml: &samlCode{TenantIncarnation: st.TenantIncarnation, TrustRevision: st.TrustRevision},
	}
	if !said.SessionEnds.IsZero() {
		rec.Saml.SessionEnds = &said.SessionEnds
	}
	landing, err := m.issueSsoCode(rec, returnTo)
	if err != nil {
		log.Error().Err(err).Msg("Single sign-on could not write its login code.")
		return finish(SsoOutcomeServerError, id.Email)
	}
	return landing
}

// codeStands is whether the connection a login code came through can still be signed in with. For
// a SAML connection that is only as it stood when the assertion was judged.
func (m *Manager) codeStands(ctx context.Context, conn *iam.IdpConnection, rec *ssoCode) bool {
	if conn.Protocol != iam.IdpProtocolSaml {
		return rec.Saml == nil && usableConnection(conn)
	}
	if rec.Saml == nil {
		return false
	}
	d, err := m.samlForSignIn(ctx, conn.ID)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			log.Error().Err(err).Str("connection", conn.Token).Msg("A SAML connection could not be read.")
		}
		return false
	}
	return samlUnchanged(d, rec.Saml.TenantIncarnation, rec.Saml.TrustRevision)
}
