// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"crypto/rand"
	"crypto/rsa"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestActivationSignature(t *testing.T) {
	m := &Manager{}
	statement := []byte("operation")
	_, err := m.SignActivation(statement)
	require.Error(t, err)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	m.activeKey = key
	sig, err := m.SignActivation(statement)
	require.NoError(t, err)
	require.False(t, m.VerifyActivation(statement, sig))
	m.publicKeys = []*rsa.PublicKey{&key.PublicKey}
	require.True(t, m.VerifyActivation(statement, sig))
	require.False(t, m.VerifyActivation([]byte("foreign"), sig))
}
