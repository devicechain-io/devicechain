// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMQTT5HandoffIsOptIn(t *testing.T) {
	t.Setenv("DC_MQTT5_PREVIEW_ENABLED", "")
	saved := GatewaySource
	GatewaySource = nil
	t.Cleanup(func() { GatewaySource = saved })
	require.NoError(t, startPreviewHandoff(t.Context()))
	require.Nil(t, stopPreviewHandoff)
	t.Setenv("DC_MQTT5_PREVIEW_ENABLED", "true")
	require.ErrorContains(t, startPreviewHandoff(t.Context()), "needs an event source")
}
