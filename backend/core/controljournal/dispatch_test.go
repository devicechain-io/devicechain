// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The owner key signs handoff envelopes and nothing else, and only while claims
// are enforced; anything else is refused without touching the key.
func TestDispatchSignerRefusesWhatIsNotAnEnvelope(t *testing.T) {
	// A process that was never endorsed: the live wiring refuses a nil one.
	s := DispatchSigner{Owner: &OwnerProcess{}}
	for name, input := range map[string][]byte{
		"an envelope, no endorsement": []byte("devicechain/handoff/v2/envelope\x00body"),
		"another purpose":             []byte("devicechain/handoff/v2/certificate\x00body"),
		"an arbitrary message":        []byte("sign me"),
		"nothing":                     nil,
	} {
		require.NotPanics(t, func() {
			sig, err := s.Sign(nil, input, nil)
			require.ErrorIs(t, err, ErrOwnerProof, name)
			require.Nil(t, sig, name)
		}, name)
	}
}
