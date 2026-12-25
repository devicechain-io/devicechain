// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/x509trust"
	piondtls "github.com/pion/dtls/v3"
	coapdtls "github.com/plgd-dev/go-coap/v3/dtls"
	"github.com/plgd-dev/go-coap/v3/message/codes"
	udpclient "github.com/plgd-dev/go-coap/v3/udp/client"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newCertificate(t *testing.T, name string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{name}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, key.Public(), key)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func fingerprint(c tls.Certificate) string { return fmt.Sprintf("%x", sha256.Sum256(c.Certificate[0])) }

func dialCertificate(t *testing.T, addr string, certs ...tls.Certificate) (*udpclient.Conn, error) {
	t.Helper()
	return coapdtls.Dial(addr, &piondtls.Config{Certificates: certs, InsecureSkipVerify: true,
		CipherSuites: []piondtls.CipherSuiteID{piondtls.TLS_ECDHE_ECDSA_WITH_AES_128_CCM_8}})
}

// served says whether the connection works: a server that refuses the client's last flight can
// leave the dial itself successful.
func served(conn *udpclient.Conn, err error) bool {
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, err := conn.Get(ctx, healthPath)
	return err == nil && resp.Code() == codes.Content
}

func certificateConfig(t *testing.T, listed tls.Certificate) Config {
	own := newCertificate(t, "server")
	return Config{HandshakeTimeout: 2 * time.Second, Certificates: map[string]string{fingerprint(listed): "cert-1"},
		ServerCertificate: func() (*tls.Certificate, error) { return &own, nil }}
}

// A listed certificate connects, and a pre-shared key client on the same port is asked for none.
func TestAListedCertificateConnectsBesidePreSharedKeys(t *testing.T) {
	device := newCertificate(t, "device")
	s, _ := startServer(t, certificateConfig(t, device))
	assert.True(t, served(dialCertificate(t, s.Addr().String(), device)), "a listed certificate")
	assert.True(t, served(dialCoap(t, s.Addr().String(), testIdentity, testPSK)), "a pre-shared key beside it")
	assert.False(t, served(dialCoap(t, s.Addr().String(), "nobody", testPSK)), "an unknown pre-shared key identity")
}

// The attacks at the handshake: any self-made certificate, none at all, and a copy of a listed
// certificate (it is public) presented without its key.
func TestTheHandshakeRefusesACertificateThatIsNotTheDevices(t *testing.T) {
	device, stranger := newCertificate(t, "device"), newCertificate(t, "device")
	s, m := startServer(t, certificateConfig(t, device))
	addr := s.Addr().String()

	assert.False(t, served(dialCertificate(t, addr, stranger)), "an unlisted certificate")
	assert.Equal(t, 1.0, testutil.ToFloat64(m.HandshakeFailures), "the refusal is counted")
	assert.False(t, served(dialCertificate(t, addr)), "no certificate")
	stolen := tls.Certificate{Certificate: device.Certificate, PrivateKey: stranger.PrivateKey}
	assert.False(t, served(dialCertificate(t, addr, stolen)), "a listed certificate without its key")
	long := device
	for len(long.Certificate) <= x509trust.MaxPresentedCerts {
		long.Certificate = append(long.Certificate, stranger.Certificate[0])
	}
	assert.False(t, served(dialCertificate(t, addr, long)), "a chain longer than any device may present")
	assert.True(t, served(dialCertificate(t, addr, device)), "the device itself still connects")
}

// Without a server certificate the listener offers pre-shared keys alone, as before.
func TestCertificatesAreNotOfferedUntilConfigured(t *testing.T) {
	s, _ := startServer(t, Config{HandshakeTimeout: 2 * time.Second})
	assert.False(t, served(dialCertificate(t, s.Addr().String(), newCertificate(t, "device"))))
	assert.True(t, served(dialCoap(t, s.Addr().String(), testIdentity, testPSK)))
}
