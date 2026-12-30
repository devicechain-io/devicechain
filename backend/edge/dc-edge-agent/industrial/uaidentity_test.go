// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-edge-agent/config"
)

// party is one side's certificate and key, valid until the given time.
type party struct {
	der     []byte
	key     *rsa.PrivateKey
	cert    string // files
	keyFile string
}

func newParty(t *testing.T, name string, until time.Time) party {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	uri, err := url.Parse("urn:test:" + name)
	require.NoError(t, err)
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, URIs: []*url.URL{uri},
		NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: until, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageDataEncipherment | x509.KeyUsageKeyEncipherment}
	der, err := x509.CreateCertificate(rand.Reader, c, c, key.Public(), key)
	require.NoError(t, err)
	p := party{der: der, key: key, cert: filepath.Join(t.TempDir(), "cert.pem"), keyFile: filepath.Join(t.TempDir(), "key.pem")}
	writePEM(t, p.cert, "CERTIFICATE", der)
	writePEM(t, p.keyFile, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(key))
	return p
}

func writePEM(t *testing.T, file, kind string, der []byte) {
	t.Helper()
	require.NoError(t, os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600))
}

func TestUAIdentity(t *testing.T) {
	later := time.Now().Add(time.Hour)
	who, client := newParty(t, "server", later), newParty(t, "agent", later)
	past, file := newParty(t, "server", time.Now().Add(-time.Hour)), filepath.Join(t.TempDir(), "file")
	write := func(content string) string {
		require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
		return file
	}
	good := config.OPCUAEndpoint{ServerCertificateFile: who.cert, ClientCertificateFile: client.cert, ClientKeyFile: client.keyFile}
	id, err := loadIdentity(&good)
	require.NoError(t, err)
	require.Equal(t, who.der, id.server.Raw)
	require.Error(t, id.valid(time.Now().Add(-72*time.Hour)), "not valid yet")

	one, err := os.ReadFile(who.cert)
	require.NoError(t, err)
	for want, change := range map[string]func(*config.OPCUAEndpoint){
		"server certificate: valid from": func(o *config.OPCUAEndpoint) { o.ServerCertificateFile = past.cert },
		"client certificate: valid from": func(o *config.OPCUAEndpoint) { o.ClientCertificateFile, o.ClientKeyFile = past.cert, past.keyFile },
		"client certificate and key":     func(o *config.OPCUAEndpoint) { o.ClientKeyFile = past.keyFile },
		"and nothing else":               func(o *config.OPCUAEndpoint) { o.ServerCertificateFile = write(string(one) + string(one)) },
		"larger than": func(o *config.OPCUAEndpoint) {
			o.ServerCertificateFile = write(string(make([]byte, maxIdentityFile+1)))
		},
		"not a regular file":          func(o *config.OPCUAEndpoint) { o.ServerCertificateFile = t.TempDir() },
		"password: the file is empty": func(o *config.OPCUAEndpoint) { o.PasswordFile = write("\n") },
	} {
		o := good
		change(&o)
		_, err := loadIdentity(&o)
		require.ErrorContains(t, err, want)
	}
	good.PasswordFile = write(" s3cret \r\n")
	id, err = loadIdentity(&good)
	require.NoError(t, err)
	require.Equal(t, " s3cret ", id.password)
}

func TestUASecretsAreForTheOwnerOnly(t *testing.T) {
	require.False(t, othersMayUse(0o600))
	require.False(t, othersMayUse(0o400))
	for _, mode := range []os.FileMode{0o640, 0o604, 0o620, 0o644} {
		require.True(t, othersMayUse(mode), mode)
	}
	if runtime.GOOS == "windows" {
		return // it has no such bits
	}
	client := newParty(t, "agent", time.Now().Add(time.Hour))
	require.NoError(t, os.Chmod(client.keyFile, 0o640))
	_, err := loadIdentity(&config.OPCUAEndpoint{ServerCertificateFile: client.cert, ClientCertificateFile: client.cert, ClientKeyFile: client.keyFile})
	require.ErrorContains(t, err, "can be used by others")
}
