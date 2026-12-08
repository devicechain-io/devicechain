// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/processor"
	"github.com/stretchr/testify/require"
)

type brokerOnlyKicker struct{}

func (brokerOnlyKicker) KickDeviceSessions(context.Context, string, string, []string) error {
	return nil
}

type brokerOnlyEvictor struct{}

func (brokerOnlyEvictor) Evict(context.Context, string, func(string) bool) (bool, error) {
	return false, nil
}

func TestMQTT5ResponderOptIn(t *testing.T) {
	previewKicks := processor.PreviewSessionKicker{Broker: brokerOnlyKicker{}}
	for _, tc := range []struct {
		name, flag, seed, public string
		kicker                   model.SessionKicker
		wantStart, wantErr       bool
	}{
		{name: "unset", seed: "seed", public: "public"},
		{name: "off", flag: "false", seed: "seed", public: "public"},
		{name: "on", flag: "true", seed: "seed", public: "public", kicker: previewKicks, wantStart: true},
		{name: "no seed", flag: "true", public: "public", kicker: previewKicks, wantErr: true},
		{name: "no listener key", flag: "true", seed: "seed", kicker: previewKicks, wantErr: true},
		{name: "not a boolean", flag: "yes", seed: "seed", public: "public", kicker: previewKicks, wantErr: true},
		// A Preview session would outlive its device's revocation, and the quarantine would not wait for it.
		{name: "kicks reach only the broker", flag: "true", seed: "seed", public: "public", kicker: brokerOnlyKicker{}, wantErr: true},
		{name: "no kicker", flag: "true", seed: "seed", public: "public", wantErr: true},
		{name: "off needs no listener kicks", flag: "false", seed: "seed", public: "public", kicker: brokerOnlyKicker{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var started bool
			env := map[string]string{
				"DC_MQTT5_PREVIEW_ENABLED":      tc.flag,
				"DC_MQTT5_FRONTEND_XKEY_PUBLIC": tc.public,
			}
			err := serveMQTT5Preview(func(key string) string { return env[key] }, tc.seed, tc.kicker, func(seed, public string) error {
				started = true
				require.Equal(t, tc.seed, seed)
				require.Equal(t, tc.public, public)
				return nil
			})
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.wantStart, started)
		})
	}
}

func TestMQTT5PreviewEvictorOnlyWhenOn(t *testing.T) {
	for flag, wantPreview := range map[string]bool{"": false, "false": false, "true": true} {
		evictor, err := previewSessionEvictor(func(string) string { return flag }, brokerOnlyEvictor{}, nil, "inst-1")
		require.NoError(t, err)
		_, isPreview := evictor.(processor.PreviewSessionEvictor)
		require.Equal(t, wantPreview, isPreview, "flag %q", flag)
	}
	_, err := previewSessionEvictor(func(string) string { return "yes" }, brokerOnlyEvictor{}, nil, "inst-1")
	require.Error(t, err)
}
