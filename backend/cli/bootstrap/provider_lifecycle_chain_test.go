// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// Upgrade and rotation share one lineage: the install request that stamps
// the release, the rotated Secret generations, the requests already used and
// the observer image an upgrade kept. A credential on an upgraded install can
// be rotated, and a rotated install can be upgraded, in either order.
func TestProviderUpgradeAndRotationChain(t *testing.T) {
	rotate := func(t *testing.T, f *rolloutFixture, h *installHarness, request string) {
		o := ProviderRotateOptions{ProviderInstallOptions: h.o, Credential: "signing"}
		o.Request, o.Operation = request, "rotate"
		r := f.r
		r.previous, r.versions, r.retiredPods = nil, nil, nil
		r.o = o.ProviderInstallOptions
		x := &rotationRun{o: o, r: r}
		committed := false
		x.checkDB = func(ctx context.Context, apply bool) error {
			if apply && !committed {
				require.NoError(t, x.offline(ctx))
				committed = true
			}
			r.signer = "old-" + request
			if committed {
				r.signer = "new-" + request
			}
			return nil
		}
		require.NoError(t, x.inspect(t.Context()))
		require.NoError(t, x.held(t.Context()))
		s := r.fence.lifecycle.state
		require.Equal(t, "rotate", s.Operation.Kind)
		require.Equal(t, request, s.Operation.Request)
		require.Equal(t, completedPhase, s.Operation.Phase)
		require.NoError(t, r.exposure(t.Context(), 2))
	}
	upgrade := func(t *testing.T, f *rolloutFixture, request string) {
		require.NoError(t, f.upgrade(request, f.r.img, nil, f.upgradeDB))
		s := f.r.fence.lifecycle.state
		require.Equal(t, "upgrade", s.Operation.Kind)
		require.Equal(t, request, s.Operation.Request)
		require.Equal(t, completedPhase, s.Operation.Phase)
		require.True(t, f.https)
	}

	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := installedUpgrade(t, h)
	rotationController(t, f)
	install := f.r.fence.lifecycle.state.Operation.Request

	upgrade(t, f, "upgrade-1")
	rotate(t, f, h, "rotate-1")
	s := f.r.fence.lifecycle.state
	require.Equal(t, install, s.installID(), "rotation lost the install request after an upgrade")
	generations := s.Generations
	require.NotEmpty(t, generations)

	upgrade(t, f, "upgrade-2")
	s = f.r.fence.lifecycle.state
	require.Equal(t, install, s.installID())
	require.Equal(t, generations, s.Generations, "an upgrade dropped the rotated Secret generations")

	rotate(t, f, h, "rotate-2")
	require.Equal(t, install, f.r.fence.lifecycle.state.installID())

	// Requests are single-use across the whole lineage.
	for _, used := range []string{install, "upgrade-1", "rotate-1", "upgrade-2", "rotate-2"} {
		before := len(f.writes)
		require.Error(t, f.upgrade(used, f.r.img, nil, f.upgradeDB), used)
		require.Len(t, f.writes, before, used)
	}
}
