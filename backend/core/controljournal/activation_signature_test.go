// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestActivationEvidenceVerifiesOnlyForItsPurpose(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	lookup := func(kid string) (ed25519.PublicKey, error) {
		require.Equal(t, ActivationKeyID(public), kid)
		return public, nil
	}
	payload := []byte("{ \"exact\": true }\n")
	purposes := []ActivationPurpose{
		PurposeKeyEndorsement, PurposeActivationBinding, PurposeOwnerOperation,
		PurposeStoredReceipt, PurposeReleaseAuthorization,
	}
	for _, purpose := range purposes {
		evidence, err := SignActivationEvidence(purpose, private, payload)
		require.NoError(t, err)
		for _, expected := range purposes {
			verified, err := VerifyActivationEvidence(expected, evidence, lookup)
			if purpose == expected {
				require.NoError(t, err)
				require.Equal(t, payload, verified)
			} else {
				require.ErrorIs(t, err, ErrActivationEvidence, "%s checked as %s", purpose, expected)
			}
		}
		evidence[len(evidence)-1] ^= 1
		_, err = VerifyActivationEvidence(purpose, evidence, lookup)
		require.ErrorIs(t, err, ErrActivationEvidence)
	}
	_, err = SignActivationEvidence("unknown", private, payload)
	require.ErrorIs(t, err, ErrActivationEvidence)
}

// A registry that answers with another key must not authenticate evidence under the named one.
func TestActivationEvidenceNamesTheKeyThatSignedIt(t *testing.T) {
	_, named, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	other, signer, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	evidence, err := SignActivationEvidence(PurposeStoredReceipt, named, []byte("payload"))
	require.NoError(t, err)
	copy(evidence[1+sha256.Size:], ed25519.Sign(signer, activationMessage(PurposeStoredReceipt, evidence)))
	_, err = VerifyActivationEvidence(PurposeStoredReceipt, evidence, func(string) (ed25519.PublicKey, error) { return other, nil })
	require.ErrorIs(t, err, ErrActivationEvidence)
}
