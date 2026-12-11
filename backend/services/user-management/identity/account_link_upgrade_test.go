// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

func TestUnsupportedSsoStateKindsAreRefusedBeforeCodeExchange(t *testing.T) {
	for _, kind := range []string{"link", "unknown"} {
		t.Run(kind, func(t *testing.T) {
			e := newSsoEnv(t)
			ctx := context.Background()
			e.createMember(t, linkedEmail, "pw-1")
			token := e.passwordSignIn(t, linkedEmail, "pw-1")
			b, err := e.beginLink(ctx, token, SsoLinkReauth{})
			require.NoError(t, err)
			e.rewriteState(t, b, func(fields map[string]any) {
				fields["kind"] = kind
				delete(fields, "code_challenge")
			})
			state, code := e.op.authorize(b.AuthorizationURL, "sub-pat", linkedEmail)
			l := e.callback(t, "acme-idp", url.Values{"state": {state}, "code": {code}})
			require.Zero(t, e.op.tokenHits.Load(), "an unsupported state redeemed the provider's code")
			require.Nil(t, e.linkOf(t, linkedEmail), "an unsupported state recorded a link")
			require.Equal(t, http.StatusBadRequest, l.Status)
			require.Nil(t, l.Location)
			require.Equal(t, 1, e.metrics.count("unknown", SsoOutcomeStateInvalid))
			_, err = e.m.ssoStateKV.Get(state)
			require.ErrorIs(t, err, nats.ErrKeyNotFound)
		})
	}
}

// v115LinkState freezes the link fields from v1.15.0's ssoState. The tagged release
// writes and dispatches "link_bound" and checks the challenge against the browser cookie.
type v115LinkState struct {
	Kind          string    `json:"kind"`
	ConnectionID  uint      `json:"connection_id"`
	Nonce         string    `json:"nonce"`
	Verifier      string    `json:"verifier"`
	ReturnTo      string    `json:"return_to"`
	CodeChallenge string    `json:"code_challenge"`
	BeganAt       time.Time `json:"began_at"`
	LinkSession   string    `json:"link_sid"`
	LinkEmail     string    `json:"link_email"`
	StepUp        bool      `json:"step_up"`
}

func TestV115LinkCompletesDuringTheRoll(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.invitedMember(t, linkedEmail, "pw-inv")
	token := e.passwordSignIn(t, linkedEmail, "pw-inv")
	subject, err := e.m.IdentitySubject(token)
	require.NoError(t, err)
	conn, err := e.store.IdpConnectionByToken(ctx, "acme-idp")
	require.NoError(t, err)
	secret, challenge := verifierPair()
	state, nonce, verifier := b64(randBytes(32)), b64(randBytes(32)), oauth2.GenerateVerifier()
	raw, err := json.Marshal(v115LinkState{
		Kind: "link_bound", ConnectionID: conn.ID, Nonce: nonce, Verifier: verifier,
		ReturnTo: ssoTestReturnTo, CodeChallenge: challenge, BeganAt: time.Now().Add(-9 * time.Minute),
		LinkSession: string(subject.SessionID), LinkEmail: linkedEmail, StepUp: true,
	})
	require.NoError(t, err)
	_, err = e.m.ssoStateKV.Create(state, raw)
	require.NoError(t, err)
	config := e.m.oauthConfig(conn, "")
	authURL := config.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oidc.Nonce(nonce))
	returnedState, code := e.op.authorize(authURL, "sub-pat", linkedEmail)
	query := url.Values{"state": {returnedState}, "code": {code}}

	l := e.callback(t, "acme-idp", query)
	e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkBrowser)
	require.Zero(t, e.op.tokenHits.Load())

	cookie := &http.Cookie{Name: "__Host-dc_sso_link", Value: secret}
	l = e.callbackIn(t, cookie, "acme-idp", query)
	require.True(t, l.Linked, "the v1.15 browser can finish on v1.16: %+v", l)
	require.Empty(t, l.Code)
	require.Equal(t, int32(1), e.op.tokenHits.Load())
	link := e.linkOf(t, linkedEmail)
	require.NotNil(t, link)
	require.Equal(t, "sub-pat", link.Subject)
	require.Equal(t, http.StatusBadRequest, e.callbackIn(t, cookie, "acme-idp", query).Status)
}

func TestNewLinkStateIsReadableByV115(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.invitedMember(t, linkedEmail, "pw-inv")
	token := e.passwordSignIn(t, linkedEmail, "pw-inv")
	subject, err := e.m.IdentitySubject(token)
	require.NoError(t, err)
	conn, err := e.store.IdpConnectionByToken(ctx, "acme-idp")
	require.NoError(t, err)
	b, err := e.beginLink(ctx, token, SsoLinkReauth{Password: "pw-inv"})
	require.NoError(t, err)
	u, err := url.Parse(b.AuthorizationURL)
	require.NoError(t, err)
	entry, err := e.m.ssoStateKV.Get(u.Query().Get("state"))
	require.NoError(t, err)
	var stored v115LinkState
	require.NoError(t, json.Unmarshal(entry.Value(), &stored))
	require.Equal(t, "link_bound", stored.Kind)
	require.Equal(t, conn.ID, stored.ConnectionID)
	require.Equal(t, ssoTestReturnTo, stored.ReturnTo)
	require.NotEmpty(t, stored.Nonce)
	require.Equal(t, u.Query().Get("nonce"), stored.Nonce)
	require.NotEmpty(t, stored.Verifier)
	upstreamChallenge := sha256.Sum256([]byte(stored.Verifier))
	require.Equal(t, u.Query().Get("code_challenge"), b64(upstreamChallenge[:]))
	require.WithinDuration(t, time.Now(), stored.BeganAt, 10*time.Minute)
	require.Equal(t, string(subject.SessionID), stored.LinkSession)
	require.Equal(t, linkedEmail, stored.LinkEmail)
	require.True(t, stored.StepUp)
	require.NotNil(t, b.Cookie)
	require.Equal(t, "__Host-dc_sso_link", b.Cookie.Name)
	require.NotEmpty(t, b.Cookie.Value)
	browserChallenge := sha256.Sum256([]byte(b.Cookie.Value))
	require.Equal(t, b64(browserChallenge[:]), stored.CodeChallenge)
}

func TestBoundLinkWithoutAChallengeIsRefused(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")
	b, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	e.rewriteState(t, b, func(f map[string]any) { delete(f, "code_challenge") })
	l := e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
	e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkBrowser)
	require.Zero(t, e.op.tokenHits.Load())
	require.Nil(t, e.linkOf(t, linkedEmail))
}

// rewriteState rewrites the stored state record of a begun link through edit.
func (e *ssoEnv) rewriteState(t *testing.T, b *linkBegin, edit func(map[string]any)) {
	t.Helper()
	u, err := url.Parse(b.AuthorizationURL)
	require.NoError(t, err)
	key := u.Query().Get("state")
	entry, err := e.m.ssoStateKV.Get(key)
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(entry.Value(), &fields))
	edit(fields)
	raw, err := json.Marshal(fields)
	require.NoError(t, err)
	_, err = e.m.ssoStateKV.Put(key, raw)
	require.NoError(t, err)
}
