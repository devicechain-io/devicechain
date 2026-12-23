// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package handoffqual

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// BoundaryCase pins a receiving-end transcript and the route's own answers and
// authority calls. The probe runs the service entry point against its fixtures.
type BoundaryCase[T any] struct {
	Name string
	Wire []Frame
	Want T
}

func RunBoundary[T any](t *testing.T, site Site, cases []BoundaryCase[T], probe func(*testing.T, string) (WireWindow, T)) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			wire, got := probe(t, tc.Name)
			require.NoError(t, JudgeWire(site, wire, tc.Wire))
			require.Equal(t, tc.Want, got)
		})
	}
}
