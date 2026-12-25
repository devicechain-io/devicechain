// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-fleet/internal/provideridentitytest"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

func TestPrivateIssuerResolution(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "example.com" || r.TLS.ServerName != "example.com" {
			w.WriteHeader(400)
			return
		}
		w.WriteHeader(204)
	}))
	defer s.Close()
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	const host = "https://example.com"
	pins := IssuerPins{Issuer: host, DiscoveryURL: host, JWKSURL: host, AuthorizationURL: host, TokenURL: host, ClientID: "fleet", Roots: roots, PrivateAddress: s.Listener.Addr().String()}
	c, err := newIssuerKeyTrust(pins, IdentityIssuerBuiltin)
	require.NoError(t, err)
	c.client.Timeout = time.Second
	resp, err := c.client.Get(host)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, 204, resp.StatusCode)
	_, err = newIssuerKeyTrust(pins, IdentityIssuerExternal)
	require.Error(t, err)
}

type trustReply struct {
	metadata issuerMetadata
	body     []byte
	status   int
	redirect string
	wait     <-chan struct{}
	started  chan<- struct{}
}

type trustFixture struct {
	pins  IssuerPins
	reply atomic.Pointer[trustReply]
	hits  atomic.Int32
}

func newTrustFixture(t *testing.T, keys ...*rsa.PublicKey) *trustFixture {
	t.Helper()
	f := new(trustFixture)
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := f.reply.Load()
		switch r.URL.Path {
		case "/pinned/discovery":
			_ = json.NewEncoder(w).Encode(reply.metadata)
		case "/keys", "/redirect-target":
			f.hits.Add(1)
			if reply.redirect != "" && r.URL.Path == "/keys" {
				http.Redirect(w, r, reply.redirect, http.StatusFound)
				return
			}
			if reply.started != nil {
				reply.started <- struct{}{}
			}
			if reply.wait != nil {
				select {
				case <-r.Context().Done():
					return
				case <-reply.wait:
				}
			}
			if reply.status != 0 {
				w.WriteHeader(reply.status)
			}
			_, _ = w.Write(reply.body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	f.pins = IssuerPins{
		Issuer: s.URL + "/id", DiscoveryURL: s.URL + "/pinned/discovery",
		JWKSURL: s.URL + "/keys", AuthorizationURL: s.URL + "/authorize", TokenURL: s.URL + "/token",
		UserinfoURL: s.URL + "/userinfo", ClientID: "fleet-client", Roots: roots,
	}
	f.reply.Store(&trustReply{metadata: issuerMetadata{
		Issuer: f.pins.Issuer, JWKSURL: f.pins.JWKSURL, AuthorizationURL: f.pins.AuthorizationURL,
		TokenURL: f.pins.TokenURL, UserinfoURL: f.pins.UserinfoURL,
	}})
	f.setKeys(t, keys...)
	return f
}

func (f *trustFixture) setKeys(t *testing.T, keys ...*rsa.PublicKey) {
	t.Helper()
	body, err := auth.BuildJWKS(keys)
	require.NoError(t, err)
	f.change(func(r *trustReply) { r.body = body })
}

func (f *trustFixture) change(update func(*trustReply)) {
	copy := *f.reply.Load()
	update(&copy)
	f.reply.Store(&copy)
}

func trustKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	return key
}

func trustToken(t *testing.T, key *rsa.PrivateKey, kid, issuer, client, keyURL string) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
		Issuer: issuer, Subject: "operator", Audience: jwt.ClaimStrings{client},
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	})
	token.Header["kid"] = kid
	if keyURL != "" {
		token.Header["jku"] = keyURL
	}
	raw, err := token.SignedString(key)
	require.NoError(t, err)
	return raw
}

func (f *trustFixture) token(t *testing.T, key *rsa.PrivateKey) string {
	t.Helper()
	return trustToken(t, key, auth.Thumbprint(&key.PublicKey), f.pins.Issuer, f.pins.ClientID, "")
}

func noManagedKeys(context.Context) (ManagedKeyTrust, error) { return ManagedKeyTrust{}, nil }

func newFixtureTrust(t *testing.T, cfg KeyTrustConfig) (*KeyTrust, func(time.Duration)) {
	t.Helper()
	trust, err := NewKeyTrust(cfg)
	require.NoError(t, err)
	var elapsed atomic.Int64
	start := time.Now()
	trust.now = func() time.Time { return start.Add(time.Duration(elapsed.Load())) }
	t.Cleanup(func() {
		for _, issuer := range trust.issuers {
			issuer.client.CloseIdleConnections()
		}
	})
	return trust, func(d time.Duration) { elapsed.Add(int64(d)) }
}

func (t *KeyTrust) verifyFixture(ctx context.Context, mode IdentityIssuerMode, raw string) error {
	return t.VerifyIDTokenClaims(ctx, mode, raw, &jwt.RegisteredClaims{})
}

func TestKeyTrustPinsAreExactAndIssuerLocal(t *testing.T) {
	key, otherKey := trustKey(t), trustKey(t)
	for _, tc := range []struct {
		name   string
		mutate func(*trustReply)
	}{
		{"discovery issuer", func(r *trustReply) { r.metadata.Issuer += "/" }},
		{"JWKS endpoint", func(r *trustReply) { r.metadata.JWKSURL += "?different=1" }},
		{"authorization endpoint", func(r *trustReply) { r.metadata.AuthorizationURL += "/" }},
		{"token endpoint", func(r *trustReply) { r.metadata.TokenURL += "/" }},
		{"userinfo endpoint", func(r *trustReply) { r.metadata.UserinfoURL = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			builtin, external := newTrustFixture(t, &key.PublicKey), newTrustFixture(t, &otherKey.PublicKey)
			cache, advance := newFixtureTrust(t, KeyTrustConfig{Builtin: &builtin.pins, External: &external.pins, Managed: noManagedKeys})
			require.NotSame(t, cache.issuers[IdentityIssuerBuiltin].client.Transport, cache.issuers[IdentityIssuerExternal].client.Transport)
			ctx := t.Context()
			builtinToken, externalToken := builtin.token(t, key), external.token(t, otherKey)
			require.Error(t, cache.verifyFixture(ctx, IdentityIssuerBuiltin, builtinToken))
			require.NoError(t, cache.Refresh(ctx, IdentityIssuerBuiltin))
			require.NoError(t, cache.Refresh(ctx, IdentityIssuerExternal))
			require.NoError(t, cache.verifyFixture(ctx, IdentityIssuerBuiltin, builtinToken))
			builtin.change(tc.mutate)
			advance(time.Second)
			require.ErrorIs(t, cache.Refresh(ctx, IdentityIssuerBuiltin), errKeyTrustPin)
			require.ErrorIs(t, cache.verifyFixture(ctx, IdentityIssuerBuiltin, builtinToken), errKeyTrustPin)
			require.NoError(t, cache.verifyFixture(ctx, IdentityIssuerExternal, externalToken))
		})
	}
}

func TestKeyTrustHTTPSAndTLS(t *testing.T) {
	key := trustKey(t)
	f := newTrustFixture(t, &key.PublicKey)
	t.Run("HTTPS", func(t *testing.T) {
		pins := f.pins
		pins.Issuer = strings.Replace(pins.Issuer, "https://", "http://", 1)
		_, err := NewKeyTrust(KeyTrustConfig{Builtin: &pins, Managed: noManagedKeys})
		require.Error(t, err)
	})
	t.Run("TLS roots", func(t *testing.T) {
		pins := f.pins
		pins.Roots = x509.NewCertPool()
		cache, _ := newFixtureTrust(t, KeyTrustConfig{Builtin: &pins, Managed: noManagedKeys})
		require.ErrorIs(t, cache.Refresh(t.Context(), IdentityIssuerBuiltin), errKeyTrustPin)
		require.Zero(t, f.hits.Load())
	})
	t.Run("TLS hostname", func(t *testing.T) {
		pins := f.pins
		// The standard httptest certificate covers localhost and the loopback
		// IP, so an explicitly mismatched server name isolates this check.
		cache, _ := newFixtureTrust(t, KeyTrustConfig{Builtin: &pins, Managed: noManagedKeys})
		transport := cache.issuers[IdentityIssuerBuiltin].client.Transport.(*http.Transport)
		transport.TLSClientConfig.ServerName = "wrong.invalid"
		require.ErrorIs(t, cache.Refresh(t.Context(), IdentityIssuerBuiltin), errKeyTrustPin)
	})
}

func TestKeyTrustSignedPinsAndTokenURL(t *testing.T) {
	f := provideridentitytest.New(t)
	server := newTrustFixture(t, slices.Collect(maps.Values(f.BuiltinKeys))...)
	server.pins.Issuer = provideridentitytest.BuiltinIssuer
	server.pins.ClientID = provideridentitytest.ClientID
	server.change(func(r *trustReply) { r.metadata.Issuer = server.pins.Issuer })
	cache, _ := newFixtureTrust(t, KeyTrustConfig{Builtin: &server.pins, Managed: noManagedKeys})
	ctx := t.Context()
	require.NoError(t, cache.Refresh(ctx, IdentityIssuerBuiltin))
	require.NoError(t, cache.verifyFixture(ctx, IdentityIssuerBuiltin, f.BuiltinIDToken))
	require.Error(t, cache.verifyFixture(ctx, IdentityIssuerBuiltin, f.ManagedIDToken))
	require.ErrorIs(t, cache.verifyFixture(ctx, IdentityIssuerBuiltin, f.WrongKeyIDToken), jwt.ErrTokenSignatureInvalid)
	_, err := cache.ValidateIdentity(ctx, f.BuiltinBearer)
	require.NoError(t, err)
	_, err = cache.ValidateIdentity(ctx, f.BuiltinIDToken)
	require.Error(t, err)
	_, err = cache.ValidateIdentity(ctx, f.ManagedBearer)
	require.ErrorIs(t, err, jwt.ErrTokenInvalidIssuer)

	key := trustKey(t)
	server = newTrustFixture(t, &key.PublicKey)
	cache, advance := newFixtureTrust(t, KeyTrustConfig{Builtin: &server.pins, Managed: noManagedKeys})
	require.NoError(t, cache.Refresh(ctx, IdentityIssuerBuiltin))
	kid := auth.Thumbprint(&key.PublicKey)
	var otherHits atomic.Int32
	sink := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { otherHits.Add(1) }))
	defer sink.Close()
	require.ErrorIs(t, cache.verifyFixture(ctx, IdentityIssuerBuiltin,
		trustToken(t, key, kid, provideridentitytest.ManagedIssuer, server.pins.ClientID, "")), jwt.ErrTokenInvalidIssuer)
	require.ErrorIs(t, cache.verifyFixture(ctx, IdentityIssuerBuiltin,
		trustToken(t, key, kid, server.pins.Issuer, "other-client", "")), jwt.ErrTokenInvalidAudience)
	require.NoError(t, cache.verifyFixture(ctx, IdentityIssuerBuiltin,
		trustToken(t, key, kid, server.pins.Issuer, server.pins.ClientID, sink.URL)))
	advance(time.Second)
	require.Error(t, cache.verifyFixture(ctx, IdentityIssuerBuiltin,
		trustToken(t, key, "unknown", server.pins.Issuer, server.pins.ClientID, sink.URL)))
	require.Zero(t, otherHits.Load())
	require.EqualValues(t, 2, server.hits.Load())
}

type trustRoundTripFunc func(*http.Request) (*http.Response, error)

func (f trustRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestKeyTrustPeriodicRefreshUsesJitter(t *testing.T) {
	key := trustKey(t)
	body, err := auth.BuildJWKS([]*rsa.PublicKey{&key.PublicKey})
	require.NoError(t, err)
	synctest.Test(t, func(t *testing.T) {
		const base = "https://issuer.invalid"
		pins := IssuerPins{
			Issuer: base, DiscoveryURL: base + "/discovery", JWKSURL: base + "/keys",
			AuthorizationURL: base + "/authorize", TokenURL: base + "/token",
			ClientID: "client", Roots: x509.NewCertPool(),
		}
		md, err := json.Marshal(issuerMetadata{Issuer: pins.Issuer, JWKSURL: pins.JWKSURL,
			AuthorizationURL: pins.AuthorizationURL, TokenURL: pins.TokenURL})
		require.NoError(t, err)
		cache, err := NewKeyTrust(KeyTrustConfig{Builtin: &pins, Managed: noManagedKeys})
		require.NoError(t, err)
		mode := IdentityIssuerBuiltin
		stamps := make(chan time.Time)
		cache.issuers[mode].client.Transport = trustRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			data := md
			if r.URL.String() == pins.JWKSURL {
				stamps <- time.Now()
				data = body
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(data))}, nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		start := time.Now()
		go func() { done <- cache.Run(ctx, mode) }()
		first := <-stamps
		second := <-stamps
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
		require.Equal(t, start, first, "initial pass is immediate")
		require.Greater(t, second.Sub(first), 30*time.Second)
		require.Less(t, second.Sub(first), 33*time.Second)
	})
}

func TestKeyTrustManagedAndSharedSigningMaterial(t *testing.T) {
	key, other := trustKey(t), trustKey(t)
	ctx := t.Context()
	for _, pin := range []string{"issuer", "key"} {
		t.Run(pin, func(t *testing.T) {
			builtin, external := newTrustFixture(t, &key.PublicKey), newTrustFixture(t, &other.PublicKey)
			managedPin := true
			managed := func(context.Context) (ManagedKeyTrust, error) {
				if !managedPin {
					return ManagedKeyTrust{}, nil
				}
				if pin == "issuer" {
					return ManagedKeyTrust{Issuers: map[string]struct{}{external.pins.Issuer: {}}}, nil
				}
				return ManagedKeyTrust{Fingerprints: map[string]struct{}{auth.Thumbprint(&other.PublicKey): {}}}, nil
			}
			// An external provider may assign arbitrary IDs. Managed-key rejection
			// must still compare the key material.
			jwk := auth.PublicKeyToJWK(&other.PublicKey)
			jwk.Kid = "external-alias"
			doc, err := json.Marshal(auth.JWKS{Keys: []auth.JWK{jwk}})
			require.NoError(t, err)
			external.change(func(r *trustReply) { r.body = doc })
			token := trustToken(t, other, jwk.Kid, external.pins.Issuer, external.pins.ClientID, "")
			cache, advance := newFixtureTrust(t, KeyTrustConfig{Builtin: &builtin.pins, External: &external.pins, Managed: managed})
			require.NoError(t, cache.Refresh(ctx, IdentityIssuerBuiltin))
			require.ErrorIs(t, cache.Refresh(ctx, IdentityIssuerExternal), errKeyTrustPin)
			require.ErrorIs(t, cache.verifyFixture(ctx, IdentityIssuerExternal, token), errKeyTrustPin)
			managedPin = false
			advance(time.Second)
			require.NoError(t, cache.Refresh(ctx, IdentityIssuerExternal))
			require.NoError(t, cache.verifyFixture(ctx, IdentityIssuerExternal, token))
			managedPin = true
			advance(time.Second)
			require.ErrorIs(t, cache.Refresh(ctx, IdentityIssuerExternal), errKeyTrustPin)
			require.ErrorIs(t, cache.verifyFixture(ctx, IdentityIssuerExternal, token), errKeyTrustPin)
			require.NoError(t, cache.verifyFixture(ctx, IdentityIssuerBuiltin, builtin.token(t, key)))
		})
	}
	t.Run("shared signing material", func(t *testing.T) {
		builtin, external := newTrustFixture(t, &key.PublicKey), newTrustFixture(t, &other.PublicKey)
		cache, _ := newFixtureTrust(t, KeyTrustConfig{Builtin: &builtin.pins, External: &external.pins, Managed: noManagedKeys})
		jwk := auth.PublicKeyToJWK(&key.PublicKey)
		jwk.Kid = "different-id"
		body, err := json.Marshal(auth.JWKS{Keys: []auth.JWK{jwk}})
		require.NoError(t, err)
		external.change(func(r *trustReply) { r.body = body })
		require.NoError(t, cache.Refresh(ctx, IdentityIssuerBuiltin))
		require.ErrorIs(t, cache.Refresh(ctx, IdentityIssuerExternal), errKeyTrustPin)
		require.NoError(t, cache.verifyFixture(ctx, IdentityIssuerBuiltin, builtin.token(t, key)))
		require.ErrorIs(t, cache.verifyFixture(ctx, IdentityIssuerExternal,
			trustToken(t, key, jwk.Kid, external.pins.Issuer, external.pins.ClientID, "")), errKeyTrustPin)
	})
}

type refreshWaitContext struct {
	context.Context
	waiting chan<- struct{}
}

func (c refreshWaitContext) Done() <-chan struct{} {
	c.waiting <- struct{}{}
	return c.Context.Done()
}

func TestKeyTrustRotationOverlapAndSharedRefresh(t *testing.T) {
	old, next, missing := trustKey(t), trustKey(t), trustKey(t)
	f := newTrustFixture(t, &old.PublicKey)
	cache, advance := newFixtureTrust(t, KeyTrustConfig{Builtin: &f.pins, Managed: noManagedKeys})
	ctx, mode := t.Context(), IdentityIssuerBuiltin
	oldToken, newToken, missingToken := f.token(t, old), f.token(t, next), f.token(t, missing)
	require.NoError(t, cache.Refresh(ctx, mode))
	advance(time.Second)
	f.setKeys(t, &old.PublicKey, &next.PublicKey)
	started, release := make(chan struct{}, 8), make(chan struct{})
	f.change(func(r *trustReply) { r.started, r.wait = started, release })
	const waiters = 6
	results := make(chan error, waiters+1)
	go func() { results <- cache.verifyFixture(ctx, mode, newToken) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("unknown kid did not start a refresh")
	}
	waiting := make(chan struct{}, waiters)
	for range waiters {
		go func() {
			results <- cache.verifyFixture(refreshWaitContext{Context: ctx, waiting: waiting}, mode, newToken)
		}()
	}
	for range waiters {
		select {
		case <-waiting:
		case err := <-results:
			t.Fatalf("unknown kid waiter returned before the refresh finished: %v", err)
		case <-time.After(time.Second):
			t.Fatal("unknown kid waiter did not join the refresh")
		}
	}
	require.NoError(t, cache.verifyFixture(ctx, mode, oldToken), "known key remains available during the fetch")
	close(release)
	for range waiters + 1 {
		require.NoError(t, <-results)
	}
	require.EqualValues(t, 2, f.hits.Load())
	require.ErrorIs(t, cache.verifyFixture(ctx, mode, missingToken), errKeyUnknown)
	require.EqualValues(t, 2, f.hits.Load(), "a miss inside the limit does not fetch")

	advance(time.Second)
	f.setKeys(t, &next.PublicKey)
	require.NoError(t, cache.Refresh(ctx, mode))
	require.ErrorIs(t, cache.verifyFixture(ctx, mode, oldToken), errKeyUnknown, "an omitted key is dropped")
	require.NoError(t, cache.verifyFixture(ctx, mode, newToken))
	advance(time.Second)
	require.ErrorIs(t, cache.verifyFixture(ctx, mode, missingToken), errKeyUnknown, "a key still absent after refresh fails")
	require.EqualValues(t, 4, f.hits.Load())
}

func TestKeyTrustFailedFetchKeepsOriginalExpiry(t *testing.T) {
	key, other := trustKey(t), trustKey(t)
	for _, tc := range []struct {
		name     string
		change   func(*trustReply)
		jwksHits int32
	}{
		{"503", func(r *trustReply) { r.status = http.StatusServiceUnavailable }, 1},
		{"other status", func(r *trustReply) { r.status = http.StatusAccepted }, 1},
		{"200 empty set", func(r *trustReply) { r.body = []byte(`{"keys":[]}`) }, 1},
		{"200 malformed body", func(r *trustReply) { r.body = []byte(`{"keys":`) }, 1},
		{"200 oversized body", func(r *trustReply) {
			r.body = append(append([]byte{}, r.body...), strings.Repeat(" ", 64<<10)...)
		}, 1},
		{"redirect", func(r *trustReply) { r.redirect = "/redirect-target" }, 1},
		{"incomplete discovery", func(r *trustReply) { r.metadata.Issuer = "" }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			builtin, external := newTrustFixture(t, &key.PublicKey), newTrustFixture(t, &other.PublicKey)
			cache, advance := newFixtureTrust(t, KeyTrustConfig{Builtin: &builtin.pins, External: &external.pins, Managed: noManagedKeys})
			ctx, mode := t.Context(), IdentityIssuerBuiltin
			token := builtin.token(t, key)
			require.False(t, cache.Ready())
			require.NoError(t, cache.Refresh(ctx, mode), "a valid 200 needs no freshness header")
			require.True(t, cache.Ready(), "an external outage leaves built-in sign-in available")
			advance(4*time.Minute + 30*time.Second)
			require.NoError(t, cache.Refresh(ctx, IdentityIssuerExternal))

			require.True(t, cache.Ready())
			initial := *builtin.reply.Load()
			builtin.change(tc.change)
			require.Error(t, cache.Refresh(ctx, mode))
			require.Equal(t, 1+tc.jwksHits, builtin.hits.Load(), "a redirect target must never be fetched")
			advance(30*time.Second - time.Nanosecond)
			require.NoError(t, cache.verifyFixture(ctx, mode, token), "the last good keys still work")
			advance(time.Nanosecond)
			require.False(t, cache.Ready())
			require.Error(t, cache.verifyFixture(ctx, mode, token), "a failed fetch cannot renew cache age")
			require.NoError(t, cache.verifyFixture(ctx, IdentityIssuerExternal, external.token(t, other)))

			builtin.reply.Store(&initial)
			require.NoError(t, cache.Refresh(ctx, mode))
			require.NoError(t, cache.verifyFixture(ctx, mode, token))
		})
	}
}

func TestKeyTrustFetchDeadline(t *testing.T) {
	key := trustKey(t)
	f := newTrustFixture(t, &key.PublicKey)
	cache, advance := newFixtureTrust(t, KeyTrustConfig{Builtin: &f.pins, Managed: noManagedKeys})
	mode, token := IdentityIssuerBuiltin, f.token(t, key)
	require.NoError(t, cache.Refresh(t.Context(), mode))
	require.True(t, cache.Ready())
	advance(4*time.Minute + 30*time.Second)
	f.change(func(r *trustReply) { r.wait = make(chan struct{}) })
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	require.ErrorIs(t, cache.Refresh(ctx, mode), context.DeadlineExceeded)
	require.NoError(t, ctx.Err(), "the fetch's own deadline fired, not the caller's longer one")
	advance(30*time.Second - time.Nanosecond)
	require.NoError(t, cache.verifyFixture(t.Context(), mode, token))
	advance(time.Nanosecond)
	require.Error(t, cache.verifyFixture(t.Context(), mode, token))
}

func TestKeyTrustPEMCompatibilityAndMixedConfig(t *testing.T) {
	key := trustKey(t)
	pem, err := auth.EncodePublicKeyPEM(&key.PublicKey)
	require.NoError(t, err)
	cache, err := NewKeyTrust(KeyTrustConfig{PEM: pem})
	require.NoError(t, err)
	bearer, err := auth.NewIssuer(key, "legacy-non-https-issuer", time.Minute, time.Hour).
		IssueIdentity("operator", "epoch", "sid", nil, nil, "original")
	require.NoError(t, err)
	claims, err := cache.ValidateIdentity(t.Context(), bearer.Token)
	require.NoError(t, err)
	require.Equal(t, "legacy-non-https-issuer", claims.Issuer)
	for _, cfg := range []KeyTrustConfig{{PEM: pem, Builtin: &IssuerPins{}}, {PEM: pem, External: &IssuerPins{}}} {
		_, err := NewKeyTrust(cfg)
		require.Error(t, err)
	}
}
