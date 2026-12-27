// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-sources/config"
	"github.com/devicechain-io/dc-event-sources/credcheck"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/require"
)

// selfSigned mints a certificate and key for the test.
func selfSigned(t *testing.T, cn string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func writeServerCertificate(t *testing.T, dir string, c tls.Certificate) {
	t.Helper()
	key, err := x509.MarshalPKCS8PrivateKey(c.PrivateKey)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tls.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Certificate[0]}), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tls.key"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0o600))
}

// ownerOf accepts one device's certificate, as device-management does.
type ownerOf struct {
	device  string
	leaf    []byte
	verdict credcheck.Verdict
	asked   int
}

func (o *ownerOf) Verify(_ context.Context, tenant string, p credcheck.Presented) credcheck.Verdict {
	o.asked++
	block, _ := pem.Decode([]byte(p.Id))
	named := p.Type != credcheck.AnyDevice
	if tenant != "acme" || named && p.Device != o.device || block == nil || string(block.Bytes) != string(o.leaf) {
		return credcheck.Rejected
	}
	return o.verdict
}

type certRig struct {
	es    *HttpEventSource
	dec   *capturedDecode
	owner *ownerOf
	mine  tls.Certificate
	pool  *x509.CertPool
}

func newCertRig(t *testing.T) *certRig {
	t.Helper()
	dir, server := t.TempDir(), selfSigned(t, "server")
	writeServerCertificate(t, dir, server)
	es, dec, _ := newTestHttpSourceWithIngest(t, nil, config.HttpIngest{}, nil)
	es.Port = 0
	mine := selfSigned(t, "sensor-001")
	owner := &ownerOf{device: "sensor-001", leaf: mine.Certificate[0], verdict: credcheck.Accepted}
	require.NoError(t, es.UseClientCertificates(&CertificateListener{Dir: dir, Verifier: owner}))
	require.NoError(t, es.Initialize(context.Background()))
	require.NoError(t, es.Start(context.Background()))
	t.Cleanup(func() { require.NoError(t, es.Stop(context.Background())) })
	leaf, err := x509.ParseCertificate(server.Certificate[0])
	require.NoError(t, err)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return &certRig{es: es, dec: dec, owner: owner, mine: mine, pool: pool}
}

func (r *certRig) post(t *testing.T, body string, certs ...tls.Certificate) (int, error) {
	t.Helper()
	r.dec.called, r.dec.event = false, nil
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{RootCAs: r.pool, ServerName: "127.0.0.1", Certificates: certs}}}
	resp, err := client.Post("https://"+r.es.certificates.server.Addr()+"/inst-1/acme/events", "application/json", strings.NewReader(body))
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}

func TestCertificateEventIsAcceptedAsItsDevice(t *testing.T) {
	r := newCertRig(t)
	code, err := r.post(t, canonicalMeasurementBody, r.mine)
	require.NoError(t, err)
	require.Equal(t, http.StatusAccepted, code)
	require.True(t, r.dec.event.BrokerAsserted, "the resolver asks for no other credential")
	require.Equal(t, "sensor-001", r.dec.event.Device)
}

func TestCertificateEventRefusals(t *testing.T) {
	r := newCertRig(t)
	withCredential := strings.Replace(canonicalMeasurementBody, `{"device"`, `{"credentialType":"ACCESS_TOKEN","credentialId":"x","device"`, 1)
	for name, tc := range map[string]struct {
		body  string
		certs []tls.Certificate
		want  int
	}{
		// Attack: an anonymous client uses the address that asks for no credential in the body.
		"no certificate": {canonicalMeasurementBody, nil, http.StatusUnauthorized},
		// Attack: a client signs its own certificate with the device's name.
		"a certificate of its own": {canonicalMeasurementBody, []tls.Certificate{selfSigned(t, "sensor-001")}, http.StatusUnauthorized},
		// Attack: a device with a good certificate reports as another device.
		"another device":      {strings.Replace(canonicalMeasurementBody, "sensor-001", "sensor-002", 1), []tls.Certificate{r.mine}, http.StatusUnauthorized},
		"no device":           {strings.Replace(canonicalMeasurementBody, `"device":"sensor-001",`, "", 1), []tls.Certificate{r.mine}, http.StatusBadRequest},
		"a second credential": {withCredential, []tls.Certificate{r.mine}, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			code, err := r.post(t, tc.body, tc.certs...)
			require.NoError(t, err)
			require.Equal(t, tc.want, code)
			require.False(t, r.dec.called)
		})
	}
}

// Attack: a client replays a device's certificate, which is public, without its key. crypto/tls
// refuses it in the handshake, before any request is read.
func TestCertificateWithoutItsKeyIsRefused(t *testing.T) {
	r := newCertRig(t)
	stolen := tls.Certificate{Certificate: r.mine.Certificate, PrivateKey: selfSigned(t, "thief").PrivateKey}
	_, err := r.post(t, canonicalMeasurementBody, stolen)
	require.ErrorContains(t, err, "remote error: tls")
	require.False(t, r.dec.called)
	require.Zero(t, r.owner.asked)
}

// Attack: whoever can keep device-management from answering hopes for "accepted". Nothing checks a
// certificate later, unlike a credential in a body, so no answer is a refusal here.
func TestCertificateCheckFailsClosed(t *testing.T) {
	r := newCertRig(t)
	r.owner.verdict = credcheck.Unknown
	code, err := r.post(t, canonicalMeasurementBody, r.mine)
	require.NoError(t, err)
	require.Equal(t, http.StatusServiceUnavailable, code)
	require.False(t, r.dec.called)
}

// The plain listener is unchanged beside it: no certificate is read there and nothing is asserted.
func TestPlainListenerAssertsNothing(t *testing.T) {
	r := newCertRig(t)
	resp, err := http.Post("http://"+r.es.Addr()+"/inst-1/acme/events", "application/json", strings.NewReader(canonicalMeasurementBody))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusAccepted, resp.StatusCode)
	require.False(t, r.dec.event.BrokerAsserted)
	require.Zero(t, r.owner.asked)
}

// Attack: anyone who reaches the address posts for a tenant with no certificate, with a chain no device
// may present, or with a certificate of its own. None of it is charged to the tenant or read, whether
// the certificate is refused or cannot be checked.
func TestRequestOfNoDeviceIsNeitherChargedNorRead(t *testing.T) {
	r := newCertRig(t)
	charged, received := 0, 0
	r.es.allow = func(string, string, time.Time, bool, Origin) bool { charged++; return true }
	r.es.received = func(string, []byte) { received++ }
	long := r.mine
	for len(long.Certificate) <= x509trust.MaxPresentedCerts {
		long.Certificate = append(long.Certificate, r.mine.Certificate[0])
	}
	for name, tc := range map[string]struct {
		certs []tls.Certificate
		asked int
	}{
		"none": {nil, 0}, "too many": {[]tls.Certificate{long}, 0},
		"its own": {[]tls.Certificate{selfSigned(t, "sensor-001")}, 1},
	} {
		r.owner.asked = 0
		code, err := r.post(t, "not an event", tc.certs...)
		require.NoError(t, err)
		require.Equal(t, http.StatusUnauthorized, code, name)
		require.Equal(t, tc.asked, r.owner.asked, name)
	}
	r.owner.verdict = credcheck.Unknown
	code, err := r.post(t, "not an event", r.mine)
	require.NoError(t, err)
	require.Equal(t, http.StatusServiceUnavailable, code)
	require.Zero(t, charged)
	require.Zero(t, received)

	r.owner.verdict = credcheck.Accepted
	code, err = r.post(t, "not an event", r.mine)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, code)
	require.Equal(t, 1, charged)
	require.Equal(t, 1, received)
}
