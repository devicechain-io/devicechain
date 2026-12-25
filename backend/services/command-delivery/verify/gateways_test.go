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
	q := &gatewayQuery{body: `{"commandGateways":[{"deviceToken":"c1","gatewayToken":"gw","gatewayId":"7","enabled":true}]}`}
	g := NewGateways(q, "http://dm")
	for range 2 {
		got, err := g.DeviceGateways(tenantCtx(), []string{"c1", "alone"})
		require.NoError(t, err)
		require.Equal(t, map[string]presence.Gateway{"c1": {Token: "gw", ID: 7, Enabled: true}, "alone": {}}, got)
	}
	require.Equal(t, 1, q.calls)
}

// GUARD: kills reading an old or broken device-management as "no device is behind a gateway".
func TestGatewaysNeverReadsSilenceAsNone(t *testing.T) {
	_, err := NewGateways(&gatewayQuery{body: `{}`}, "http://dm").DeviceGateways(tenantCtx(), []string{"c1"})
	require.Error(t, err)
	_, err = NewGateways(&gatewayQuery{err: errors.New(`Cannot query field "commandGateways" on type "Query".`)}, "http://dm").
		DeviceGateways(tenantCtx(), []string{"c1"})
	require.ErrorIs(t, err, ErrGatewaysUnsupported)
}
