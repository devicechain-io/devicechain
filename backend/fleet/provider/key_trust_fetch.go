// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/httptransport"
	"github.com/golang-jwt/jwt/v5"
)

const maxTrustDocumentBytes = 64 << 10

// IssuerPins are installed out of band. Discovery is checked against these
// exact strings on every refresh. An empty UserinfoURL pins its absence.
type IssuerPins struct {
	// PrivateAddress overrides only TCP resolution for the built-in identity Service.
	PrivateAddress   string
	Issuer           string
	DiscoveryURL     string
	JWKSURL          string
	AuthorizationURL string
	TokenURL         string
	UserinfoURL      string
	ClientID         string
	Roots            *x509.CertPool
}

type issuerMetadata struct {
	Issuer           string `json:"issuer"`
	JWKSURL          string `json:"jwks_uri"`
	AuthorizationURL string `json:"authorization_endpoint"`
	TokenURL         string `json:"token_endpoint"`
	UserinfoURL      string `json:"userinfo_endpoint"`
}

type issuerKeyTrust struct {
	pins   IssuerPins
	client *http.Client
	parser *jwt.Parser
	mode   IdentityIssuerMode

	// Protected by KeyTrust.mu. Keep the last snapshot even when blocked,
	// so its key material still participates in the cross-issuer check.
	snapshot    *keySnapshot
	freshAt     time.Time
	blocked     error
	lastAttempt time.Time
	inflight    *keyRefresh
}

// ValidateURLs is the check a serving console applies before it fetches anything.
// Its errors name a pin and never its value.
func (pins IssuerPins) ValidateURLs() error {
	for name, raw := range map[string]string{
		"issuer": pins.Issuer, "discovery": pins.DiscoveryURL, "JWKS": pins.JWKSURL,
		"authorization": pins.AuthorizationURL, "token": pins.TokenURL, "userinfo": pins.UserinfoURL,
	} {
		if name == "userinfo" && raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || !strings.HasPrefix(raw, "https://") || u.Hostname() == "" ||
			u.User != nil || strings.HasSuffix(u.Host, ":") || strings.Contains(raw, "#") || (name == "issuer" && strings.Contains(raw, "?")) {
			return fmt.Errorf("invalid absolute HTTPS %s pin", name)
		}
		if port := u.Port(); port != "" {
			if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
				return fmt.Errorf("invalid HTTPS port for %s pin", name)
			}
		}
	}
	return nil
}

func newIssuerKeyTrust(pins IssuerPins, mode IdentityIssuerMode) (*issuerKeyTrust, error) {
	if pins.Roots == nil || strings.TrimSpace(pins.ClientID) == "" {
		return nil, errors.New("TLS roots and an exact client ID are required")
	}
	if err := pins.ValidateURLs(); err != nil {
		return nil, err
	}
	transport := httptransport.New()
	transport.TLSClientConfig = &tls.Config{RootCAs: pins.Roots.Clone(), MinVersion: tls.VersionTLS12}
	if pins.PrivateAddress != "" {
		if mode != IdentityIssuerBuiltin {
			return nil, errors.New("private identity resolution requires the built-in issuer")
		}
		dial := transport.DialContext
		transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dial(ctx, network, pins.PrivateAddress)
		}
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &issuerKeyTrust{
		pins: pins, client: client, mode: mode,
		parser: jwt.NewParser(jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(pins.Issuer),
			jwt.WithAudience(pins.ClientID), jwt.WithExpirationRequired()),
	}, nil
}

func (c *issuerKeyTrust) fetch(ctx context.Context) (*keySnapshot, error) {
	discovery, err := c.fetchDocument(ctx, c.pins.DiscoveryURL)
	if err != nil {
		return nil, fmt.Errorf("fetching issuer discovery: %w", err)
	}
	var md issuerMetadata
	if err := json.Unmarshal(discovery, &md); err != nil {
		return nil, fmt.Errorf("invalid discovery document: %w", err)
	}
	if md.Issuer == "" || md.JWKSURL == "" || md.AuthorizationURL == "" || md.TokenURL == "" {
		return nil, errors.New("issuer discovery is missing required fields")
	}
	if md.Issuer != c.pins.Issuer || md.JWKSURL != c.pins.JWKSURL ||
		md.AuthorizationURL != c.pins.AuthorizationURL || md.TokenURL != c.pins.TokenURL ||
		md.UserinfoURL != c.pins.UserinfoURL {
		return nil, fmt.Errorf("%w: issuer discovery differs from installed pins", errKeyTrustPin)
	}
	body, err := c.fetchDocument(ctx, c.pins.JWKSURL)
	if err != nil {
		return nil, fmt.Errorf("fetching issuer JWKS: %w", err)
	}
	set, err := auth.ParseJWKS(body)
	if err != nil {
		return nil, err
	}
	keys := make(map[string]*rsa.PublicKey)
	fingerprints := make(map[string]struct{})
	for _, jwk := range set.Keys {
		if jwk.Kty != "RSA" || (jwk.Use != "" && jwk.Use != "sig") || (jwk.Alg != "" && jwk.Alg != "RS256") {
			continue
		}
		key, err := jwk.PublicKey()
		if err != nil || key.N.BitLen() < auth.KeyBits || key.E%2 != 1 || jwk.Kid == "" || keys[jwk.Kid] != nil {
			return nil, errors.New("JWKS has an invalid or ambiguous RSA signing key")
		}
		fingerprint := auth.Thumbprint(key)
		if c.mode == IdentityIssuerBuiltin && jwk.Kid != fingerprint {
			return nil, fmt.Errorf("%w: builtin key ID differs from fingerprint", errKeyTrustPin)
		}
		keys[jwk.Kid] = key
		fingerprints[fingerprint] = struct{}{}
	}
	if len(keys) == 0 {
		return nil, errors.New("JWKS has no eligible signing keys")
	}
	return &keySnapshot{keys: keys, fingerprints: fingerprints, validator: auth.NewValidatorFromKeys(keys)}, nil
}

func (c *issuerKeyTrust) fetchDocument(ctx context.Context, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := c.client.Do(req)
	if err != nil {
		var certErr *tls.CertificateVerificationError
		if errors.As(err, &certErr) {
			return nil, fmt.Errorf("%w: %v", errKeyTrustPin, err)
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("issuer endpoint returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTrustDocumentBytes+1))
	if len(body) > maxTrustDocumentBytes {
		return nil, fmt.Errorf("issuer document exceeds %d bytes", maxTrustDocumentBytes)
	}
	return body, err
}
