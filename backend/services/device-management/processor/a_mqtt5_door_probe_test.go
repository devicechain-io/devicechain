// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/eclipse/paho.golang/packets"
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

// A probe may take the whole route-check budget, which is longer than the serving lease. A
// stalled one must not let the lease lapse and close every established session while the broker,
// and so the lease's own renewal, is healthy.
func TestAStalledProbeKeepsTheServingLease(t *testing.T) {
	rig := newPreviewDoorRig(t)
	cfg := frontend.DefaultConfig()
	cfg.Instance = previewInstance
	srv, err := frontend.New(cfg, rig.authorizer.NC, rig.authorizer)
	require.NoError(t, err)
	t.Cleanup(srv.Close)
	_, err = srv.ServeSessionControl()
	require.NoError(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() { _ = srv.Serve(ln) }()
	require.NoError(t, srv.CheckRouteOnce(t.Context(), rig.authorizer.Probe))
	socket := connectPreview(t, ln.Addr().String(), "acme:"+previewBearer, previewClientID)

	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.MaintainRoute(ctx, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
	}()
	t.Cleanup(func() { stop(); <-done })
	// Past the lease, with every probe stalled for the whole budget.
	require.NoError(t, socket.SetReadDeadline(time.Now().Add(frontend.RouteCheckTimeout+time.Second)))
	_, err = packets.ReadPacket(socket)
	var ne net.Error
	require.True(t, errors.As(err, &ne) && ne.Timeout(), "the session must stay open while the lease renews, got %v", err)
	require.Eventually(t, func() bool { return !srv.RouteReady() }, 3*time.Second, 20*time.Millisecond,
		"a stalled probe still marks the route not ready")
}
