// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package opjournal

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCanonicalRequestRejectsRepeatedKeys(t *testing.T) {
	for _, raw := range []string{
		`{"a":1,"a":2}`,
		`{"a":{"b":1,"b":2}}`,
		`{"a":[{"b":1,"b":2}]}`,
	} {
		_, _, err := CanonicalRequest(json.RawMessage(raw))
		require.ErrorIs(t, err, ErrInvalid, raw)
	}
	canonical, digest, err := CanonicalRequest(json.RawMessage(`{"b":{"x":1},"a":[{"x":1},{"x":2}]}`))
	require.NoError(t, err)
	again, again2, err := CanonicalRequest(canonical)
	require.NoError(t, err)
	require.Equal(t, canonical, again)
	require.Equal(t, digest, again2)
	_, _, err = CanonicalRequest(json.RawMessage(`{"value":1e309,"big":123456789012345678901234567890}`))
	require.NoError(t, err)
}
