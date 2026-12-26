// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package x509trust

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"strings"
)

// KeyChangePrefix starts the proof a device sends when it renews onto a certificate with a new
// key. What follows is the signature in unpadded base64url.
const KeyChangePrefix = "dc-key-change-v1."

// maxKeyChangeSignature is the largest signature an accepted key makes (RSA of MaxRSABits).
const maxKeyChangeSignature = MaxRSABits / 8

// ErrKeyChangeProof is every failure of a key change proof. It does not say which part failed.
var ErrKeyChangeProof = errors.New("x509trust: the key change is not signed by the current key")

// ParseKeyChangeProof reads the signature out of a presented proof. False means the text is not
// a proof at all.
func ParseKeyChangeProof(text string) ([]byte, bool) {
	encoded, ok := strings.CutPrefix(text, KeyChangePrefix)
	if !ok || len(encoded) > base64.RawURLEncoding.EncodedLen(maxKeyChangeSignature) {
		return nil, false
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(sig) == 0 {
		return nil, false
	}
	return sig, true
}

// KeyChangeStatement is the text the CURRENT key signs to hand its device over to next. It names
// the tenant, the device (the certificates' common name) and both certificates, so a signature
// authorizes this one step and nothing else: not another tenant's device, not another certificate
// for the same device, and not a step from a certificate that is no longer the current one. It
// begins with text no TLS handshake signature covers, so neither can be passed off as the other.
func KeyChangeStatement(tenant, commonName string, current, next *x509.Certificate) []byte {
	return []byte(strings.Join([]string{
		"devicechain x509 key change v1", tenant, commonName, Fingerprint(current), Fingerprint(next),
	}, "\n"))
}

// VerifyKeyChange checks that current's key signed the statement for next. It says nothing about
// next's own key, whose possession the TLS handshake proves. The algorithm follows from the key:
// SHA-256 with PKCS #1 v1.5 for RSA, SHA-256 for ECDSA, and plain Ed25519.
func VerifyKeyChange(tenant, commonName string, current, next *x509.Certificate, signature []byte) error {
	var alg x509.SignatureAlgorithm
	switch current.PublicKey.(type) {
	case *rsa.PublicKey:
		alg = x509.SHA256WithRSA
	case *ecdsa.PublicKey:
		alg = x509.ECDSAWithSHA256
	case ed25519.PublicKey:
		alg = x509.PureEd25519
	default:
		return ErrKeyChangeProof
	}
	if CheckPublicKey(current.PublicKey) != nil || len(signature) == 0 ||
		current.CheckSignature(alg, KeyChangeStatement(tenant, commonName, current, next), signature) != nil {
		return ErrKeyChangeProof
	}
	return nil
}
