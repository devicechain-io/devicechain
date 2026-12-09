// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// The manifest generator refuses an area with no level, so a missing entry fails the
// release; this fails the pull request instead. Every level must also be one the manifest
// accepts: positive, and at least its own requirement.
func TestReplayLevelsNameEveryManifestArea(t *testing.T) {
	levels := ReplayLevels()
	require.Equal(t, ReplayManifestAreas(), slices.Sorted(maps.Keys(levels)))
	for area, l := range levels {
		require.Positive(t, l.Required, area)
		require.GreaterOrEqual(t, l.Level, l.Required, area)
	}
	// A copy: a caller editing it cannot change what the next manifest states.
	levels["event-management"] = ReplayLevel{}
	require.Positive(t, ReplayLevels()["event-management"].Level)
}
