// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"testing"

	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// GUARD: kills a publisher that reports a command sent when no gateway session took it.
func TestAGatewayCommandReportsWhetherAnyoneIsListening(t *testing.T) {
	url := evictRig(t)
	nc, gateway := evictConn(t, url), evictConn(t, url)
	p := NewGatewayCommandPublisher(func() *nats.Conn { return nc }, "inst")
	ctx := context.Background()

	err := p.PublishGatewayCommand(ctx, "acme", "gw-1", "child", []byte("{}"))
	require.ErrorIs(t, err, ErrGatewayNotListening)
	require.ErrorIs(t, err, ErrDevicePublishUnavailable, "the caller returns the claim without spending an attempt")

	sub, err := gateway.SubscribeSync(GatewayLeafWildcard("inst", "acme", "gw-1", SegmentCommands))
	require.NoError(t, err)
	require.NoError(t, gateway.Flush())
	require.NoError(t, p.PublishGatewayCommand(ctx, "acme", "gw-1", "child", []byte("{}")))
	m, err := sub.NextMsg(nats.DefaultTimeout)
	require.NoError(t, err)
	require.Equal(t, "inst.acme.gateways.gw-1.devices.child.commands", m.Subject)

	require.ErrorIs(t, p.PublishGatewayCommand(ctx, "acme", "gw-2", "child", nil), ErrGatewayNotListening, "another gateway does not count")
	require.ErrorIs(t, p.PublishGatewayCommand(ctx, "acme", "gw-1", "a.b", nil), ErrDevicePublishUnavailable, "a token cannot widen the subject")
}
