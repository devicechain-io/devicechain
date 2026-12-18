// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReplayPartsPartitionRegisteredAreas(t *testing.T) {
	universe := allAreas()
	visited := map[string]int{}
	for _, part := range []string{"replay", "replay-fleet"} {
		selected, err := selectReplayPart(part, universe, replayParts)
		require.NoError(t, err)
		require.NotEmpty(t, selected)
		for _, a := range selected {
			visited[a.name]++
		}
	}
	for _, a := range universe {
		require.Equal(t, 1, visited[a.name], a.name)
	}
}

func TestReplayPartRefusesInvalidAssignments(t *testing.T) {
	universe := []area{{name: "a"}, {name: "b"}, {name: "c"}}
	for _, tc := range []struct {
		name, part string
		other      []string
		want       string
	}{
		{"omitted", "replay", []string{"b"}, `replay area "c" has no assignment`},
		{"duplicate", "replay", []string{"a", "b", "c"}, `replay area "a" assigned twice`},
		{"unknown area", "replay", []string{"b", "c", "d"}, "unregistered areas"},
		{"empty part", "replay", nil, "two nonempty scheduled replay parts"},
		{"unknown part", "other", []string{"b", "c"}, "unknown replay part"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parts := map[string][]string{"replay": {"a"}, "replay-fleet": tc.other}
			_, err := selectReplayPart(tc.part, universe, parts)
			require.ErrorContains(t, err, tc.want)
		})
	}
	unscheduled := map[string][]string{"replay": {"a"}, "replay-fleet": {"b"}, "other": {"c"}}
	_, err := selectReplayPart("replay", universe, unscheduled)
	require.ErrorContains(t, err, "two nonempty scheduled replay parts")
}
