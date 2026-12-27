// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package x509trust

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPresentedInBounds(t *testing.T) {
	of := func(count, size int) [][]byte {
		out := make([][]byte, count)
		for i := range out {
			out[i] = make([]byte, size)
		}
		return out
	}
	require.False(t, PresentedInBounds(nil), "none")
	require.True(t, PresentedInBounds(of(MaxPresentedCerts, 1)))
	require.False(t, PresentedInBounds(of(MaxPresentedCerts+1, 1)), "too many")
	require.True(t, PresentedInBounds(of(1, MaxPresentedDERBytes)))
	require.False(t, PresentedInBounds(of(2, MaxPresentedDERBytes/2+1)), "too large together")
}
