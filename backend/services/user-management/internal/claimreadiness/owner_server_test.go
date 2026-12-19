// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

// writePair mounts a new self-signed pair and returns the certificate PEM.
func writePair(t *testing.T, dir string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), DNSNames: []string{"user-management"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	require.NoError(t, err)
	private, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tls.crt"), cert, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tls.key"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}), 0o600))
	return cert
}

func TestSourceLimit(t *testing.T) {
	now := time.Now()
	rate := &sourceLimit{total: 3, perSource: 2, window: time.Second}
	require.True(t, rate.take("a", now))
	require.True(t, rate.take("a", now))
	require.False(t, rate.take("a", now), "its share")
	require.True(t, rate.take("b", now))
	require.False(t, rate.take("c", now), "the total")
	require.Len(t, rate.held, 2, "a refused source takes no memory")
	require.False(t, rate.take("a", now.Add(time.Second-1)))
	require.True(t, rate.take("a", now.Add(time.Second)), "the next window")

	held := &sourceLimit{total: 1, perSource: 1}
	require.True(t, held.take("a", now))
	require.False(t, held.take("b", now.Add(time.Hour)), "held, not timed")
	held.give("a")
	require.Empty(t, held.held)
	require.True(t, held.take("b", now))

	require.Equal(t, "10.0.0.1", sourceOf("10.0.0.1:99"))
	require.Equal(t, "::1", sourceOf("[::1]:99"))
}

func TestOwnerListenerClosesConnectionsOverTheLimit(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer inner.Close()
	l := boundedListener{inner, &sourceLimit{total: 5, perSource: 1}}
	accepted := make(chan net.Conn, 5)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			accepted <- c
		}
	}()
	dial := func() net.Conn {
		c, err := net.Dial("tcp", inner.Addr().String())
		require.NoError(t, err)
		t.Cleanup(func() { _ = c.Close() })
		require.NoError(t, c.SetReadDeadline(time.Now().Add(10*time.Second)))
		return c
	}
	dial()
	first := <-accepted
	_, err = dial().Read(make([]byte, 1))
	require.Error(t, err)
	require.NotErrorIs(t, err, os.ErrDeadlineExceeded, "the second connection was left open")
	require.Empty(t, accepted)
	require.NoError(t, first.Close())
	_ = first.Close() // closing twice gives one place back
	dial()
	defer (<-accepted).Close()
	require.Equal(t, 1, l.conns.count)
}

func TestOwnerServingPair(t *testing.T) {
	dir := t.TempDir()
	s := &servingPair{dir: dir}
	_, err := s.get(nil)
	require.Error(t, err, "nothing mounted")
	writePair(t, dir)
	first, err := s.get(nil)
	require.NoError(t, err)
	again, err := s.get(nil)
	require.NoError(t, err)
	require.Same(t, first, again, "an unchanged pair is not parsed again")
	writePair(t, dir)
	rotated, err := s.get(nil)
	require.NoError(t, err)
	require.NotEqual(t, first.Certificate, rotated.Certificate)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tls.key"), []byte("half written"), 0o600))
	kept, err := s.get(nil)
	require.NoError(t, err)
	require.Same(t, rotated, kept)
}

// mountCluster makes api the cluster and returns a census mount for it.
func mountCluster(t *testing.T, api *httptest.Server) string {
	t.Helper()
	u, err := url.Parse(api.URL)
	require.NoError(t, err)
	t.Setenv("KUBERNETES_SERVICE_HOST", u.Hostname())
	t.Setenv("KUBERNETES_SERVICE_PORT", u.Port())
	dir := t.TempDir()
	for name, data := range map[string][]byte{"namespace": []byte("ns"), "token": []byte("reviewer"),
		"ca.crt": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: api.Certificate().Raw})} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), data, 0o600))
	}
	return dir
}

// Reviews share one Kubernetes client. The token is read again for each.
func TestOwnerReviewsShareTheKubernetesClient(t *testing.T) {
	var conns atomic.Int32
	var bearer atomic.Value
	api := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bearer.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte("{}"))
	}))
	api.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	api.StartTLS()
	defer api.Close()
	dir := mountCluster(t, api)
	var shared clusterReview
	call := func(token string) *http.Client {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "token"), []byte(token), 0o600))
		access, err := readCluster(dir)
		require.NoError(t, err)
		client, _, err := shared.open(dir, access.ca)
		require.NoError(t, err)
		require.NoError(t, ownerReviewer{client: client, base: access.base, bearer: access.token}.api(t.Context(), "/x", nil, &struct{}{}))
		require.Equal(t, "Bearer "+token, bearer.Load())
		return client
	}
	first := call("one")
	require.Same(t, first, call("two"))
	require.EqualValues(t, 1, conns.Load(), "the second review opened a connection")

	client, _, err := shared.open(dir, writePair(t, t.TempDir()))
	require.NoError(t, err)
	require.NotSame(t, first, client, "a new cluster CA is trusted without a restart")
}

// Shutdown ends a request that is still working and returns only after its handler has.
func TestOwnerServerDrainsBeforeItStops(t *testing.T) {
	dir := t.TempDir()
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(writePair(t, dir)))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	service, stop := context.WithCancel(t.Context())
	defer stop()
	entered := make(chan struct{})
	var left atomic.Bool
	s := serveOwners(service, listener, dir, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		left.Store(true)
	}))
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "user-management"}}}
	defer client.CloseIdleConnections()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if resp, err := client.Get("https://" + listener.Addr().String()); err == nil {
			_ = resp.Body.Close()
		}
	}()
	<-entered
	stop()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.NoError(t, s.Shutdown(ctx))
	require.True(t, left.Load())
	<-done
	_, err = net.Dial("tcp", listener.Addr().String())
	require.Error(t, err, "still listening")
}

func TestOwnerServerIsOffWithoutAnAccountOrAPort(t *testing.T) {
	t.Setenv("DC_OWNER_DM_ACCOUNT", "")
	t.Setenv("DC_OWNER_CD_ACCOUNT", "")
	off := StartOwnerEnrolment(t.Context(), "acme", testOwnerIssuer{})
	require.Nil(t, off)
	require.NoError(t, off.Shutdown(t.Context()))
	// If another program already has the port, it is just as busy.
	if busy, err := net.Listen("tcp", ":"+cj.OwnerPort); err == nil {
		defer busy.Close()
	}
	t.Setenv("DC_OWNER_DM_ACCOUNT", "dm")
	require.Nil(t, StartOwnerEnrolment(t.Context(), "acme", testOwnerIssuer{}), "a port that cannot open registers nothing")
}
