// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// SamlAcsPattern is the address a provider has the browser post its answer to, one per connection.
// It is served only on an instance that opted in to SAML.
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
// under, which must still be the same when the code is redeemed, the key that signed for it, and
// when the provider's own session ends.
type samlCode struct {
	TenantIncarnation uint       `json:"tenant_incarnation"`
	TrustRevision     int64      `json:"trust_revision"`
	KeyDigest         string     `json:"key_digest"`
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
//
// 🔴 ANYBODY MAY POST HERE, AND MANY BYTES. So a source over its allowance is refused before its
// body is read, and a body is never buffered from the budget all endpoints share: held open here,
// it would have the token endpoint refuse everybody else. A body costs only what has arrived of it.
func SamlAcsHandler(m *Manager) http.Handler {
	return RequestDeadlines(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !m.samlLimiter.allowSource(gqlcore.RequestSourceAddr(r)) {
			m.countSso("unknown", SsoOutcomeRateLimited)
			samlTooMany(w)
			return
		}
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
		case res.Outcome == SsoOutcomeRateLimited:
			samlTooMany(w)
		case res.Outcome == SsoOutcomeServerError:
			http.Error(w, "Sign-in is unavailable right now. Go back and try again in a moment.", http.StatusServiceUnavailable)
		default:
			http.Error(w, "This sign-in is not valid or has already been used. Start the sign-in again.", http.StatusBadRequest)
		}
	}))
}

func samlTooMany(w http.ResponseWriter) {
	http.Error(w, "Too many sign-in attempts. Try again shortly.", http.StatusTooManyRequests)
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
// signature, whoever posts, and a refused answer cannot be followed by a better one. What comes
// before it is only whether the record is this address's at all: posted anywhere else, it stays
// for the sign-in it belongs to.
func (m *Manager) HandleSamlResponse(ctx context.Context, connectionToken, response, relayState string) SsoCallbackResult {
	refuse := func(connection, outcome string) SsoCallbackResult {
		m.countSso(connection, outcome)
		return SsoCallbackResult{Outcome: outcome}
	}
	if !m.SsoReady() || !m.samlPreview {
		return refuse("unknown", SsoOutcomeStateInvalid)
	}
	entry, ok, err := m.peekSamlState(relayState)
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
	if err != nil {
		return refuse("unknown", SsoOutcomeStateInvalid)
	}
	label := conn.Token
	// The connection that was asked is the one whose address this is, as HandleSsoCallback says.
	if st.ConnectionID != conn.ID {
		return refuse(label, SsoOutcomeStateInvalid)
	}
	// Charged only now, so that nobody can use up everybody's allowance without a begun sign-in
	// for every charge. The record stays, and the same answer can be posted again.
	if !m.samlLimiter.allowGlobal() {
		return refuse(label, SsoOutcomeRateLimited)
	}
	if consumed, err := consumeEntry(m.ssoStateKV, entry); err != nil {
		log.Error().Err(err).Msg("The single sign-on state store could not be written.")
		return refuse(label, SsoOutcomeServerError)
	} else if !consumed {
		return refuse(label, SsoOutcomeStateInvalid)
	}
	returnTo, err := m.samlReturnTo(&st)
	if err != nil || m.clock().Sub(st.BeganAt) > SsoStateTTL {
		return refuse(label, SsoOutcomeStateInvalid)
	}
	// Until the signature holds, a refusal says only what a stranger posted. It is counted and
	// logged, and nothing is written about it that a stranger could fill the journal with.
	finish := func(outcome string) SsoCallbackResult {
		return m.ssoRefusedLanding(conn, outcome, returnTo, nil)
	}
	d, err := m.samlForSignIn(ctx, conn.ID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		log.Error().Err(err).Str("connection", conn.Token).Msg("A SAML connection could not be read.")
		return finish(SsoOutcomeServerError)
	}
	if err != nil || !samlUnchanged(d, st.TenantIncarnation, st.TrustRevision) {
		log.Warn().Str("connection", conn.Token).Msg("A SAML sign-in came back to a connection that is off or was changed since it began.")
		return finish(SsoOutcomeRefusedConnectionUnusable)
	}
	// The certificates and the time come from the one read.
	said, err := verifySamlResponse(response, samlExpected{
		Issuer: conn.Issuer, Audience: m.samlEntityID(conn.Token), AcsURL: m.samlAcsURL(conn.Token), RequestID: st.RequestID,
		Trusted: d.Trusted(), Now: d.ReadAt, MaxAuthnAge: samlMaxAuthnAge,
	})
	if err != nil {
		log.Warn().Err(err).Str("connection", conn.Token).Msg("A SAML answer was refused.")
		if errors.Is(err, errSamlDeclined) {
			return finish(SsoOutcomeIdpError)
		}
		return finish(SsoOutcomeRefusedTokenInvalid)
	}
	return m.judgeSamlAssertion(ctx, conn, d, &st, said, returnTo)
}

// judgeSamlAssertion decides whether what the provider says signs anybody in. The signature holds,
// so every refusal from here on is about a person of this tenant and goes to the journal.
func (m *Manager) judgeSamlAssertion(ctx context.Context, conn *iam.IdpConnection, d *iam.SamlDetail, st *samlState, said *samlAssertion, returnTo string) SsoCallbackResult {
	finish := func(outcome, email string) SsoCallbackResult {
		if strings.HasPrefix(outcome, "refused_") {
			if email == "" {
				email = m.samlPerson(ctx, conn, said.Subject)
			}
			m.recordAuthLabeled(ctx, rdb.AuditOpSsoRefused, email, d.Settings.TenantId, conn.Token+" "+outcome)
		}
		return m.ssoRefusedLanding(conn, outcome, returnTo, nil)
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
	return m.finishSaml(ctx, conn, st, said, returnTo, finish)
}

// samlPerson is the address of the identity a subject is linked to, for the journal, or empty.
func (m *Manager) samlPerson(ctx context.Context, conn *iam.IdpConnection, subject string) string {
	link, err := m.iam.LinkBySubject(ctx, conn.ID, subject)
	if err == nil {
		var id *iam.Identity
		if id, err = m.iam.IdentityByID(ctx, link.IdentityID); err == nil {
			return id.Email
		}
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		log.Warn().Err(err).Str("connection", conn.Token).Msg("Whom a refused SAML sign-in was about could not be read.")
	}
	return ""
}

// peekSamlState reads the record of a begun sign-in without spending it, from the bucket's leader:
// the answer can be here before a follower has applied the write.
func (m *Manager) peekSamlState(key string) (nats.KeyValueEntry, bool, error) {
	if !ssoKeyShape.MatchString(key) {
		return nil, false, nil
	}
	return leaderEntry(m.ssoStateKV, key)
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
		CodeChallenge: st.CodeChallenge, Anchor: m.clock().UTC(), Authorize: st.Authorize,
		Saml: &samlCode{TenantIncarnation: st.TenantIncarnation, TrustRevision: st.TrustRevision, KeyDigest: said.KeyDigest},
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
