// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMQTT5ResponderOptIn(t *testing.T) {
	for _, tc := range []struct {
		flag, seed, public string
		wantStart, wantErr bool
	}{
		{seed: "seed", public: "public"},
		{flag: "false", seed: "seed", public: "public"},
		{flag: "true", seed: "seed", public: "public", wantStart: true},
		{flag: "true", public: "public", wantErr: true},
		{flag: "true", seed: "seed", wantErr: true},
		{flag: "yes", seed: "seed", public: "public", wantErr: true},
	} {
		var started bool
		env := map[string]string{
			"DC_MQTT5_PREVIEW_ENABLED":      tc.flag,
			"DC_MQTT5_FRONTEND_XKEY_PUBLIC": tc.public,
		}
		err := serveMQTT5Preview(func(key string) string { return env[key] }, tc.seed, func(seed, public string) error {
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
	}
}
