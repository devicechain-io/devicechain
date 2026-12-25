// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/devicechain-io/dc-fleet/commitpoint"
	"github.com/devicechain-io/dc-microservice/auth"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
)

const (
	sessionCookie = "__Host-fleet"
	flowCookie    = "__Host-fleet-login"
)

var errSession = errors.New("invalid provider session")

// BrowserLogin is a public PKCE client. The provider redeems the code and
// discards both upstream tokens. Only the provider can open its cookies.
type BrowserLogin struct {
	origin   string
	issuers  map[IdentityIssuerMode]browserClient
	standing BrowserStanding
	seal     cipher.AEAD
	assets   fs.FS

	db       *gorm.DB
	previous cipher.AEAD
}

type browserClient struct {
	issuer   string
	client   *http.Client
	config   oauth2.Config
	verifier IDTokenVerifier
}

func httpsURL(raw string) bool {
	return strings.HasPrefix(raw, "https://") && !strings.ContainsAny(raw, "?#") && auth.ValidateRedirectURI(raw) == nil
}

func NewBrowserLogin(origin string, key []byte, assets fs.FS, builtin BrowserIssuer, external *BrowserIssuer, standing BrowserStanding, db *gorm.DB, previous []byte) (*BrowserLogin, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Port() == "443" || u.Host != strings.ToLower(u.Host) || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("console origin requires a canonical host and port (omit :443)")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || strconv.FormatUint(n, 10) != port {
			return nil, errors.New("invalid console origin port")
		}
	}
	if db == nil {
		return nil, errors.New("missing Fleet session database")
	}
	if !httpsURL(origin) || strings.Contains(strings.TrimPrefix(origin, "https://"), "/") ||
		len(key) != 32 || assets == nil || standing == nil {
		return nil, errors.New("browser login requires an HTTPS origin, 32-byte session key, console assets and live standing")
	}
	if index, err := fs.Stat(assets, "index.html"); err != nil || !index.Mode().IsRegular() || index.Size() == 0 {
		return nil, errors.New("missing fleet console index")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	seal, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	b := &BrowserLogin{
		origin: origin, standing: standing, seal: seal, assets: assets,
		issuers: make(map[IdentityIssuerMode]browserClient), db: db,
	}
	if previous != nil {
		if len(previous) != 32 {
			return nil, errors.New("previous key must contain 32 bytes")
		}
		block, err := aes.NewCipher(previous)
		if err != nil {
			return nil, err
		}
		b.previous, err = cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return nil, err
		}
	}
	for mode, idp := range map[IdentityIssuerMode]*BrowserIssuer{IdentityIssuerBuiltin: &builtin, IdentityIssuerExternal: external} {
		if idp == nil {
			continue
		}
		if !httpsURL(idp.Issuer) || !httpsURL(idp.AuthURL) || !httpsURL(idp.TokenURL) ||
			idp.ClientID == "" || strings.ContainsAny(idp.ClientID, " \t\n\r\x00") ||
			idp.Verifier == nil || idp.Transport == nil || (mode == IdentityIssuerExternal && idp.Issuer == builtin.Issuer) {
			return nil, errors.New("invalid browser issuer, endpoints, client or trust configuration")
		}
		b.issuers[mode] = browserClient{
			issuer: idp.Issuer, verifier: idp.Verifier,
			client: &http.Client{
				Timeout: 10 * time.Second, Transport: idp.Transport,
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			},
			config: oauth2.Config{
				ClientID: idp.ClientID, RedirectURL: origin + "/auth/callback/" + string(mode),
				Scopes: []string{oidc.ScopeOpenID},
				Endpoint: oauth2.Endpoint{
					AuthURL: idp.AuthURL, TokenURL: idp.TokenURL, AuthStyle: oauth2.AuthStyleInParams,
				},
			},
		}
	}
	return b, nil
}

type registration struct {
	Mode IdentityIssuerMode
	Pin  string
}

func (c browserClient) registration(mode IdentityIssuerMode) registration {
	// Bind the complete registration without putting variable-length URLs in cookies.
	raw, _ := json.Marshal([3]string{c.issuer, c.config.ClientID, c.config.RedirectURL})
	return registration{mode, browserDigest(string(raw))}
}

type loginFlow struct {
	registration
	FlowID, ReturnTo       string
	State, Nonce, Verifier string
	Expires                int64
}

type browserSession struct {
	registration
	Subject, Incarnation, Sid string
	Binding, FlowID           string
	Expires                   int64
	// StepUp is when the built-in issuer took a one-time code, in Unix seconds. A sign-in with a
	// recovery code has none, and nor has a session an older replica sealed.
	StepUp int64 `json:",omitempty"`
}

func (b *BrowserLogin) purpose(name string) []byte {
	return []byte(name + "\x00" + b.origin)
}

func (b *BrowserLogin) cookie(w http.ResponseWriter, name string, value any) bool {
	c := &http.Cookie{Name: name, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode}
	if name == flowCookie {
		c.SameSite = http.SameSiteLaxMode // top-level redirect from the issuer
	}
	if value == nil {
		c.MaxAge = -1
	} else {
		raw, _ := json.Marshal(value) // loginFlow or browserSession, only strings and integers
		c.Value = base64.RawURLEncoding.EncodeToString(b.seal.Seal(nil, nil, raw, b.purpose(name)))
	}
	if len(c.String()) >= 4096 {
		return false
	}
	http.SetCookie(w, c)
	return true
}

func (b *BrowserLogin) open(r *http.Request, name string, value any) error {
	cookies := r.CookiesNamed(name)
	if len(cookies) == 0 {
		return http.ErrNoCookie
	}
	if len(cookies) != 1 {
		return errSession
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(cookies[0].Value)
	if err != nil {
		return errSession
	}
	body, err := b.seal.Open(nil, nil, raw, b.purpose(name))
	if err != nil && b.previous != nil {
		body, err = b.previous.Open(nil, nil, raw, b.purpose(name))
	}
	if err != nil || json.Unmarshal(body, value) != nil {
		return errSession
	}
	return nil
}

func (b *BrowserLogin) sameOrigin(r *http.Request) bool {
	return len(r.Header.Values("Origin")) == 1 && r.Header.Get("Origin") == b.origin
}

// Only console paths, without escaped separators, queries or fragments.
const maxReturnPath = 2048

var consolePath = regexp.MustCompile(`^/([A-Za-z0-9._~-]+/)*[A-Za-z0-9._~-]*$`)

func localReturn(path string) bool {
	return len(path) <= maxReturnPath && consolePath.MatchString(path) &&
		!strings.Contains(path+"/", "/../") && !strings.Contains(path+"/", "/./")
}

func (b *BrowserLogin) login(w http.ResponseWriter, r *http.Request) {
	if !b.sameOrigin(r) {
		fail(w, http.StatusForbidden, "Forbidden")
		return
	}
	mode := IdentityIssuerMode(r.PathValue("mode"))
	c, ok := b.issuers[mode]
	if !ok {
		fail(w, http.StatusNotFound, CodeNotFound)
		return
	}
	if err := r.ParseForm(); err != nil || len(r.Form["returnTo"]) > 1 {
		fail(w, http.StatusBadRequest, "InvalidReturnPath")
		return
	}
	target := r.Form.Get("returnTo")
	if target == "" {
		target = "/"
	}
	if !localReturn(target) {
		fail(w, http.StatusBadRequest, "InvalidReturnPath")
		return
	}
	flow := loginFlow{
		registration: c.registration(mode),
		FlowID:       rand.Text(),
		ReturnTo:     target,
		State:        rand.Text(),
		Nonce:        rand.Text(),
		Verifier:     oauth2.GenerateVerifier(),
		Expires:      time.Now().Add(10 * time.Minute).Unix(),
	}
	if !b.cookie(w, flowCookie, flow) {
		fail(w, http.StatusServiceUnavailable, "SignInUnavailable")
		return
	}
	http.Redirect(w, r, c.config.AuthCodeURL(flow.State, oidc.Nonce(flow.Nonce),
		oauth2.S256ChallengeOption(flow.Verifier)), http.StatusSeeOther)
}

func (b *BrowserLogin) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	var flow loginFlow
	session, err := b.redeem(r, &flow)
	if err != nil {
		target := "/?signin=failed"
		var issuerError externalError
		if errors.As(err, &issuerError) {
			target += "&issuerError=" + url.QueryEscape(string(issuerError))
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	if !b.cookie(w, sessionCookie, session) {
		http.Redirect(w, r, "/?signin=failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, flow.ReturnTo+"?signin=complete", http.StatusSeeOther)
}

type externalError string

func (e externalError) Error() string { return string(e) }

// Surface only protocol error codes, never arbitrary issuer descriptions.
func issuerFailure(code string) error {
	switch code {
	case "invalid_client", "unauthorized_client", "invalid_request", "invalid_grant", "invalid_scope", "access_denied", "unsupported_response_type", "server_error", "temporarily_unavailable":
		return externalError(code)
	}
	return errSession
}

func (b *BrowserLogin) redeem(r *http.Request, flow *loginFlow) (browserSession, error) {
	mode := IdentityIssuerMode(r.PathValue("mode"))
	c, ok := b.issuers[mode]
	q, err := url.ParseQuery(r.URL.RawQuery)
	if !ok || err != nil || len(q["state"]) != 1 || (q.Has("iss") && (len(q["iss"]) != 1 || q.Get("iss") != c.issuer)) ||
		b.open(r, flowCookie, flow) != nil || flow.registration != c.registration(mode) ||
		flow.FlowID == "" || !localReturn(flow.ReturnTo) || flow.Expires <= time.Now().Unix() || q.Get("state") != flow.State {
		return browserSession{}, errSession
	}
	if q.Has("error") || len(q["code"]) != 1 || q.Get("code") == "" {
		if mode == IdentityIssuerExternal && len(q["error"]) == 1 && !q.Has("code") {
			return browserSession{}, issuerFailure(q.Get("error"))
		}
		return browserSession{}, errSession
	}
	ctx := oidc.ClientContext(r.Context(), c.client)
	token, err := c.config.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(flow.Verifier))
	if err != nil {
		var failure *oauth2.RetrieveError
		if mode == IdentityIssuerExternal && errors.As(err, &failure) {
			return browserSession{}, issuerFailure(failure.ErrorCode)
		}
		return browserSession{}, errSession
	}
	raw, _ := token.Extra("id_token").(string)
	id, err := c.verifier.Verify(ctx, raw)
	var claims struct {
		Party string `json:"azp"`
	}
	now := time.Now()
	if err != nil || id == nil || id.Issuer != c.issuer || len(id.Audience) != 1 || id.Audience[0] != c.config.ClientID ||
		id.Nonce != flow.Nonce || id.Claims(&claims) != nil || (claims.Party != "" && claims.Party != c.config.ClientID) ||
		id.IssuedAt.Unix() <= 0 || id.IssuedAt.After(now.Add(time.Minute)) || !id.Expiry.After(now) ||
		strings.TrimSpace(id.Subject) == "" || len(id.Subject) > 255 || strings.ContainsRune(id.Subject, 0) {
		return browserSession{}, errSession
	}
	s := browserSession{registration: flow.registration, FlowID: flow.FlowID, Binding: rand.Text()}
	switch mode {
	case IdentityIssuerBuiltin:
		var first BuiltinIDTokenClaims
		if id.Claims(&first) != nil || strings.TrimSpace(first.Principal) == "" || first.SessionEpoch == "" || first.SessionID == "" ||
			first.AuthTime == nil || first.AuthTime.Unix() <= 0 || first.MfaTime == nil || first.MfaTime.Before(first.AuthTime.Time) ||
			first.MfaTime.After(now) || first.MfaTime.After(id.IssuedAt) ||
			(!slices.Equal(first.Amr, auth.AmrPasswordOTP()) && !slices.Equal(first.Amr, auth.AmrPasswordRecovery())) {
			return browserSession{}, errSession
		}
		s.Subject, s.Incarnation, s.Sid = first.Principal, auth.IdentityIncarnation(first.SessionEpoch), string(first.SessionID)
		// A recovery code signs in, but only a one-time code is evidence for an approval.
		if slices.Equal(first.Amr, auth.AmrPasswordOTP()) {
			s.StepUp = first.MfaTime.Unix()
		}
		s.Expires = min(id.Expiry.Unix(), now.Add(5*time.Minute).Unix())
		if err := b.stands(ctx, s); err != nil {
			return browserSession{}, err
		}
	case IdentityIssuerExternal:
		s.Subject, s.Incarnation, s.Sid = id.Subject, ExternalIdentityIncarnationPrefix+c.config.ClientID, rand.Text()
		s.Expires = min(id.Expiry.Unix(), now.Add(15*time.Minute).Unix())
	default:
		return browserSession{}, errSession
	}
	return s, b.promote(ctx, *flow, s)
}

func (b *BrowserLogin) stands(ctx context.Context, s browserSession) error {
	session := commitpoint.Session{Issuer: b.issuers[s.Mode].issuer, Subject: s.Subject, Incarnation: s.Incarnation, Sid: s.Sid}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	got, err := b.standing.SessionStanding(ctx, []commitpoint.Session{session})
	if err != nil || ctx.Err() != nil || len(got) != 1 || got[0].Session != session {
		return errStandingUnavailable
	}
	if !got[0].Standing || time.Now().Unix() >= s.Expires {
		if b.end(ctx, s, loginFlow{}) != nil {
			return errStandingUnavailable
		}
		return errSession
	}
	return nil
}

func (b *BrowserLogin) readSession(r *http.Request) (browserSession, error) {
	var s browserSession
	if len(r.Header.Values("Authorization")) != 0 {
		return s, errSession
	}
	if err := b.open(r, sessionCookie, &s); err != nil {
		return s, err
	}
	c, ok := b.issuers[s.Mode]
	if !ok || s.registration != c.registration(s.Mode) || s.Binding == "" || s.Expires <= time.Now().Unix() {
		return s, errSession
	}
	var count int64
	if err := b.live(r.Context(), s.FlowID, s.Mode).Where("subject = ?", s.Subject).Count(&count).Error; err != nil {
		return s, errStandingUnavailable
	}
	if count != 1 {
		return s, errSession
	}
	if s.Mode == IdentityIssuerBuiltin {
		return s, b.stands(r.Context(), s)
	}
	return s, nil
}

func (b *BrowserLogin) session(w http.ResponseWriter, r *http.Request) {
	_, external := b.issuers[IdentityIssuerExternal]
	w.Header().Set("X-Fleet-External", strconv.FormatBool(external))
	s, err := b.readSession(r)
	if errors.Is(err, errStandingUnavailable) {
		fail(w, http.StatusServiceUnavailable, "StandingUnavailable")
		return
	}
	if errors.Is(err, http.ErrNoCookie) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		b.cookie(w, sessionCookie, nil)
		fail(w, http.StatusUnauthorized, CodeUnauthorized)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"binding": s.Binding, "expires": s.Expires, "subject": s.Subject})
}

func (b *BrowserLogin) actor(w http.ResponseWriter, r *http.Request) (Actor, error) {
	if len(r.Header.Values("X-Fleet-Session")) != 1 || (r.Method == http.MethodPost && !b.sameOrigin(r)) {
		return Actor{}, errSession
	}
	s, err := b.readSession(r)
	if err != nil {
		if errors.Is(err, errSession) {
			b.cookie(w, sessionCookie, nil)
		}
		return Actor{}, err
	}
	if r.Header.Get("X-Fleet-Session") != s.Binding {
		return Actor{}, errSession
	}
	return Actor{Issuer: b.issuers[s.Mode].issuer, Subject: s.Subject, Incarnation: s.Incarnation, Sid: s.Sid, stepUp: s.StepUp,
		console: s.Mode == IdentityIssuerBuiltin}, nil
}

func (b *BrowserLogin) console(api http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/provider/", api)
	mux.HandleFunc("POST /auth/login/{mode}", b.login)
	mux.HandleFunc("GET /auth/callback/{mode}", b.callback)
	mux.HandleFunc("GET /auth/session", b.session)
	mux.HandleFunc("POST /auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if !b.sameOrigin(r) {
			fail(w, http.StatusForbidden, "Forbidden")
			return
		}
		var s browserSession
		var f loginFlow
		if err := b.open(r, sessionCookie, &s); err != nil && !errors.Is(err, http.ErrNoCookie) {
			fail(w, http.StatusUnauthorized, CodeUnauthorized)
			return
		}
		_ = b.open(r, flowCookie, &f)
		if err := b.end(r.Context(), s, f); err != nil {
			fail(w, http.StatusServiceUnavailable, "SignOutUnavailable")
			return
		}
		b.cookie(w, sessionCookie, nil)
		b.cookie(w, flowCookie, nil)
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	files := http.FileServerFS(b.assets)
	mux.Handle("GET /assets/", files)
	mux.Handle("GET /favicon.svg", files)
	index := func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, b.assets, "index.html")
	}
	mux.HandleFunc("GET /{$}", index)
	mux.HandleFunc("GET /projects/", index)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}
