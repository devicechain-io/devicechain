// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Upgrade and rotation each start only from a receipt shape they know. Until
// they share one record of the install request across both, each must refuse
// a receipt the other completed, before any write and with traffic left as
// it was.
func TestProviderUpgradeAndRotationDoNotChainYet(t *testing.T) {
	rotate := func(t *testing.T, f *rolloutFixture, o ProviderRotateOptions) (error, func()) {
		var x *rotationRun
		x = &rotationRun{o: o, r: f.r}
		r := f.r
		r.previous, r.versions, r.retiredPods = nil, nil, nil
		r.o = o.ProviderInstallOptions
		committed := false
		x.checkDB = func(ctx context.Context, apply bool) error {
			if apply && !committed {
				require.NoError(t, x.offline(ctx))
				committed = true
			}
			r.signer = "old"
			if committed {
				r.signer = "new"
			}
			return nil
		}
		err := x.inspect(t.Context())
		return err, func() {
			if s := r.fence.lifecycle.state.Operation; s.Request != o.Request || s.Phase != completedPhase {
				require.NoError(t, x.held(t.Context()))
			}
		}
	}
	// The refused attempt rebuilt the rollout for its own request, so judge
	// the cluster directly: both routes are still there.
	published := func(t *testing.T, f *rolloutFixture) {
		for _, gvr := range []struct {
			gvr  schema.GroupVersionResource
			name string
		}{{httpRouteGVR, issuerRoute}, {tlsRouteGVR, consoleRoute}} {
			_, err := f.d.Tracker().Get(gvr.gvr, "fleet", gvr.name)
			require.NoError(t, err, gvr.name)
		}
	}
	options := func(h *installHarness, request string) ProviderRotateOptions {
		o := ProviderRotateOptions{ProviderInstallOptions: h.o, Credential: "signing"}
		o.Request, o.Operation = request, "rotate"
		return o
	}

	t.Run("rotation after upgrade", func(t *testing.T) {
		h := newInstallHarness(t)
		require.NoError(t, h.run(t))
		f := installedUpgrade(t, h)
		require.NoError(t, f.upgrade("next", f.r.img, nil, f.upgradeDB))
		require.Equal(t, "upgrade", f.r.fence.lifecycle.state.Operation.Kind)
		require.Equal(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)
		require.NoError(t, f.r.exposure(t.Context(), 2))
		before := len(f.writes)
		err, _ := rotate(t, f, options(h, "rotate-after-upgrade"))
		require.ErrorContains(t, err, "already records completed provider upgrade")
		require.NotContains(t, err.Error(), providerDryRunCanary)
		require.Len(t, f.writes, before, "refusal wrote")
		published(t, f)
	})

	t.Run("upgrade after rotation", func(t *testing.T) {
		h := newInstallHarness(t)
		require.NoError(t, h.run(t))
		f := newRolloutFixture(t, h)
		f.judge("")
		rotationController(t, f)
		err, finish := rotate(t, f, options(h, "rotate-first"))
		require.NoError(t, err)
		finish()
		require.Equal(t, "rotate", f.r.fence.lifecycle.state.Operation.Kind)
		require.Equal(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)
		before := len(f.writes)
		err = f.upgrade("next", f.r.img, nil, f.upgradeDB)
		require.ErrorIs(t, err, errReceipt)
		require.NotContains(t, err.Error(), providerDryRunCanary)
		require.Len(t, f.writes, before, "refusal wrote")
		published(t, f)
	})
}
