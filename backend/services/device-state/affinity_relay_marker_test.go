// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFreshAffinityMarkerBindsPhysicalSources(t *testing.T) {
	marker := bootstrapMarker("relaytest", nil)
	var positions map[string]uint64
	require.NoError(t, json.Unmarshal(marker.SourcePositions, &positions))
	require.Len(t, positions, 1)
	for physical, committed := range positions {
		require.Contains(t, physical, "relaytest")
		require.Contains(t, physical, "resolved-events")
		require.Zero(t, committed)
	}
}
