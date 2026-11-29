// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package brokerprobe

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	natsserver "github.com/nats-io/nats-server/v2/server"
)

// fakeMode is how the fake broker answers.
type fakeMode int

const (
	// fakeAccept answers PING with PONG: an open broker.
	fakeAccept fakeMode = iota
	// fakeAuthError answers CONNECT with the broker's authorization violation.
	fakeAuthError
	// fakeOtherError answers CONNECT with an -ERR that is not an authorization error.
	fakeOtherError
	// fakeSilent accepts the TCP connection and never sends INFO.
	fakeSilent
	// fakeSilentAfterConnect sends INFO, reads CONNECT and PING, and never answers —
	// what a client sees while an auth callout never replies.
	fakeSilentAfterConnect
	// fakeTLS announces tls_required and terminates TLS with a certificate the client's
	// CA did not sign.
	fakeTLS
)

// fakeBroker is a TCP listener that speaks just enough of the NATS client protocol to
// be classified, and records every protocol line the client sends.
type fakeBroker struct {
	ln   net.Listener
	mode fakeMode
	cert tls.Certificate

	mu    sync.Mutex
	lines []string
	done  chan struct{}
}

func startFakeBroker(t *testing.T, mode fakeMode) *fakeBroker {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fb := &fakeBroker{ln: ln, mode: mode, done: make(chan struct{})}
	if mode == fakeTLS {
		fb.cert, _ = selfSignedCert(t, "fake-broker")
	}
	go fb.serve()
	t.Cleanup(func() { _ = ln.Close(); <-fb.done })
	return fb
}

func (fb *fakeBroker) serve() {
	defer close(fb.done)
	conn, err := fb.ln.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if fb.mode == fakeSilent {
		// Hold the connection open until the client gives up.
		_, _ = conn.Read(make([]byte, 1))
		return
	}
	info := map[string]any{
		"server_id": "fake", "version": "2.10.0", "proto": 1, "max_payload": 1048576,
		"auth_required": true, "headers": true,
	}
	if fb.mode == fakeTLS {
		info["tls_required"] = true
	}
	b, _ := json.Marshal(info)
	if _, err := conn.Write([]byte("INFO " + string(b) + "\r\n")); err != nil {
		return
	}
	var rw net.Conn = conn
	if fb.mode == fakeTLS {
		tc := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{fb.cert}, MinVersion: tls.VersionTLS12})
		if err := tc.Handshake(); err != nil {
			return
		}
		rw = tc
	}
	r := bufio.NewReader(rw)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		fb.mu.Lock()
		fb.lines = append(fb.lines, line)
		fb.mu.Unlock()
		if !strings.HasPrefix(line, "PING") {
			continue
		}
		switch fb.mode {
		case fakeAccept:
			_, _ = rw.Write([]byte("PONG\r\n"))
		case fakeAuthError:
			_, _ = rw.Write([]byte("-ERR 'Authorization Violation'\r\n"))
			return
		case fakeOtherError:
			_, _ = rw.Write([]byte("-ERR 'Maximum Connections Exceeded'\r\n"))
			return
		case fakeSilentAfterConnect:
			// Never answer.
		}
	}
}

// recorded returns every line the client sent. It waits for the fake to finish with
// the connection, so the list is complete.
func (fb *fakeBroker) recorded(t *testing.T) []string {
	t.Helper()
	_ = fb.ln.Close()
	select {
	case <-fb.done:
	case <-time.After(15 * time.Second):
		t.Fatal("fake broker did not finish")
	}
	fb.mu.Lock()
	defer fb.mu.Unlock()
	return append([]string(nil), fb.lines...)
}

func (fb *fakeBroker) natsConfig() config.NatsConfiguration {
	addr := fb.ln.Addr().(*net.TCPAddr)
	return config.NatsConfiguration{Hostname: addr.IP.String(), Port: uint32(addr.Port)}
}

// probeFor builds a probe through the real constructor with a short timeout, so a
// silent broker costs a test one second rather than three.
func probeFor(t *testing.T, cfg config.NatsConfiguration) *Probe {
	t.Helper()
	p, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	p.timeout = time.Second
	return p
}

// credentialFields are every CONNECT field through which a NATS client can present a
// credential.
var credentialFields = []string{"user", "pass", "auth_token", "jwt", "nkey", "sig"}

// assertAnonymousWire checks the recorded bytes hold only CONNECT and PING, that both
// are there, and that CONNECT carries no credential field.
func assertAnonymousWire(t *testing.T, lines []string) {
	t.Helper()
	var sawConnect, sawPing bool
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "CONNECT "):
			sawConnect = true
			var fields map[string]any
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "CONNECT ")), &fields); err != nil {
				t.Fatalf("CONNECT is not JSON: %v", err)
			}
			for _, f := range credentialFields {
				if _, ok := fields[f]; ok {
					t.Errorf("CONNECT carries the credential field %q", f)
				}
			}
		case line == "PING":
			sawPing = true
		default:
			t.Errorf("the probe sent %q; only CONNECT and PING are allowed", line)
		}
	}
	if !sawConnect || !sawPing {
		t.Errorf("recorded %q; want one CONNECT and one PING", lines)
	}
}

func TestProbeClassifiesEachBrokerAnswer(t *testing.T) {
	cases := []struct {
		name string
		mode fakeMode
		want Result
		// wire is whether the client got as far as CONNECT, so the bytes can be checked.
		wire bool
	}{
		{"accepts", fakeAccept, Open, true},
		{"authorization violation", fakeAuthError, Refused, true},
		{"other -ERR", fakeOtherError, Unreachable, true},
		{"silent before INFO", fakeSilent, Unreachable, false},
		{"silent after CONNECT (callout never answers)", fakeSilentAfterConnect, Unreachable, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fb := startFakeBroker(t, tc.mode)
			got := probeFor(t, fb.natsConfig()).Classify(context.Background())
			if got != tc.want {
				t.Errorf("Classify = %q, want %q", got, tc.want)
			}
			lines := fb.recorded(t)
			if tc.wire {
				assertAnonymousWire(t, lines)
			} else if len(lines) != 0 {
				t.Errorf("recorded %q before INFO", lines)
			}
		})
	}
}

// A TLS failure must be Unreachable, never Refused: only the broker's own
// authorization error proves the boundary.
func TestProbeClassifiesATLSFailureAsUnreachable(t *testing.T) {
	fb := startFakeBroker(t, fakeTLS)
	_, otherCA := selfSignedCert(t, "some-other-ca")
	cfg := fb.natsConfig()
	cfg.Tls = config.NatsTlsConfiguration{Enabled: true, Ca: string(otherCA)}
	if got := probeFor(t, cfg).Classify(context.Background()); got != Unreachable {
		t.Errorf("Classify = %q, want %q", got, Unreachable)
	}
	if lines := fb.recorded(t); len(lines) != 0 {
		t.Errorf("the probe sent %q over a TLS session it should not have trusted", lines)
	}
}

func TestProbeClassifiesARefusedPortAsUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	_ = ln.Close()
	cfg := config.NatsConfiguration{Hostname: addr.IP.String(), Port: uint32(addr.Port)}
	if got := probeFor(t, cfg).Classify(context.Background()); got != Unreachable {
		t.Errorf("Classify = %q, want %q", got, Unreachable)
	}
}

// The fake fixes the wire; a real broker fixes the meaning. An embedded nats-server
// with no auth lets the probe in, and the same server with a static login refuses it.
func TestProbeAgainstARealBroker(t *testing.T) {
	cases := []struct {
		name string
		opts natsserver.Options
		want Result
	}{
		{"no auth", natsserver.Options{}, Open},
		{"static login", natsserver.Options{Username: "svc", Password: "s3cret-not-sent"}, Refused},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := tc.opts
			addr := startRealBroker(t, &opts)
			cfg := config.NatsConfiguration{Hostname: addr.IP.String(), Port: uint32(addr.Port)}
			if got := probeFor(t, cfg).Classify(context.Background()); got != tc.want {
				t.Errorf("Classify = %q, want %q", got, tc.want)
			}
		})
	}
}

// Over TLS the probe verifies the broker against the CA from the document.
func TestProbeOverTLSAgainstARealBroker(t *testing.T) {
	cert, caPEM := selfSignedCert(t, "real-broker")
	opts := &natsserver.Options{
		TLS: true, TLSTimeout: 5,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		Username:  "svc", Password: "s3cret-not-sent",
	}
	addr := startRealBroker(t, opts)
	cfg := config.NatsConfiguration{
		Hostname: addr.IP.String(), Port: uint32(addr.Port),
		Tls: config.NatsTlsConfiguration{Enabled: true, Ca: string(caPEM)},
	}
	if got := probeFor(t, cfg).Classify(context.Background()); got != Refused {
		t.Errorf("Classify = %q, want %q (the TLS handshake must succeed and the login be refused)", got, Refused)
	}
}

// The probe is anonymous by construction: a document that carries the shared service
// login must not lend it to the probe.
func TestProbeIgnoresTheDocumentsBrokerLogin(t *testing.T) {
	opts := &natsserver.Options{Username: "svc", Password: "s3cret-not-sent"}
	addr := startRealBroker(t, opts)
	cfg := config.NatsConfiguration{Hostname: addr.IP.String(), Port: uint32(addr.Port)}
	cfg.Auth.User = "svc"
	cfg.Auth.Password = "s3cret-not-sent"
	if got := probeFor(t, cfg).Classify(context.Background()); got != Refused {
		t.Errorf("Classify = %q, want %q: the probe presented the document's login", got, Refused)
	}
}

func TestNewRefusesAConfigurationItCannotProbe(t *testing.T) {
	cases := []struct {
		name string
		cfg  config.NatsConfiguration
	}{
		{"no hostname", config.NatsConfiguration{Port: 4222}},
		{"no port", config.NatsConfiguration{Hostname: "nats"}},
		{"port out of range", config.NatsConfiguration{Hostname: "nats", Port: 70000}},
		{"tls without a ca", config.NatsConfiguration{Hostname: "nats", Port: 4222, Tls: config.NatsTlsConfiguration{Enabled: true}}},
		{"tls with an unparseable ca", config.NatsConfiguration{Hostname: "nats", Port: 4222, Tls: config.NatsTlsConfiguration{Enabled: true, Ca: "not pem"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if p, err := New(tc.cfg); err == nil {
				t.Errorf("New = %+v, want an error", p)
			}
		})
	}
}

func startRealBroker(t *testing.T, opts *natsserver.Options) *net.TCPAddr {
	t.Helper()
	opts.Host = "127.0.0.1"
	opts.Port = -1
	opts.NoLog = true
	opts.NoSigs = true
	srv, err := natsserver.NewServer(opts)
	if err != nil {
		t.Fatalf("embedded nats server: %v", err)
	}
	go srv.Start()
	if !srv.ReadyForConnections(5 * time.Second) {
		t.Fatal("embedded nats server not ready")
	}
	t.Cleanup(func() {
		srv.Shutdown()
		srv.WaitForShutdown()
	})
	return srv.Addr().(*net.TCPAddr)
}

// selfSignedCert mints a self-signed certificate for 127.0.0.1 that is its own CA, and
// returns it with its PEM.
func selfSignedCert(t *testing.T, cn string) (tls.Certificate, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	cert, err := tls.X509KeyPair(certPEM, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	if err != nil {
		t.Fatal(err)
	}
	return cert, certPEM
}
