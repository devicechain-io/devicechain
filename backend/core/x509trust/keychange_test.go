// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package x509trust

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func signKeyChange(t *testing.T, key crypto.Signer, statement []byte) []byte {
	t.Helper()
	digest, opts := statement, crypto.SignerOpts(crypto.Hash(0))
	if _, ed := key.Public().(ed25519.PublicKey); !ed {
		sum := sha256.Sum256(statement)
		digest, opts = sum[:], crypto.SHA256
	}
	sig, err := key.Sign(rand.Reader, digest, opts)
	require.NoError(t, err)
	return sig
}

func TestVerifyKeyChange(t *testing.T) {
	p := newBasicPKI(t)
	for name, key := range map[string]crypto.Signer{"ecdsa": ecKey(t), "rsa": rsaKey(t, 2048), "ed25519": edKey(t)} {
		t.Run(name, func(t *testing.T) {
			current := issue(t, p.inter, spec{cn: "sn-1", key: key, notAfter: time.Now().Add(time.Hour)})
			next := issue(t, p.inter, spec{cn: "sn-1", notAfter: time.Now().Add(2 * time.Hour)})
			sig := signKeyChange(t, key, KeyChangeStatement("acme", "sn-1", current.cert, next.cert))
			require.NoError(t, VerifyKeyChange("acme", "sn-1", current.cert, next.cert, sig))

			parsed, ok := ParseKeyChangeProof(KeyChangePrefix + base64.RawURLEncoding.EncodeToString(sig))
			require.True(t, ok)
			require.Equal(t, sig, parsed)

			for what, err := range map[string]error{
				"no signature":        VerifyKeyChange("acme", "sn-1", current.cert, next.cert, nil),
				"another tenant":      VerifyKeyChange("other", "sn-1", current.cert, next.cert, sig),
				"another device":      VerifyKeyChange("acme", "sn-2", current.cert, next.cert, sig),
				"another certificate": VerifyKeyChange("acme", "sn-1", current.cert, p.leaf.cert, sig),
				"from another one":    VerifyKeyChange("acme", "sn-1", p.leaf.cert, next.cert, sig),
				"signed by the new key": VerifyKeyChange("acme", "sn-1", current.cert, next.cert,
					signKeyChange(t, next.key, KeyChangeStatement("acme", "sn-1", current.cert, next.cert))),
			} {
				require.ErrorIs(t, err, ErrKeyChangeProof, what)
			}
		})
	}
}

func TestParseKeyChangeProofRefusesEverythingElse(t *testing.T) {
	for _, text := range []string{"", "secret", KeyChangePrefix, KeyChangePrefix + "a b", KeyChangePrefix + "YQ==",
		"dc-key-change-v2.YQ", KeyChangePrefix + strings.Repeat("A", 1400)} {
		_, ok := ParseKeyChangeProof(text)
		require.False(t, ok, text)
	}
}
