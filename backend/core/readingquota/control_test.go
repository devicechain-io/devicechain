// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package readingquota

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

const NewTestIncarnation = "ABCDEFGHIJKLMNOPQRSTUVWXY2"

type testAuthority struct {
	mu       sync.Mutex
	requests []Issue
	issued   Source
	closed   Close
	probe    func(context.Context) error
}

func (a *testAuthority) Register(context.Context, Source) error { return nil }

func (a *testAuthority) Issue(_ context.Context, s Source, req Issue) (Grant, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.requests = append(a.requests, req)
	a.issued = s
	return Grant{ID: "GRANT", RequestID: req.RequestID, Generation: 2, Tokens: req.Tokens, Burst: MaxGrant, Open: true}, nil
}

func (a *testAuthority) Close(_ context.Context, _ Source, req Close) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = req
	return nil
}

func (a *testAuthority) Probe(ctx context.Context, _ Source) (Policy, error) {
	if a.probe != nil {
		return Policy{Generation: 2, Burst: MaxGrant}, a.probe(ctx)
	}
	return Policy{Generation: 2, Burst: MaxGrant}, nil
}

func quotaTestIdentity(t *testing.T, capability string, alter ...func(*x509.Certificate)) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	now := time.Now()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute),
		NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	rootDER, err := x509.CreateCertificate(rand.Reader, ca, ca, pub, key)
	require.NoError(t, err)
	root, err := x509.ParseCertificate(rootDER)
	require.NoError(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(root)
	clientPub, clientKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	uri, err := url.Parse(capability)
	require.NoError(t, err)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		URIs: []*url.URL{uri}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	for _, mutate := range alter {
		mutate(leaf)
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, root, clientPub, key)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{leafDER, rootDER}, PrivateKey: clientKey}, roots
}

func quotaTestServer(t *testing.T, handler http.Handler, sources *x509.CertPool) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	s := httptest.NewUnstartedServer(handler)
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	now := time.Now()
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute),
		NotAfter: now.Add(time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, key)
	require.NoError(t, err)
	s.TLS, err = ServerTLS(tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, sources)
	require.NoError(t, err)
	s.StartTLS()
	t.Cleanup(s.Close)
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	return s, roots
}

func TestMountedQuotaListenerRotatesIdentityAndClientCA(t *testing.T) {
	handler := Handler("dc", new(testAuthority), 1)
	initial, initialClientCA := quotaTestIdentity(t, "devicechain-reading-quota://dc/acme/capture")
	renewed, renewedClientCA := quotaTestIdentity(t, "devicechain-reading-quota://dc/acme/capture")
	initialTLS, initialServerCA := quotaTestServer(t, handler, initialClientCA)
	renewedTLS, renewedServerCA := quotaTestServer(t, handler, renewedClientCA)
	dir := t.TempDir()
	mount := func(server, source tls.Certificate) {
		t.Helper()
		mountPublisherIdentity(t, dir, "tls", server.Certificate[0], server.PrivateKey)
		writePublisherPEM(t, dir, "source-ca.crt", "CERTIFICATE", source.Certificate[1])
	}
	mount(initialTLS.TLS.Certificates[0], initial)
	server := httptest.NewUnstartedServer(handler)
	var err error
	server.TLS, err = LoadServerTLS(dir)
	require.NoError(t, err)
	server.StartTLS()
	t.Cleanup(server.Close)
	before, err := NewClient(server.URL, "dc", initial, initialServerCA, 1, 0)
	require.NoError(t, err)
	require.NoError(t, before.Probe(t.Context()))
	before.CloseIdleConnections()

	mount(renewedTLS.TLS.Certificates[0], renewed)
	after, err := NewClient(server.URL, "dc", renewed, renewedServerCA, 1, 0)
	require.NoError(t, err)
	require.NoError(t, after.Probe(t.Context()), "the listener must use the new identity and client CA without restart")
	after.CloseIdleConnections()
	untrusted, err := NewClient(server.URL, "dc", initial, renewedServerCA, 1, 0)
	require.NoError(t, err)
	require.Error(t, untrusted.Probe(t.Context()), "the listener must stop trusting the removed client CA")
	require.NoError(t, os.Remove(filepath.Join(dir, "source-ca.crt")))
	require.Error(t, after.Probe(t.Context()), "missing trust material must fail closed")
}

func TestControlBindsSourceAndValidatesBody(t *testing.T) {
	const user, password = "event-sources", "ordinary-area-password"
	broker, err := server.NewServer(&server.Options{
		Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true, Username: user, Password: password,
	})
	require.NoError(t, err)
	go broker.Start()
	require.True(t, broker.ReadyForConnections(5*time.Second))
	t.Cleanup(broker.Shutdown)
	live, err := nats.Connect(broker.ClientURL(), nats.UserInfo(user, password))
	require.NoError(t, err)
	t.Cleanup(live.Close)

	a := new(testAuthority)
	identity, sources := quotaTestIdentity(t, "devicechain-reading-quota://dc/acme/capture")
	s, roots := quotaTestServer(t, Handler("dc", a, 1), sources)
	client, err := NewClient(s.URL, "dc", identity, roots, 1, 0)
	require.NoError(t, err)
	t.Cleanup(client.CloseIdleConnections)
	send := func(client *http.Client, body string) int {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+"/issue", strings.NewReader(body))
		require.NoError(t, err)
		req.SetBasicAuth(user, password)
		req.Header.Set(incarnationHeader, NewTestIncarnation)
		resp, err := client.Do(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		return resp.StatusCode
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+"/issue", strings.NewReader(`{"RequestID":"NEW","Tokens":1,"MinTokens":1}`))
	require.NoError(t, err)
	req.SetBasicAuth(user, password)
	_, err = s.Client().Do(req)
	require.Error(t, err, "an ordinary broker login cannot complete the client TLS handshake")
	for _, body := range []string{
		`{"RequestID":"NEW","Tokens":1,"MinTokens":1,"Tenant":"other"}`,
		`{"RequestID":"NEW","Tokens":1,"MinTokens":1,"Holder":"another-process"}`,
		`{"RequestID":"NEW","Tokens":1,"MinTokens":1}{}`,
		`{"RequestID":"NEW","Tokens":`,
		`{"RequestID":"NEW","Tokens":0}`,
	} {
		require.Equal(t, http.StatusBadRequest, send(client.http, body))
	}
	a.mu.Lock()
	require.Empty(t, a.requests)
	a.mu.Unlock()

	otherInstance, otherRoots := quotaTestServer(t, Handler("other-instance", a, 1), sources)
	wrong, err := NewClient(otherInstance.URL, "dc", identity, otherRoots, 1, 0)
	require.NoError(t, err)
	t.Cleanup(wrong.CloseIdleConnections)
	_, err = wrong.Reserve(t.Context(), 3)
	require.ErrorIs(t, err, ErrPermission)

	r, err := client.Reserve(t.Context(), 3)
	require.NoError(t, err)
	require.False(t, r.Spend("other", "capture", 1))
	require.False(t, r.Spend("acme", "http", 1))
	require.True(t, r.Spend("acme", "capture", 3))
	require.NoError(t, r.Close(t.Context()))
	require.False(t, r.Spend("acme", "capture", 1))
	a.mu.Lock()
	defer a.mu.Unlock()
	require.Equal(t, client.Source(), a.issued)
	require.Equal(t, "acme", a.issued.Tenant)
	require.Equal(t, "capture", a.issued.Scope)
	require.Equal(t, Close{ID: "GRANT", Spent: 3, Generation: 2}, a.closed)
}

func TestControlRetriesAnAmbiguousIssueWithSameID(t *testing.T) {
	a := new(testAuthority)
	identity, sources := quotaTestIdentity(t, "devicechain-reading-quota://dc/acme/capture")
	handler := Handler("dc", a, 1)
	var once sync.Once
	s, roots := quotaTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		drop := false
		if r.URL.Path == "/issue" {
			once.Do(func() { drop = true })
		}
		if drop {
			handler.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler)
		}
		handler.ServeHTTP(w, r)
	}), sources)
	client, err := NewClient(s.URL, "dc", identity, roots, 1, 0)
	require.NoError(t, err)
	t.Cleanup(client.CloseIdleConnections)
	_, err = client.Reserve(t.Context(), 1)
	require.NoError(t, err)
	a.mu.Lock()
	defer a.mu.Unlock()
	require.Len(t, a.requests, 2)
	require.Equal(t, a.requests[0], a.requests[1])
}

func TestSaturatedControlDoesNotUseLiveReconnectBuffer(t *testing.T) {
	identity, sources := quotaTestIdentity(t, "devicechain-reading-quota://dc/acme/capture")
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	a := &testAuthority{probe: func(ctx context.Context) error {
		select {
		case entered <- struct{}{}:
		case <-release:
			return ErrUnavailable
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return ErrUnavailable
		}
	}}
	control, roots := quotaTestServer(t, Handler("dc", a, 2), sources)
	t.Cleanup(func() { close(release) })
	client, err := NewClient(control.URL, "dc", identity, roots, 1, 1)
	require.NoError(t, err)
	t.Cleanup(client.CloseIdleConnections)

	bufferCapacity := func(saturate bool) int {
		broker, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true})
		require.NoError(t, err)
		go broker.Start()
		defer broker.Shutdown()
		require.True(t, broker.ReadyForConnections(time.Second))
		disconnected := make(chan struct{}, 1)
		live, err := nats.Connect(broker.ClientURL(), nats.ReconnectBufSize(512), nats.MaxReconnects(-1),
			nats.DisconnectErrHandler(func(*nats.Conn, error) {
				select {
				case disconnected <- struct{}{}:
				default:
				}
			}))
		require.NoError(t, err)
		defer live.Close()
		broker.Shutdown()
		select {
		case <-disconnected:
		case <-time.After(time.Second):
			t.Fatal("live NATS did not enter reconnect")
		}
		if saturate {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var requests sync.WaitGroup
			defer func() {
				cancel()
				requests.Wait()
			}()
			start := func() {
				requests.Add(1)
				go func() {
					defer requests.Done()
					_ = client.Probe(ctx)
				}()
			}
			start()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("control did not begin its authenticated request")
			}
			start()
			require.Eventually(t, func() bool { return len(client.admitted) == 2 }, time.Second, time.Millisecond)
			require.ErrorIs(t, client.Probe(ctx), ErrBusy)
			require.Equal(t, 1, len(client.active))
		}
		for n := 0; n < 512; n++ {
			err := live.Publish("live.readings", []byte("sample"))
			if err != nil {
				require.ErrorIs(t, err, nats.ErrReconnectBufExceeded)
				return n
			}
		}
		t.Fatal("the live reconnect buffer never filled")
		return 0
	}
	baseline := bufferCapacity(false)
	require.Positive(t, baseline)
	require.Equal(t, baseline, bufferCapacity(true))
}

func TestSourceCapabilityHasNoQuotaGeneration(t *testing.T) {
	identity, _ := quotaTestIdentity(t, "devicechain-reading-quota://dc/acme/capture")
	cert, err := x509.ParseCertificate(identity.Certificate[0])
	require.NoError(t, err)
	source, ok := certificateSource(cert, "dc")
	require.True(t, ok)
	require.Equal(t, "acme", source.Tenant)
	require.Equal(t, "capture", source.Scope)
}

func TestProductionQuotaTLSRejectsInvalidClientCertificates(t *testing.T) {
	const capability = "devicechain-reading-quota://dc/acme/capture"
	for _, tc := range []struct {
		name    string
		alter   func(*x509.Certificate)
		foreign bool
	}{
		{name: "expired", alter: func(c *x509.Certificate) { c.NotAfter = time.Now().Add(-time.Second) }},
		{name: "foreign CA", alter: func(*x509.Certificate) {}, foreign: true},
		{name: "wrong EKU", alter: func(c *x509.Certificate) { c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			identity, trustedSources := quotaTestIdentity(t, capability, tc.alter)
			if tc.foreign {
				_, trustedSources = quotaTestIdentity(t, capability)
			}
			server, roots := quotaTestServer(t, Handler("dc", new(testAuthority), 1), trustedSources)
			client, err := NewClient(server.URL, "dc", identity, roots, 1, 0)
			require.NoError(t, err)
			t.Cleanup(client.CloseIdleConnections)
			err = client.attempt(t.Context(), "/register", []byte("null"), nil)
			require.ErrorIs(t, err, ErrUnavailable, "TLS must reject before the HTTP handler")
		})
	}
}

func TestSparkplugScopeCanBindAnyHostID(t *testing.T) {
	hostID := "Site / edge #? " + strings.Repeat("1", 500)
	scope := SparkplugScope(hostID)
	require.LessOrEqual(t, len(scope), 64)
	require.NotEqual(t, scope, SparkplugScope(hostID+"a"))
	identity, _ := quotaTestIdentity(t, "devicechain-reading-quota://dc/acme/"+scope)
	cert, err := x509.ParseCertificate(identity.Certificate[0])
	require.NoError(t, err)
	source, ok := certificateSource(cert, "dc")
	require.True(t, ok)
	require.Equal(t, scope, source.Scope)
}
