// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"testing"

	"github.com/stretchr/testify/require"

	frontend "github.com/devicechain-io/dc-event-sources/mqtt5frontend"
)

// The listener's own route check, with its own budget, against the real responder: the check the
// listener binary runs at start and every second. The door tests give the probe the test's whole
// context, which is how a budget the responder cannot use went unnoticed: the responder works only
// until the request's deadline less the clock-skew allowance, so a check no longer than the
// allowance has every probe dropped as expired and the route never turns healthy.
func TestTheListenersOwnRouteCheckReachesTheResponder(t *testing.T) {
	rig := newPreviewDoorRig(t)
	cfg := frontend.DefaultConfig()
	cfg.Instance = previewInstance
	srv, err := frontend.New(cfg, rig.authorizer.NC, rig.authorizer)
	require.NoError(t, err)
	t.Cleanup(srv.Close)
	_, err = srv.ServeSessionControl()
	require.NoError(t, err)

	require.NoError(t, srv.CheckRouteOnce(t.Context(), rig.authorizer.Probe))
	require.True(t, srv.RouteReady(), "a healthy responder left the route unready")
}
