// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-lwm2m-ingest/server"
)

// writeCertificate makes a self-signed certificate in dir and returns it with its file names.
func writeCertificate(t *testing.T, dir, name string) (pair tls.Certificate, cert, key string) {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, private.Public(), private)
	require.NoError(t, err)
	pkcs8, err := x509.MarshalPKCS8PrivateKey(private)
	require.NoError(t, err)
	cert, key = filepath.Join(dir, name+".pem"), filepath.Join(dir, name+".key")
	require.NoError(t, os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	require.NoError(t, os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}), 0o600))
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: private}, cert, key
}

// hack/x509-rig.sh reads "handshake error: alert" as the server's refusal, and anything else as a
// server that is not answering yet, which it retries.
func TestTheErrorTellsARefusalFromNoServer(t *testing.T) {
	dir := t.TempDir()
	own, ca, _ := writeCertificate(t, dir, "server")
	device, cert, key := writeCertificate(t, dir, "device")
	_, _, strangerKey := writeCertificate(t, dir, "stranger")
	counter := func(name string) prometheus.Counter {
		return prometheus.NewCounter(prometheus.CounterOpts{Name: name})
	}
	s, err := server.New(server.Config{
		Addr: "127.0.0.1:0", HandshakeTimeout: 2 * time.Second, MaxSessions: 4,
		Certificates:      map[string]string{fmt.Sprintf("%x", sha256.Sum256(device.Certificate[0])): "cert-1"},
		ServerCertificate: func() (*tls.Certificate, error) { return &own, nil },
	}, server.Metrics{Handshakes: counter("a"), HandshakeFailures: counter("b"),
		ActiveSessions: prometheus.NewGauge(prometheus.GaugeOpts{Name: "c"})})
	require.NoError(t, err)
	go func() { _ = s.Serve() }()
	addr := s.Addr().String()

	require.NoError(t, run(addr, "server", ca, cert, key, ""), "the listed certificate is answered")
	require.ErrorContains(t, run(addr, "server", ca, cert, strangerKey, ""), "handshake error: alert", "a certificate without its key")
	_, otherCert, otherKey := writeCertificate(t, dir, "other")
	require.ErrorContains(t, run(addr, "server", ca, otherCert, otherKey, ""), "handshake error: alert", "an unlisted certificate")

	s.Stop()
	err = run(addr, "server", ca, cert, key, "")
	require.Error(t, err, "nothing listens")
	require.NotContains(t, err.Error(), "alert")
}
