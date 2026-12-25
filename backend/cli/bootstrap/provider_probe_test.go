// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	certutil "k8s.io/client-go/util/cert"
)

func TestProviderExposureHTTPS(t *testing.T) {
	raw, key, err := certutil.GenerateSelfSignedCertKey("fleet.example.org", nil, []string{"login.example.org"})
	require.NoError(t, err)
	pair, err := tls.X509KeyPair(raw, key)
	require.NoError(t, err)
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(raw))
	var open atomic.Int32
	var defect atomic.Value
	defect.Store("")
	var redirected atomic.Bool
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		d := defect.Load().(string)
		if req.URL.Path == "/redirect" {
			redirected.Store(true)
			w.WriteHeader(204)
			return
		}
		if req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" || req.TLS.ServerName == "" || !strings.HasPrefix(req.Host, req.TLS.ServerName+":") {
			w.WriteHeader(418)
			return
		}
		if req.TLS.ServerName == "fleet.example.org" {
			if req.Method != "GET" || req.URL.Path != "/auth/session" {
				w.WriteHeader(418)
				return
			}
			if d == "redirect" {
				http.Redirect(w, req, "/redirect", 302)
				return
			}
			if d == "200" {
				w.WriteHeader(200)
				return
			}
			if open.Load() == 2 || d == "console" {
				w.WriteHeader(204)
				return
			}
			http.NotFound(w, req)
			return
		}
		if req.TLS.ServerName != "login.example.org" {
			w.WriteHeader(418)
			return
		}
		switch req.URL.Path {
		case "/provider/enroll", "/private/fleet/standing":
			if req.Method != "POST" || d == req.URL.Path {
				http.Error(w, providerDryRunCanary, 403)
				return
			}
			http.NotFound(w, req)
		default:
			if open.Load() == 0 && d != "issuer" {
				http.NotFound(w, req)
				return
			}
			switch req.URL.Path {
			case oidcPaths[0]:
				if d == "other issuer" {
					fmt.Fprintf(w, `{"issuer":"https://other.example","jwks_uri":"https://%s/oauth/jwks"}`, req.Host)
					return
				}
				fmt.Fprintf(w, `{"issuer":"https://%s","jwks_uri":"https://%s/oauth/jwks"}`, req.Host, req.Host)
			case oidcPaths[1]:
				if d == "empty keys" {
					fmt.Fprint(w, `{"keys":[]}`)
					return
				}
				fmt.Fprint(w, `{"keys":[{}]}`)
			case oidcPaths[2], oidcPaths[3]:
				w.WriteHeader(400)
			case oidcPaths[4]:
				w.WriteHeader(401)
			default:
				w.WriteHeader(418)
			}
		}
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	defer server.Close()
	host, port, err := net.SplitHostPort(server.Listener.Addr().String())
	require.NoError(t, err)
	r := new(providerRollout)
	for i, name := range []string{"login.example.org", "fleet.example.org"} {
		r.routes[i].origin = &url.URL{Scheme: "https", Host: net.JoinHostPort(name, port)}
		r.certs[i] = servingCertificate{"1", pair.Certificate[0], roots}
	}
	r.p.Issuer = r.routes[0].origin.String()
	judge := func(ctx context.Context, stage int, bad string) {
		open.Store(int32(stage))
		defect.Store(bad)
		err := r.outside(ctx, gatewayProof{addresses: []string{host}}, stage)
		if bad == "" {
			require.NoError(t, err)
		} else {
			require.Error(t, err, bad)
			require.True(t, contradicted(err), "an answer that contradicts the publication: %s", bad)
			require.NotContains(t, err.Error(), providerDryRunCanary)
		}
	}
	for stage := range 3 {
		judge(t.Context(), stage, "")
		for _, path := range []string{"/provider/enroll", "/private/fleet/standing"} {
			judge(t.Context(), stage, path)
		}
	}
	defect.Store("")
	ep := providerEndpoint{name: "issuer", issuer: true}
	addr := server.Listener.Addr().String()
	require.NoError(t, r.privateHTTPS(t.Context(), ep, addr))
	for _, bad := range []string{"other issuer", "empty keys"} {
		defect.Store(bad)
		require.True(t, contradicted(r.privateHTTPS(t.Context(), ep, addr)), bad)
	}
	defect.Store("")
	r.certs[0].leaf = []byte("other leaf")
	require.True(t, contradicted(r.privateHTTPS(t.Context(), ep, addr)))
	r.certs[0].leaf = pair.Certificate[0]
	judge(t.Context(), 0, "console")
	judge(t.Context(), 0, "issuer")
	judge(t.Context(), 2, "redirect")
	require.False(t, redirected.Load())
	judge(t.Context(), 2, "200")
	r.certs[1].leaf = []byte("replaced")
	judge(t.Context(), 2, "leaf")
	r.certs[1].leaf = pair.Certificate[0]
	r.certs[1].roots = x509.NewCertPool()
	judge(t.Context(), 2, "roots")
	server.Close()
	err = r.privateHTTPS(t.Context(), ep, addr)
	require.Error(t, err)
	require.False(t, contradicted(err), "a lost connection is not an answer")
}
