// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	piondtls "github.com/pion/dtls/v3"
	coapdtls "github.com/plgd-dev/go-coap/v3/dtls"
	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/codes"
	udpclient "github.com/plgd-dev/go-coap/v3/udp/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-event-sources/adapter"
	"github.com/devicechain-io/dc-lwm2m-ingest/config"
	"github.com/devicechain-io/dc-lwm2m-ingest/decode"
	"github.com/devicechain-io/dc-lwm2m-ingest/server"
)

func newCertificate(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "c"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, key.Public(), key)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// verdict is what device-management answers: 0 good, 1 not good, 2 no answer.
type verdict struct {
	atomic.Int32
	asked atomic.Value
}

func (v *verdict) check(_ context.Context, tenant, token string, chain [][]byte) (bool, error) {
	v.asked.Store(fmt.Sprintf("%s/%s/%x", tenant, token, sha256.Sum256(chain[0])))
	if v.Load() == 2 {
		return false, errors.New("device-management is down")
	}
	return v.Load() == 0, nil
}

// certificateDevice connects a device by certificate and answers its POST.
func certificateDevice(t *testing.T, res *fakeResolver, v *verdict) (post func(path string) (codes.Code, string), em *fakeEmitter, fingerprint string) {
	t.Helper()
	device, own := newCertificate(t), newCertificate(t)
	fingerprint = fmt.Sprintf("%x", sha256.Sum256(device.Certificate[0]))
	em = &fakeEmitter{}
	bindings := map[string]config.PskBinding{"cert-1": {Tenant: "acme", ExternalId: "plant-a/sensor-1", Certificate: true}}
	handlers := NewHandlers(New(res, em, adapter.NewEpochSource(nil), Metrics{}, Options{}), bindings,
		Metrics{}, nil, nil, decode.DefaultObjectAllowlist, nil, nil)
	certificates := map[string]string{fingerprint: "cert-1"}
	handlers.UseCertificates(certificates, v.check)
	srv, err := server.New(server.Config{Addr: "127.0.0.1:0", CIDLength: 8, MaxSessions: 10, Certificates: certificates,
		ServerCertificate: func() (*tls.Certificate, error) { return &own, nil }}, server.Metrics{}, handlers.Mount)
	require.NoError(t, err)
	go func() { _ = srv.Serve() }()
	t.Cleanup(srv.Stop)
	var conn *udpclient.Conn
	conn, err = coapdtls.Dial(srv.Addr().String(), &piondtls.Config{Certificates: []tls.Certificate{device}, InsecureSkipVerify: true,
		CipherSuites: []piondtls.CipherSuiteID{piondtls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return func(path string) (codes.Code, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		resp, err := conn.Post(ctx, path, message.TextPlain, nil, query("ep=beta/other", "lt=300")...)
		require.NoError(t, err)
		if resp.Code() != codes.Created {
			return resp.Code(), ""
		}
		return resp.Code(), locationRegID(t, resp)
	}, em, fingerprint
}

// The certificate decides the tenant and the device, never the endpoint name the device sends,
// and device-management is asked about that very certificate for that very device.
func TestACertificateRegistersItsOwnDevice(t *testing.T) {
	res, v := okResolver(), &verdict{}
	post, em, fingerprint := certificateDevice(t, res, v)
	code, _ := post("/rd")
	require.Equal(t, codes.Created, code)
	assert.Equal(t, "acme/tok-1/"+fingerprint, v.asked.Load())
	require.Len(t, em.connects(), 1)
	assert.Equal(t, "acme", em.connects()[0].tenant)
	assert.Equal(t, "plant-a/sensor-1", em.connects()[0].ev.ExternalId)
}

// A certificate that is revoked, not registered to the device, or that nobody can answer for
// registers nothing.
func TestACertificateRegistrationFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		verdict int32
		res     *fakeResolver
		want    codes.Code
	}{
		{"not good", 1, okResolver(), codes.Forbidden},
		{"no answer", 2, okResolver(), codes.ServiceUnavailable},
		{"unknown device", 0, &fakeResolver{outcome: adapter.ResolveDropped}, codes.Forbidden},
		{"unresolvable device", 0, &fakeResolver{err: errors.New("down")}, codes.ServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := &verdict{}
			v.Store(tc.verdict)
			post, em, _ := certificateDevice(t, tc.res, v)
			code, _ := post("/rd")
			assert.Equal(t, tc.want, code)
			assert.Empty(t, em.connects())
			if tc.res.token == "" {
				assert.Nil(t, v.asked.Load(), "no device to ask about")
			}
		})
	}
}

// A revoked certificate loses its registration at the next Update and cannot register again. An
// outage of device-management ends nothing.
func TestARevokedCertificateEndsItsRegistrationAtTheNextUpdate(t *testing.T) {
	v := &verdict{}
	post, em, _ := certificateDevice(t, okResolver(), v)
	code, regID := post("/rd")
	require.Equal(t, codes.Created, code)

	v.Store(2)
	code, _ = post("/rd/" + regID)
	assert.Equal(t, codes.Changed, code, "an unanswered check keeps the registration")
	v.Store(1)
	code, _ = post("/rd/" + regID)
	assert.Equal(t, codes.NotFound, code)
	assert.Len(t, em.disconnects(), 1, "the ended registration is reported")
	code, _ = post("/rd")
	assert.Equal(t, codes.Forbidden, code)
	v.Store(0)
	code, _ = post("/rd/" + regID)
	assert.Equal(t, codes.NotFound, code, "the old registration is gone")
}
