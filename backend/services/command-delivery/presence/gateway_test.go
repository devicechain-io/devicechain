// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package presence

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

type fixedStates map[string]State

func (f fixedStates) StatesFor(_ context.Context, tokens []string) (map[string]State, error) {
	out := map[string]State{}
	for _, t := range tokens {
		if s, ok := f[t]; ok {
			out[t] = s
		}
	}
	return out, nil
}

type fixedGateways struct {
	of  map[string]Gateway
	err error
}

func (f fixedGateways) DeviceGateways(context.Context, []string) (map[string]Gateway, error) {
	return f.of, f.err
}

func TestADeviceBehindAGatewayIsReachableWhenItsGatewayIs(t *testing.T) {
	up, down := Gateway{Token: "up", Enabled: true}, Gateway{Token: "down", Enabled: true}
	r := WithGateways(fixedStates{
		"up":     {Known: true, Active: true, Asserted: true, Source: "mqtt1"},
		"down":   {Known: true, Asserted: true, Source: "mqtt1"},
		"quiet":  {Known: true, Source: "mqtt1"},
		"direct": {Known: true, Active: true, Asserted: true, Source: "mqtt1"},
		"lwm2m":  {Known: true, Source: "lwm2m:x"},
		"pull":   {PullChannel: true},
	}, fixedGateways{of: map[string]Gateway{"quiet": up, "waits": down, "new": {Token: "never-seen", Enabled: true},
		"off": {Token: "up"}, "direct": down, "lwm2m": down, "pull": up, "alone": {}}})
	states, err := r.StatesFor(context.Background(), []string{"quiet", "waits", "new", "off", "direct", "lwm2m", "pull", "alone"})
	require.NoError(t, err)
	for token, want := range map[string]struct {
		verdict Verdict
		gateway string
	}{
		"quiet": {Dispatch, "up"}, "waits": {Hold, "down"}, "new": {Dispatch, "never-seen"}, "off": {Defer, ""},
		"direct": {Dispatch, ""}, "lwm2m": {Dispatch, ""}, "pull": {Hold, ""}, "alone": {Dispatch, ""},
	} {
		require.Equal(t, want.verdict, Decide(states[token], Capabilities{}), token)
		require.Equal(t, want.gateway, states[token].Gateway, token)
	}
}

// GUARD: kills publishing a command on the device's own subject while its gateway is unknown.
func TestAnUndecidedGatewayDefers(t *testing.T) {
	r := WithGateways(nil, fixedGateways{of: map[string]Gateway{"decided": {}}, err: errors.New("down")})
	states, err := r.StatesFor(context.Background(), []string{"decided", "undecided"})
	require.Error(t, err)
	require.Equal(t, Dispatch, Decide(states["decided"], Capabilities{}))
	require.Equal(t, Defer, Decide(states["undecided"], Capabilities{}))
}
