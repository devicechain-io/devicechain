// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"errors"
)

// This domain is separate from all bearer tokens. Signatures are only
// produced in-process, never by the service token endpoint.
func activationDigest(data []byte) [32]byte {
	return sha256.Sum256(append([]byte("devicechain/control-activation/v2\x00"), data...))
}

func (m *Manager) SignActivation(data []byte) ([]byte, error) {
	m.mu.RLock()
	key := m.activeKey
	m.mu.RUnlock()
	if key == nil || len(data) == 0 {
		return nil, errors.New("activation signer unavailable")
	}
	digest := activationDigest(data)
	return rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
}

func (m *Manager) VerifyActivation(data, sig []byte) bool {
	if len(data) == 0 {
		return false
	}
	m.mu.RLock()
	keys := m.publicKeys
	m.mu.RUnlock()
	digest := activationDigest(data)
	for _, key := range keys {
		if rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig) == nil {
			return true
		}
	}
	return false
}
