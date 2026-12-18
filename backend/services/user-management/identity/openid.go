// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/config"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/golang-jwt/jwt/v5"
	"github.com/nats-io/nats.go"
)

const (
	openIDScope    = config.ScopeOpenID
	openIDCodeKind = "oidc"
	userinfoType   = "oidc_userinfo"
)

// OpenID is a login-only grant. Combining it with tenant scopes is unsupported.
func (p AuthorizeParams) OpenID() bool { return strings.TrimSpace(p.Scope) == openIDScope }

func validNonce(s string) bool {
	// Keep the value intact across HTML forms, KV JSON and the signed claim.
	return len(s) <= 512 && strings.TrimSpace(s) != "" && utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\r\n")
}

// A tenant's IdP and a tenant-issued invitation password can vouch only for
// their own tenants. Neither may authenticate a tenant-free console session.
func (m *Manager) openIDIdentity(ctx context.Context, subject IdentitySubject) (*iam.Identity, *sessionRecord, error) {
	id, err := m.sessionIdentity(ctx, subject.Email, subject.SessionEpoch, subject.SessionID)
	if err != nil {
		return nil, nil, err
	}
	session, err := m.loadSession(subject.SessionID, id.Email)
	if err != nil {
		return nil, nil, err
	}
	if id.ID == 0 || id.PasswordFromInvitation || session.Method != SessionMethodPassword ||
		session.Epoch != id.SessionEpoch || session.Anchor.IsZero() || len(session.Amr) == 0 {
		return nil, nil, errSessionEnded
	}
	return id, session, nil
}

func (m *Manager) issueOpenIDCode(ctx context.Context, client *iam.OAuthClient, p AuthorizeParams, subject IdentitySubject) (string, error) {
	if !client.Enabled || client.ClientId != p.ClientID || p.ClientID == "" {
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
	// Reserve only after consent. Atomic Create spans replicas and the marker
	// lives for the session bucket's TTL, independent of code consumption.
	// Keep client input out of KV subjects and separate from sid and jti keys.
	digest := sha256.Sum256([]byte(p.ClientID + "\x00" + p.Nonce))
	if _, err := m.refreshKV.Create(fmt.Sprintf("oidc.nonce.%x", digest), []byte("1")); err != nil {
		if errors.Is(err, nats.ErrKeyExists) {
			return "", &authorizeRedirectError{"invalid_request", "nonce already used"}
		}
		return "", err
	}
	err = m.SaveAuthorizationCode(code, AuthorizationCode{
		ClientId: p.ClientID, RedirectURI: p.RedirectURI, CodeChallenge: p.CodeChallenge,
		Email: subject.Email, SessionEpoch: subject.SessionEpoch, SessionID: subject.SessionID,
		Scope: openIDScope, Nonce: p.Nonce,
	})
	if err != nil {
		return "", err
	}
	return code, nil
}

// The common redemption path has consumed the code and checked client,
// redirect and S256. Never take a nonce or a scope from the token request.
func (m *Manager) redeemOpenIDCode(ctx context.Context, rec AuthorizationCode, resources []string) (*OAuthTokens, error) {
	if rec.Scope != openIDScope || rec.ClientId == "" || !validNonce(rec.Nonce) || rec.Tenant != "" || len(rec.Audience) != 0 {
		return nil, errInvalidGrant("invalid sign-in code")
	}
	if nonEmptyCount(resources) != 0 {
		return nil, errInvalidTarget("openid is for sign-in only")
	}
	client, err := m.ResolveAuthorizeClient(ctx, rec.ClientId, rec.RedirectURI)
	if errors.Is(err, ErrAuthorizeClientUnknown) || errors.Is(err, ErrAuthorizeRedirectUnregistered) {
		return nil, errInvalidGrant("client registration changed")
	}
	if err != nil {
		return nil, errServer(errGrantUnavailable)
	}
	if !scopesRegistered(client.Scopes, openIDScope) {
		return nil, errInvalidGrant("client registration changed")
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
	ttl := min(5*time.Minute, m.accessTTL, m.sessionCeiling())
	if key == nil || kid == "" || m.issuerUrl == "" || ttl < time.Second {
		return nil, errServer(errGrantUnavailable)
	}
	now := m.clock()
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

// ValidateUserinfo accepts the existing tenant access credential and a
// dedicated UserInfo-only bearer. Neither an ID token nor an admin identity
// token is a UserInfo credential. Both paths still pass the plane policy.
func (m *Manager) ValidateUserinfo(raw string) (*auth.Claims, error) {
	c, err := m.Validator().Parse(raw)
	if err != nil {
		return nil, err
	}
	if c.TokenType == auth.TokenTypeAccess && c.Tenant != "" {
		return c, nil
	}
	if c.TokenType != userinfoType || c.Issuer != m.issuerUrl || c.Subject == "" || c.Scope != openIDScope || c.ClientId == "" {
		return nil, ErrInvalidToken
	}
	return c, nil
}
