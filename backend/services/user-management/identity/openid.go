// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/config"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
)

const (
	openIDScope    = "openid"
	openIDCodeKind = "oidc"
	userinfoType   = "oidc_userinfo"
)

// providerIssuer is deliberately separate from the instance Manager's OAuth
// grants. Only provider startup binds these methods to the public endpoints.
type providerIssuer struct {
	*Manager
	clientID string
	callback string
}

// RegisterProviderOpenID adds login to the dedicated provider mux beside its
// public JWKS. Call after key, KV, MFA and client provisioning. Only a manager
// built by NewProviderManager accepts it: the instance OAuth switch (an issuer
// URL) never enables this first-party contract.
func (m *Manager) RegisterProviderOpenID(ctx context.Context, mux *http.ServeMux, clientID, callback string) error {
	if !m.providerOnly || m.issuerUrl != m.issuerName || m.codesKV == nil || m.refreshKV == nil || m.mfaKV == nil {
		return errors.New("provider realm and initialized stores required")
	}
	if err := config.ValidateProviderLogin(m.issuerUrl, clientID, callback); err != nil {
		return err
	}
	op := &providerIssuer{Manager: m, clientID: clientID, callback: callback}
	if _, err := op.ResolveAuthorizeClient(ctx, clientID, callback); err != nil {
		return err
	}
	registerOpenIDDiscovery(mux, m.issuerUrl)
	mux.Handle(AuthorizePath, AuthorizeHandler(op))
	mux.Handle(TokenPath, op.tokenHandler())
	mux.Handle(UserinfoPath, UserinfoHandler(op.validateUserinfo, nil))
	return nil
}

// tokenHandler serves the one public client the provider was started with. It compares no
// password and never challenges for one: PKCE is the client's proof. Anything the sign-in
// grant does not define is refused before the code is read.
func (m *providerIssuer) tokenHandler() http.Handler {
	pinned := func(context.Context, string, string, bool) error { return nil }
	redeem := TokenHandler(pinned, m.RedeemAuthorizationCode, nil, nil)
	return BoundRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, maxTokenBodyBytes)
			if err := r.ParseForm(); err != nil {
				writeTokenError(w, errInvalidRequest("could not parse request body"))
				return
			}
			if err := m.checkTokenRequest(r); err != nil {
				writeTokenError(w, err)
				return
			}
		}
		redeem.ServeHTTP(w, r)
	}), maxTokenBodyBytes)
}

func (m *providerIssuer) checkTokenRequest(r *http.Request) *oauthError {
	for _, values := range r.PostForm {
		if len(values) != 1 {
			return errInvalidRequest("duplicate parameter")
		}
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
	case "":
		return errInvalidRequest("grant_type is required")
	default:
		return &oauthError{Code: "unsupported_grant_type", Desc: "authorization_code required", Status: http.StatusBadRequest}
	}
	_, _, basic := r.BasicAuth()
	_, bearer := auth.BearerToken(r.Header)
	if basic || bearer || r.PostForm.Has("client_secret") ||
		(r.PostForm.Has("scope") && r.PostForm.Get("scope") != openIDScope) {
		return errInvalidRequest("public sign-in client required")
	}
	if r.PostForm.Get("client_id") != m.clientID {
		// 400, not 401: a 401 must carry a challenge, and there is no credential to ask for.
		return &oauthError{Code: "invalid_client", Desc: "unknown client", Status: http.StatusBadRequest}
	}
	return nil
}

func (m *providerIssuer) matches(client *iam.OAuthClient) bool {
	return iam.ProviderClient{ClientID: m.clientID, Callback: m.callback}.Matches(client)
}

func (m *providerIssuer) ResolveAuthorizeClient(ctx context.Context, clientID, redirectURI string) (*iam.OAuthClient, error) {
	if clientID != m.clientID || redirectURI != m.callback {
		return nil, ErrAuthorizeClientUnknown
	}
	client, err := m.Manager.ResolveAuthorizeClient(ctx, clientID, redirectURI)
	if err != nil {
		return nil, err
	}
	if !m.matches(client) {
		return nil, ErrAuthorizeClientUnknown
	}
	return client, nil
}

func (m *providerIssuer) ValidateAuthorize(client *iam.OAuthClient, p AuthorizeParams) (ResourceCheck, error) {
	if !m.matches(client) || p.ClientID != m.clientID || p.RedirectURI != m.callback {
		return ResourceCheck{}, ErrAuthorizeClientUnknown
	}
	if err := validateCodeRequest(p); err != nil {
		return ResourceCheck{}, err
	}
	if p.Scope != openIDScope {
		return ResourceCheck{}, &authorizeRedirectError{"invalid_scope", "openid is required"}
	}
	if !validNonce(p.Nonce) {
		return ResourceCheck{}, &authorizeRedirectError{"invalid_request", "a single non-empty nonce is required"}
	}
	if p.resourceCount() != 0 {
		return ResourceCheck{}, &authorizeRedirectError{"invalid_target", "openid is for sign-in only"}
	}
	challenge, err := base64.RawURLEncoding.Strict().DecodeString(p.CodeChallenge)
	if err != nil || len(challenge) != sha256.Size || len(p.CodeChallenge) != 43 {
		return ResourceCheck{}, &authorizeRedirectError{"invalid_request", "invalid S256 challenge"}
	}
	return ResourceCheck{}, nil
}

func validNonce(s string) bool {
	// Keep the value intact across HTML forms, KV JSON and the signed claim.
	return len(s) <= 512 && strings.TrimSpace(s) != "" && utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\r\n")
}

// A tenant's IdP and a tenant-issued invitation password can vouch only for
// their own tenants. Neither may authenticate a tenant-free console session.
//
// What counts is how this session signed in, not what else the account has. An account
// linked to an external identity provider may still use its own password and second factor:
// the realm's accounts are its own, and the link vouches for nothing here.
func (m *providerIssuer) openIDIdentity(ctx context.Context, subject IdentitySubject) (*iam.Identity, *sessionRecord, error) {
	sid, err := uuid.Parse(string(subject.SessionID))
	if err != nil || sid.String() != string(subject.SessionID) {
		return nil, nil, errSessionEnded
	}
	id, err := m.sessionIdentity(ctx, subject.Email, subject.SessionEpoch, subject.SessionID)
	if err != nil {
		return nil, nil, err
	}
	session, err := m.loadSession(subject.SessionID, id.Email)
	if err != nil {
		return nil, nil, err
	}
	if id.ID == 0 || id.Email != subject.Email || id.PasswordFromInvitation || len(id.Memberships) != 0 ||
		len(id.SystemRoles) != 0 || session.Method != SessionMethodPassword || session.Epoch != id.SessionEpoch {
		return nil, nil, errSessionEnded
	}
	// Both recovery and TOTP are valid for login. Preserve the exact distinction
	// in amr. A password alone, or an unsubstantiated timestamp, never suffices.
	if !slices.Equal(session.Amr, auth.AmrPasswordOTP()) && !slices.Equal(session.Amr, auth.AmrPasswordRecovery()) {
		return nil, nil, errSessionEnded
	}
	if session.Anchor.IsZero() || session.MfaAt == nil || session.MfaAt.Before(session.Anchor) || session.MfaAt.After(m.clock().Add(auth.StepUpClockSkew)) {
		return nil, nil, errSessionEnded
	}
	return id, session, nil
}

func (m *providerIssuer) IssueAuthorizationCode(ctx context.Context, client *iam.OAuthClient, p AuthorizeParams, subject IdentitySubject, tenant string) (string, error) {
	if tenant != "" {
		return "", ErrAuthorizeClientUnknown
	}
	if _, err := m.ValidateAuthorize(client, p); err != nil {
		return "", err
	}
	if _, _, err := m.openIDIdentity(ctx, subject); err != nil {
		if errors.Is(err, errSessionEnded) {
			return "", sessionRefusal(err)
		}
		return "", err
	}
	code, err := newAuthorizationCode()
	if err != nil {
		return "", err
	}
	// Save first: a failure here must not spend the nonce. Nobody has seen the code, so
	// it is harmless until this function returns it.
	err = m.saveCode(code, AuthorizationCode{
		Kind:     openIDCodeKind,
		ClientId: p.ClientID, RedirectURI: p.RedirectURI, CodeChallenge: p.CodeChallenge,
		Email: subject.Email, SessionEpoch: subject.SessionEpoch, SessionID: subject.SessionID,
		Scope: openIDScope, Nonce: p.Nonce,
	})
	if err != nil {
		return "", err
	}
	// Reserve only after consent. Atomic Create spans replicas and the marker
	// lives for the session bucket's TTL, independent of code consumption.
	// Keep client input out of KV subjects and separate from sid and jti keys.
	digest := sha256.Sum256([]byte(p.ClientID + "\x00" + p.Nonce))
	if _, err := m.refreshKV.Create(fmt.Sprintf("oidc.nonce.%x", digest), []byte("1")); err != nil {
		_ = m.codesKV.Delete(code) // best effort; it expires on its own
		if errors.Is(err, nats.ErrKeyExists) {
			return "", &authorizeRedirectError{"invalid_request", "nonce already used"}
		}
		return "", err
	}
	return code, nil
}

// RedeemAuthorizationCode consumes the code before rechecking registration and
// live session evidence. Never take a nonce or scope from the token request.
func (m *providerIssuer) RedeemAuthorizationCode(ctx context.Context, code, clientID, redirectURI, verifier string, resources []string) (*OAuthTokens, error) {
	rec, err := m.claimAuthorizationCode(openIDCodeKind, code, clientID, redirectURI, verifier)
	if err != nil {
		return nil, err
	}
	if rec.Scope != openIDScope || rec.ClientId == "" || !validNonce(rec.Nonce) || rec.Tenant != "" || len(rec.Audience) != 0 {
		return nil, errInvalidGrant("invalid sign-in code")
	}
	if nonEmptyCount(resources) != 0 {
		return nil, errInvalidTarget("openid is for sign-in only")
	}
	_, err = m.ResolveAuthorizeClient(ctx, rec.ClientId, rec.RedirectURI)
	if errors.Is(err, ErrAuthorizeClientUnknown) || errors.Is(err, ErrAuthorizeRedirectUnregistered) {
		return nil, errInvalidGrant("client registration changed")
	}
	if err != nil {
		return nil, errServer(errGrantUnavailable)
	}
	id, session, err := m.openIDIdentity(ctx, IdentitySubject{Email: rec.Email, SessionEpoch: rec.SessionEpoch, SessionID: rec.SessionID})
	if errors.Is(err, errSessionEnded) {
		return nil, errInvalidGrant("subject is no longer valid")
	}
	if err != nil {
		return nil, errServer(errGrantUnavailable)
	}

	m.mu.RLock()
	key, kid := m.activeKey, m.activeKid
	m.mu.RUnlock()
	now := m.clock()
	ttl := min(5*time.Minute, m.accessTTL, session.Anchor.Add(m.sessionCeiling()).Sub(now))
	if key == nil || kid == "" || m.issuerUrl == "" {
		return nil, errServer(errGrantUnavailable)
	}
	if ttl < time.Second {
		return nil, errInvalidGrant("subject is no longer valid")
	}
	// The immutable row identifies an account across password changes. A
	// replacement with the same email gets a different subject.
	sub := fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "oidc:%d:%d", id.ID, id.CreatedAt.UnixMicro())))
	sign := func(claims jwt.MapClaims) (string, error) {
		claims["iss"], claims["sub"] = m.issuerUrl, sub
		claims["iat"], claims["exp"] = now.Unix(), now.Add(ttl).Unix()
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = kid
		return token.SignedString(key)
	}
	idToken, err := sign(jwt.MapClaims{
		"aud": rec.ClientId, "nonce": rec.Nonce, "auth_time": session.Anchor.Unix(), "amr": session.Amr,
		"sep": id.SessionEpoch, "sid": rec.SessionID, "dc_principal": id.Email, "mfa_time": session.MfaAt.Unix(),
	})
	if err != nil {
		return nil, errServer(errGrantUnavailable)
	}
	access, err := sign(jwt.MapClaims{"typ": userinfoType, "scope": openIDScope, "client_id": rec.ClientId})
	if err != nil {
		return nil, errServer(errGrantUnavailable)
	}
	m.recordAuth(ctx, rdb.AuditOpLogin, id.Email, "")
	return &OAuthTokens{IDToken: idToken, AccessToken: access, Scope: openIDScope, ExpiresIn: int(ttl.Seconds())}, nil
}

// Only the dedicated bearer can read UserInfo. It carries no session evidence.
func (m *providerIssuer) validateUserinfo(raw string) (*auth.Claims, error) {
	c, err := m.Validator().Parse(raw)
	if err != nil {
		return nil, err
	}
	if c.TokenType != userinfoType || c.Issuer != m.issuerUrl || c.Subject == "" || c.Scope != openIDScope || c.ClientId != m.clientID || c.Tenant != "" {
		return nil, ErrInvalidToken
	}
	return c, nil
}
