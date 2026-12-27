// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-lwm2m-ingest/config"
)

func writeServerCertificate(t *testing.T, public, private any) string {
	t.Helper()
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "lwm2m"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, public, private)
	require.NoError(t, err)
	key, err := x509.MarshalPKCS8PrivateKey(private)
	require.NoError(t, err)
	dir := t.TempDir()
	for name, block := range map[string]*pem.Block{
		"tls.crt": {Type: "CERTIFICATE", Bytes: der}, "tls.key": {Type: "PRIVATE KEY", Bytes: key},
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(block), 0o600))
	}
	return dir
}

func TestTheServerCertificateIsJudgedAtTheStart(t *testing.T) {
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	rs, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	good := writeServerCertificate(t, ec.Public(), ec)
	withCertificate := &config.Lwm2mConfiguration{}
	withCertificate.Security.Identities = []config.PskIdentity{{Identity: "c", CertificateSha256: strings.Repeat("a", 64), Tenant: "acme", ExternalId: "e"}}

	load := func(cfg *config.Lwm2mConfiguration, dir string) (bool, error) {
		cert, err := loadServerCertificate(cfg, func(name string) string {
			require.Equal(t, "LWM2M_INGEST_SERVER_CERTIFICATE_DIR", name)
			return dir
		})
		return cert != nil, err
	}
	loaded, err := load(&config.Lwm2mConfiguration{}, "")
	require.NoError(t, err)
	assert.False(t, loaded, "pre-shared keys alone need none")
	_, err = load(withCertificate, "")
	assert.ErrorContains(t, err, "serverCertificateSecret")
	loaded, err = load(withCertificate, good)
	require.NoError(t, err)
	assert.True(t, loaded)
	_, err = load(withCertificate, writeServerCertificate(t, rs.Public(), rs))
	assert.ErrorContains(t, err, "ECDSA")
	_, err = load(withCertificate, t.TempDir())
	assert.Error(t, err, "an empty directory")

	// What the listener is built from.
	oldCfg, oldCert := Configuration, ServerCertificate
	t.Cleanup(func() { Configuration, ServerCertificate = oldCfg, oldCert })
	Configuration = withCertificate
	Configuration.ApplyDefaults()
	ServerCertificate = nil
	assert.Nil(t, serverConfig().ServerCertificate)
	ServerCertificate, err = loadServerCertificate(withCertificate, func(string) string { return good })
	require.NoError(t, err)
	require.NotNil(t, serverConfig().ServerCertificate)
	assert.Equal(t, map[string]string{strings.Repeat("a", 64): "c"}, serverConfig().Certificates)
}

type fakeGraphQL struct {
	vars   map[string]any
	tenant string
	answer string
}

func (f *fakeGraphQL) Query(_ context.Context, _, tenant, _ string, vars map[string]any, out any) error {
	f.tenant, f.vars = tenant, vars
	return json.Unmarshal([]byte(f.answer), out)
}

// The whole chain reaches device-management in order, for the device's own tenant and token.
func TestTheCheckerSendsTheChain(t *testing.T) {
	peer := &fakeGraphQL{answer: `{"checkDeviceCredential":true}`}
	check := certificateChecker(peer, "http://dm/graphql")
	good, err := check(context.Background(), "acme", "tok", [][]byte{[]byte("leaf"), []byte("issuer")})
	require.NoError(t, err)
	assert.True(t, good)
	assert.Equal(t, "acme", peer.tenant)
	assert.Equal(t, "tok", peer.vars["device"])
	sent, _ := peer.vars["certificates"].([]string)
	require.Len(t, sent, 2)
	for i, want := range []string{"leaf", "issuer"} {
		block, _ := pem.Decode([]byte(sent[i]))
		require.NotNil(t, block)
		assert.Equal(t, want, string(block.Bytes))
	}
	peer.answer = `{"checkDeviceCredential":false}`
	good, err = check(context.Background(), "acme", "tok", [][]byte{[]byte("leaf")})
	require.NoError(t, err)
	assert.False(t, good)
	peer.answer = `{}`
	_, err = check(context.Background(), "acme", "tok", [][]byte{[]byte("leaf")})
	assert.Error(t, err, "an answer without a verdict is no answer")
}
