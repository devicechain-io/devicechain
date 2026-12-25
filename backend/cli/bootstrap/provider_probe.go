// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/httptransport"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type servingCertificate struct {
	version string
	leaf    []byte
	roots   *x509.CertPool
}

func (r *providerRollout) certificates(ctx context.Context) error {
	ca, err := os.ReadFile(r.o.ConsoleCA)
	if err != nil || len(ca) == 0 {
		return errors.New("invalid --console-ca")
	}
	for i, t := range r.routes {
		name, raw, flag := "fleet-identity-tls", r.trust["builtin.crt"], "--builtin-ca"
		if i == 1 {
			name, raw, flag = "fleet-tls", ca, "--console-ca"
		}
		secret, err := r.c.typed.CoreV1().Secrets(r.p.Namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil || secret.Immutable == nil || !*secret.Immutable || secret.DeletionTimestamp != nil || secret.UID == "" || secret.ResourceVersion == "" {
			return refuse(err, providerSecretError(name))
		}
		version := string(secret.UID) + "/" + secret.ResourceVersion
		prev := r.certs[i]
		if prev.version != "" && prev.version != version {
			return contradicts(fmt.Errorf("%s changed during rollout", name))
		}
		pair, err := tls.X509KeyPair(secret.Data["tls.crt"], secret.Data["tls.key"])
		if err != nil {
			return contradicts(fmt.Errorf("%s key pair invalid", name))
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil || leaf.VerifyHostname(t.origin.Hostname()) != nil {
			return contradicts(fmt.Errorf("%s hostname mismatch", name))
		}
		if time.Now().Before(leaf.NotBefore) || !time.Now().Before(leaf.NotAfter) {
			return contradicts(fmt.Errorf("%s certificate outside validity period", name))
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(raw) {
			return fmt.Errorf("invalid %s", flag)
		}
		chain := x509.NewCertPool()
		for _, der := range pair.Certificate[1:] {
			cert, err := x509.ParseCertificate(der)
			if err != nil {
				return providerSecretError(name)
			}
			chain.AddCert(cert)
		}
		if _, err := leaf.Verify(x509.VerifyOptions{DNSName: t.origin.Hostname(), Roots: roots, Intermediates: chain}); err != nil {
			return fmt.Errorf("%s chain untrusted by %s", name, flag)
		}
		// The Secret is the same one, so the operator's CA file changed.
		if prev.version != "" && (!bytes.Equal(prev.leaf, leaf.Raw) || !prev.roots.Equal(roots)) {
			return fmt.Errorf("%s changed during rollout", name)
		}
		r.certs[i] = servingCertificate{version, leaf.Raw, roots}
	}
	return nil
}

// The caller supplies a TCP destination, never a replacement HTTPS identity.
// No jar, proxy, credentials or automatic redirect. A failed verification,
// timeout or DNS error is never evidence of a closed listener.
func (r *providerRollout) request(ctx context.Context, i int, addr, path string, status int, closed bool) error {
	t := r.routes[i]
	cert := r.certs[i]
	tr := httptransport.New()
	tr.DisableKeepAlives = true
	// Judge the pinned leaf in the handshake, so that a peer which then never
	// answers is still reported as the wrong one.
	pin := func(state tls.ConnectionState) error {
		if len(state.VerifiedChains) == 0 || !bytes.Equal(state.PeerCertificates[0].Raw, cert.leaf) {
			return contradicts(fmt.Errorf("%s presented another certificate", t.section))
		}
		return nil
	}
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: cert.roots, VerifyConnection: pin}
	client := http.Client{Timeout: 8 * time.Second, Transport: httptransport.PresentHost(tr, t.origin.Host), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	failure := fmt.Errorf("%s Gateway HTTPS %s expected %d", t.section, path, status)
	method := http.MethodGet
	if path == "/provider/enroll" || path == "/private/fleet/standing" {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://"+addr+path, nil)
	if err != nil {
		return failure
	}
	resp, err := client.Do(req)
	if err != nil {
		if closed && i == 1 && errors.Is(err, io.EOF) && ctx.Err() == nil {
			return nil
		}
		return refuseHTTP(err, failure)
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		return refuseStatus(resp.StatusCode, failure)
	}
	if status == 404 {
		if resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("X-Fleet-External") != "" || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") {
			return contradicts(failure)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 128))
		if err != nil {
			return failure
		}
		if text := strings.TrimSpace(string(body)); text != "404 page not found" {
			return refuseBody(strings.HasPrefix("404 page not found", text), failure)
		}
	}
	if r.signer != "" && status == 204 && resp.Header.Get("X-Fleet-Builtin-Signer") != r.signer {
		return contradicts(failure)
	}
	if status == 200 {
		var doc struct {
			Issuer string
			JWKS   string `json:"jwks_uri"`
			Keys   []json.RawMessage
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 65536))
		if err != nil {
			return failure
		}
		if err := json.NewDecoder(bytes.NewReader(body)).Decode(&doc); err != nil {
			return refuseBody(errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF), failure)
		}
		if path == oidcPaths[0] && (doc.Issuer != r.p.Issuer || doc.JWKS != r.p.Issuer+oidcPaths[1]) || path == oidcPaths[1] && !matchesProviderSigner(doc.Keys, r.signer) {
			return contradicts(failure)
		}
	}
	return nil
}

func (r *providerRollout) issuerHTTPS(ctx context.Context, addr string, closed bool) error {
	for j, path := range oidcPaths {
		status := []int{200, 200, 400, 400, 401}[j]
		if closed {
			status = 404
		}
		if err := r.request(ctx, 0, addr, path, status, closed); err != nil {
			return err
		}
	}
	return nil
}

func (r *providerRollout) outside(ctx context.Context, g gatewayProof, open int) error {
	for _, host := range g.addresses {
		for i, t := range r.routes {
			port := t.origin.Port()
			if port == "" {
				port = "443"
			}
			addr := net.JoinHostPort(host, port)
			check := func(path string, code int) error { return r.request(ctx, i, addr, path, code, i >= open) }
			if i == 1 {
				status := 204
				if i >= open {
					status = 404
				}
				if err := check("/auth/session", status); err != nil {
					return err
				}
				continue
			}
			if err := r.issuerHTTPS(ctx, addr, i >= open); err != nil {
				return err
			}
			for _, path := range []string{"/provider/enroll", "/private/fleet/standing"} {
				if err := check(path, 404); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
