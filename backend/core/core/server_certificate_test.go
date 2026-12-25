// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestServerCertificateFollowsItsFiles(t *testing.T) {
	dir := t.TempDir()
	_, err := LoadServerCertificate(dir)
	require.Error(t, err, "no certificate, no start")

	write := func() []byte {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), NotAfter: time.Now().Add(time.Hour)}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		require.NoError(t, err)
		keyDER, err := x509.MarshalPKCS8PrivateKey(key)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "tls.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "tls.key"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600))
		return der
	}
	first := write()
	s, err := LoadServerCertificate(dir)
	require.NoError(t, err)
	serves := func(want []byte) {
		t.Helper()
		got, err := s.Get()
		require.NoError(t, err)
		require.Equal(t, want, got.Certificate[0])
	}
	second := write()
	serves(first)
	s.readAt = time.Now().Add(-2 * serverCertificateReload)
	serves(second)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tls.key"), []byte("broken"), 0o600))
	s.readAt = time.Now().Add(-2 * serverCertificateReload)
	serves(second)
}
