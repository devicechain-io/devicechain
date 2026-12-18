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
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	sessionCookie = "__Host-fleet"
	flowCookie    = "__Host-fleet-login"
)

var errSession = errors.New("invalid provider session")

// BrowserLogin is a public PKCE client. The provider redeems the code and
// discards both upstream tokens. Only the provider can open its cookies.
type BrowserLogin struct {
	issuer, origin string
	client         *http.Client
	config         oauth2.Config
	verifier       *oidc.IDTokenVerifier
	seal           cipher.AEAD
	assets         fs.FS
}

func httpsURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		!strings.ContainsAny(raw, "?#")
}

func NewBrowserLogin(issuer, origin, clientID string, key []byte, assets fs.FS) (*BrowserLogin, error) {
	return newBrowserLogin(issuer, origin, clientID, key, assets, nil)
}

func newBrowserLogin(issuer, origin, clientID string, key []byte, assets fs.FS, transport http.RoundTripper) (*BrowserLogin, error) {
	if !httpsURL(issuer) || !httpsURL(origin) || strings.Contains(strings.TrimPrefix(origin, "https://"), "/") ||
		strings.TrimSpace(clientID) == "" || len(key) != 32 || assets == nil {
		return nil, errors.New("browser login requires an HTTPS issuer and origin, client ID, 32-byte session key and console assets")
	}
	if _, err := fs.Stat(assets, "index.html"); err != nil {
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
	client := &http.Client{
		Timeout: 10 * time.Second, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	ctx := oidc.ClientContext(context.Background(), client)
	idp, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, errors.New("provider OIDC discovery failed")
	}
	var metadata struct {
		JWKS string `json:"jwks_uri"`
	}
	endpoint := idp.Endpoint()
	if idp.Claims(&metadata) != nil || !httpsURL(metadata.JWKS) || !httpsURL(endpoint.AuthURL) || !httpsURL(endpoint.TokenURL) {
		return nil, errors.New("invalid provider OIDC endpoints")
	}
	endpoint.AuthStyle = oauth2.AuthStyleInParams
	return &BrowserLogin{
		issuer: issuer, origin: origin, client: client, seal: seal, assets: assets,
		config: oauth2.Config{
			ClientID: clientID, RedirectURL: origin + "/auth/callback",
			Scopes: []string{oidc.ScopeOpenID}, Endpoint: endpoint,
		},
		verifier: idp.VerifierContext(ctx, &oidc.Config{ClientID: clientID, SupportedSigningAlgs: []string{oidc.RS256}}),
	}, nil
}

type loginFlow struct {
	State, Nonce, Verifier string
	Expires                int64
}

type browserSession struct {
	Subject, ID, Binding string
	Expires              int64
}

// Bind cookies to their purpose and this precise registration, including
// across a rolling change of issuer, client or console origin.
func (b *BrowserLogin) purpose(name string) []byte {
	return []byte(name + "\x00" + b.issuer + "\x00" + b.origin + "\x00" + b.config.ClientID)
}

func (b *BrowserLogin) cookie(w http.ResponseWriter, name string, value any) {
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
	http.SetCookie(w, c)
}

func (b *BrowserLogin) open(r *http.Request, name string, value any) error {
	cookies := r.CookiesNamed(name)
	if len(cookies) == 0 {
		return http.ErrNoCookie
	}
	if len(cookies) != 1 {
		return errSession
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookies[0].Value)
	if err != nil {
		return errSession
	}
	body, err := b.seal.Open(nil, nil, raw, b.purpose(name))
	if err != nil || json.Unmarshal(body, value) != nil {
		return errSession
	}
	return nil
}

func (b *BrowserLogin) login(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != b.origin {
		fail(w, http.StatusForbidden, "Forbidden")
		return
	}
	flow := loginFlow{
		State: rand.Text(), Nonce: rand.Text(), Verifier: oauth2.GenerateVerifier(),
		Expires: time.Now().Add(10 * time.Minute).Unix(),
	}
	b.cookie(w, flowCookie, flow)
	http.Redirect(w, r, b.config.AuthCodeURL(flow.State, oidc.Nonce(flow.Nonce),
		oauth2.S256ChallengeOption(flow.Verifier)), http.StatusSeeOther)
}

func (b *BrowserLogin) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	b.cookie(w, flowCookie, nil)
	session, err := b.redeem(r)
	if err != nil {
		b.cookie(w, sessionCookie, nil)
		http.Redirect(w, r, "/?signin=failed", http.StatusSeeOther)
		return
	}
	b.cookie(w, sessionCookie, session)
	http.Redirect(w, r, "/?signin=complete", http.StatusSeeOther)
}

func (b *BrowserLogin) redeem(r *http.Request) (browserSession, error) {
	var flow loginFlow
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || q.Has("error") || len(q["code"]) != 1 || q.Get("code") == "" ||
		len(q["state"]) != 1 || (q.Has("iss") && (len(q["iss"]) != 1 || q.Get("iss") != b.issuer)) ||
		b.open(r, flowCookie, &flow) != nil || flow.Expires <= time.Now().Unix() || q.Get("state") != flow.State {
		return browserSession{}, errSession
	}
	ctx := oidc.ClientContext(r.Context(), b.client)
	token, err := b.config.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(flow.Verifier))
	if err != nil {
		return browserSession{}, errSession
	}
	raw, _ := token.Extra("id_token").(string)
	id, err := b.verifier.Verify(ctx, raw)
	var claims struct {
		Party string `json:"azp"`
	}
	now := time.Now()
	if err != nil || id.Issuer != b.issuer || len(id.Audience) != 1 || id.Nonce != flow.Nonce ||
		id.Claims(&claims) != nil || (claims.Party != "" && claims.Party != b.config.ClientID) ||
		id.IssuedAt.IsZero() || id.IssuedAt.After(now.Add(time.Minute)) || !id.Expiry.After(now) ||
		strings.TrimSpace(id.Subject) == "" || len(id.Subject) > 255 || strings.ContainsRune(id.Subject, 0) {
		return browserSession{}, errSession
	}
	return browserSession{
		Subject: id.Subject, ID: rand.Text(), Binding: rand.Text(),
		Expires: min(id.Expiry.Unix(), now.Add(15*time.Minute).Unix()),
	}, nil
}

func (b *BrowserLogin) session(w http.ResponseWriter, r *http.Request) {
	var s browserSession
	err := b.open(r, sessionCookie, &s)
	if errors.Is(err, http.ErrNoCookie) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil || s.Expires <= time.Now().Unix() {
		fail(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"binding": s.Binding, "expires": s.Expires, "subject": s.Subject})
}

func (b *BrowserLogin) actor(r *http.Request) (Actor, error) {
	var s browserSession
	if len(r.Header.Values("Authorization")) != 0 || b.open(r, sessionCookie, &s) != nil || s.Expires <= time.Now().Unix() ||
		len(r.Header.Values("X-Fleet-Session")) != 1 || r.Header.Get("X-Fleet-Session") != s.Binding {
		return Actor{}, errSession
	}
	// OIDC sub is stable and never reassigned within an issuer. Use a separate
	// grant namespace per client, disjoint from legacy inc1. epoch grants.
	return Actor{Issuer: b.issuer, Subject: s.Subject, Incarnation: "oidc1." + b.config.ClientID, Sid: s.ID}, nil
}

func (b *BrowserLogin) console(api http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/provider/", api)
	mux.HandleFunc("POST /auth/login", b.login)
	mux.HandleFunc("GET /auth/callback", b.callback)
	mux.HandleFunc("GET /auth/session", b.session)
	mux.HandleFunc("POST /auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != b.origin {
			fail(w, http.StatusForbidden, "Forbidden")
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
