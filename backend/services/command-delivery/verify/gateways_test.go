// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package verify

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-command-delivery/presence"
)

type gatewayQuery struct {
	calls int
	body  string
	err   error
}

func (q *gatewayQuery) Query(_ context.Context, _, _, _ string, _ map[string]any, out any) error {
	q.calls++
	if q.err != nil {
		return q.err
	}
	return json.Unmarshal([]byte(q.body), out)
}

func TestGatewaysNamesTheGatewayAndRemembersIt(t *testing.T) {
	q := &gatewayQuery{body: `{"commandGateways":[{"deviceToken":"c1","gatewayToken":"gw","deviceId":"7","storeId":"s","enabled":true},{"deviceToken":"c2","gatewayToken":"gw","deviceId":"8","storeId":null,"enabled":true}]}`}
	g := NewGateways(q, "http://dm")
	for range 2 {
		got, err := g.DeviceGateways(tenantCtx(), []string{"c1", "c2", "alone"})
		require.NoError(t, err)
		require.Equal(t, map[string]presence.Gateway{"c1": {Token: "gw", StoreID: "s", DeviceID: 7, Enabled: true}, "c2": {}, "alone": {}}, got)
	}
	require.Equal(t, 1, q.calls)

	// Asking about now goes past the remembered answer and replaces it.
	q.body = `{"commandGateways":[{"deviceToken":"c1","gatewayToken":"gw2","deviceId":"7","storeId":"s2","enabled":true}]}`
	moved := presence.Gateway{Token: "gw2", StoreID: "s2", DeviceID: 7, Enabled: true}
	now, err := g.CurrentGateway(tenantCtx(), "c1")
	require.NoError(t, err)
	require.Equal(t, moved, now)
	got, err := g.DeviceGateways(tenantCtx(), []string{"c1"})
	require.NoError(t, err)
	require.Equal(t, moved, got["c1"])
	require.Equal(t, 2, q.calls)
}

// GUARD: kills reading a broken device-management as "no device is behind a gateway".
func TestGatewaysNeverReadsSilenceAsNone(t *testing.T) {
	_, err := NewGateways(&gatewayQuery{body: `{}`}, "http://dm").DeviceGateways(tenantCtx(), []string{"c1"})
	require.Error(t, err)
	_, err = NewGateways(&gatewayQuery{err: errors.New("down")}, "http://dm").DeviceGateways(tenantCtx(), []string{"c1"})
	require.Error(t, err)
}

// The previous release cannot be asked, and no agent has told it that it takes commands: every
// device is commanded as before. GUARD: kills holding every command back during an upgrade.
func TestThePreviousReleaseHasNoGatewaysThatTakeCommands(t *testing.T) {
	got, err := NewGateways(&gatewayQuery{err: errors.New(`Cannot query field "commandGateways" on type "Query".`)}, "http://dm").
		DeviceGateways(tenantCtx(), []string{"c1"})
	require.NoError(t, err)
	require.Equal(t, map[string]presence.Gateway{"c1": {}}, got)
}
