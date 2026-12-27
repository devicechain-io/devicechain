// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/devicechain-io/dc-fleet/commitpoint"
	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/httptransport"
	"gorm.io/gorm"
	strict "sigs.k8s.io/json"
)

type privateStanding struct {
	client                                     *http.Client
	endpoint, credential, issuer, id, callback string
}

func (p privateStanding) ask(ctx context.Context, s commitpoint.Session) (string, error) {
	body, _ := json.Marshal(struct{ Client, Callback, Principal, Sid, Incarnation string }{p.id, p.callback, s.Subject, s.Sid, s.Incarnation})
	req, err := http.NewRequestWithContext(ctx, "POST", p.endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+p.credential)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("standing returned HTTP %d", resp.StatusCode)
	}
	answer, err := io.ReadAll(io.LimitReader(resp.Body, 32))
	return string(answer), err
}

func (p privateStanding) SessionStanding(ctx context.Context, sessions []commitpoint.Session) ([]commitpoint.SessionStanding, error) {
	// One question each: a commit asks about every approver of one change.
	if len(sessions) == 0 || len(sessions) > commitpoint.MaxSessions {
		return nil, errors.New("invalid standing request")
	}
	answers := make([]commitpoint.SessionStanding, 0, len(sessions))
	for _, session := range sessions {
		if session.Issuer != p.issuer {
			return nil, errors.New("invalid standing request")
		}
		reply, err := p.ask(ctx, session)
		if err != nil || (reply != "active" && reply != "revoked") {
			return nil, errors.New("provider standing unavailable")
		}
		answers = append(answers, commitpoint.SessionStanding{Session: session, Standing: reply == "active"})
	}
	return answers, nil
}

// managed.json is the Managed list from the bootstrap inventory. Read the
// projected file again on every refresh, including after a Secret update.
func managedInventory(files fs.FS) (provider.ManagedKeyTrust, error) {
	var entries []struct {
		Issuer string
		Kids   []string
	}
	out := provider.ManagedKeyTrust{Issuers: map[string]struct{}{}, Fingerprints: map[string]struct{}{}}
	raw, err := fs.ReadFile(files, "managed.json")
	if err != nil {
		return out, err
	}
	if issues, err := strict.UnmarshalStrict(raw, &entries); err != nil || len(issues) != 0 || entries == nil {
		return out, errors.New("invalid managed.json")
	}
	for _, entry := range entries {
		if entry.Issuer == "" || len(entry.Kids) == 0 {
			return out, errors.New("incomplete managed issuer")
		}
		out.Issuers[entry.Issuer] = struct{}{}
		for _, kid := range entry.Kids {
			if kid == "" {
				return out, errors.New("missing managed key fingerprint")
			}
			out.Fingerprints[kid] = struct{}{}
		}
	}
	return out, nil
}

func consoleKey(name string) ([]byte, error) {
	key, err := base64.StdEncoding.Strict().DecodeString(os.Getenv(name))
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("%s must encode 32 bytes in base64", name)
	}
	return key, nil
}

// packagedHandler is the only HTTP composition point used by serve.
// A PEM validator is available exclusively for the API-only configuration.
func packagedHandler(ctx context.Context, db *gorm.DB, store provider.Store, validator *auth.Validator, issuer, release string, assets, files fs.FS, privateURL string) (http.Handler, error) {
	if validator != nil {
		return provider.NewReleaseHandler(store, validator.ValidateIdentity, issuer, release, 3*pollInterval)
	}
	origin, id := os.Getenv("DC_PROVIDER_ORIGIN"), os.Getenv("DC_PROVIDER_OIDC_CLIENT_ID")
	u, err := url.Parse(issuer)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.Path != "" || id == "" || origin == "" || issuer == origin {
		return nil, errors.New("console requires distinct HTTPS origins and a seeded client")
	}
	current, err := consoleKey("DC_PROVIDER_SESSION_KEY")
	if err != nil {
		return nil, err
	}
	var previous []byte
	if _, set := os.LookupEnv("DC_PROVIDER_PREVIOUS_KEY"); set {
		previous, err = consoleKey("DC_PROVIDER_PREVIOUS_KEY")
		if err != nil {
			return nil, err
		}
	}
	credential, err := consoleKey("DC_PROVIDER_STANDING")
	if err != nil {
		return nil, err
	}
	if bytes.Equal(current, credential) || bytes.Equal(previous, credential) || bytes.Equal(previous, current) {
		return nil, errors.New("console keys and standing credential must be distinct")
	}
	roots := x509.NewCertPool()
	ca, err := fs.ReadFile(files, "builtin.crt")
	if err != nil || !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("missing or invalid provider identity CA")
	}
	private, err := url.Parse(privateURL)
	if err != nil || private.Scheme != "https" || private.Hostname() == "" || private.Port() == "" {
		return nil, errors.New("missing private identity Service")
	}
	builtin := &provider.IssuerPins{PrivateAddress: private.Host, Issuer: issuer, ClientID: id, Roots: roots, DiscoveryURL: issuer + "/.well-known/openid-configuration", JWKSURL: issuer + "/oauth/jwks", AuthorizationURL: issuer + "/oauth/authorize", TokenURL: issuer + "/oauth/token", UserinfoURL: issuer + "/oauth/userinfo"}
	cfg := provider.KeyTrustConfig{Builtin: builtin, Managed: func(context.Context) (provider.ManagedKeyTrust, error) { return managedInventory(files) }}
	ext, hasIssuer := os.LookupEnv("DC_PROVIDER_EXTERNAL_ISSUER")
	client, hasClient := os.LookupEnv("DC_PROVIDER_EXTERNAL_CLIENT_ID")
	if hasIssuer || hasClient {
		var pins struct{ DiscoveryURL, JWKSURL, AuthorizationURL, TokenURL, UserinfoURL, Callback string }
		data, err := fs.ReadFile(files, "external.json")
		if err != nil {
			return nil, err
		}
		if issues, err := strict.UnmarshalStrict(data, &pins); err != nil || len(issues) != 0 || pins.Callback != origin+"/auth/callback/external" {
			return nil, errors.New("invalid external pins or callback")
		}
		ca, err := fs.ReadFile(files, "external.crt")
		externalRoots := x509.NewCertPool()
		if err != nil || !externalRoots.AppendCertsFromPEM(ca) {
			return nil, errors.New("missing or invalid external CA")
		}
		cfg.External = &provider.IssuerPins{Issuer: ext, ClientID: client, Roots: externalRoots, DiscoveryURL: pins.DiscoveryURL, JWKSURL: pins.JWKSURL, AuthorizationURL: pins.AuthorizationURL, TokenURL: pins.TokenURL, UserinfoURL: pins.UserinfoURL}
	}
	trust, err := provider.NewKeyTrust(cfg)
	if err != nil {
		return nil, err
	}
	transport := httptransport.New()
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, ServerName: u.Hostname(), MinVersion: tls.VersionTLS12}
	standing := privateStanding{client: &http.Client{Timeout: 5 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, endpoint: privateURL + "/private/fleet/standing", credential: os.Getenv("DC_PROVIDER_STANDING"), issuer: issuer, id: id, callback: origin + "/auth/callback/builtin"}
	browser, err := provider.NewBrowserLogin(origin, current, assets, *trust.BrowserIssuer(provider.IdentityIssuerBuiltin), trust.BrowserIssuer(provider.IdentityIssuerExternal), standing, db, previous)
	if err != nil {
		return nil, err
	}
	if err := browser.CheckStore(ctx); err != nil {
		return nil, fmt.Errorf("Fleet browser migration or grants unavailable: %w", err)
	}
	modes := []provider.IdentityIssuerMode{provider.IdentityIssuerBuiltin}
	if cfg.External != nil {
		modes = append(modes, provider.IdentityIssuerExternal)
	}
	for _, mode := range modes {
		if err := trust.Refresh(ctx, mode); err != nil {
			return nil, fmt.Errorf("%s key trust: %w", mode, err)
		}
	}
	if answer, err := standing.ask(ctx, commitpoint.Session{}); err != nil || answer != "registered" {
		return nil, errors.New("private provider standing unavailable or seeded client and builtin callback mismatch")
	}
	handler, err := provider.NewConsoleHandler(store, func(raw string) (*auth.Claims, error) { return trust.ValidateIdentity(ctx, raw) }, issuer, release, 3*pollInterval, browser)
	if err != nil {
		return nil, err
	}
	for _, mode := range modes {
		go trust.Run(ctx, mode)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/session" && !trust.Ready() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/auth/session" {
			w.Header().Set("X-Fleet-Builtin-Signer", trust.BuiltinSigner())
		}
		handler.ServeHTTP(w, r)
	}), nil
}

// Pin exactly the projections used by packagedHandler, including the
// managed deny list and optional external provider. No credentials enter it.
func verifyServingPin(issuer string, leaf []byte, files fs.FS, external bool, pin string) error {
	names := []string{"builtin.crt", "managed.json"}
	if external {
		names = append(names, "external.crt", "external.json")
	}
	trust := map[string][]byte{}
	for _, name := range names {
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return errors.New("provider trust projection unavailable")
		}
		trust[name] = data
	}
	raw, _ := json.Marshal([]any{issuer, leaf, trust})
	if fmt.Sprintf("%x", sha256.Sum256(raw)) != pin {
		return errors.New("provider serving certificate, issuer or trust changed")
	}
	return nil
}
