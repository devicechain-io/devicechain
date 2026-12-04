// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/stretchr/testify/require"
)

func TestMQTT5HandoffIsOptIn(t *testing.T) {
	t.Setenv("DC_MQTT5_PREVIEW_ENABLED", "")
	t.Setenv("DC_MQTT5_PREVIEW_DRAIN", "")
	saved := GatewaySource
	GatewaySource = nil
	t.Cleanup(func() { GatewaySource = saved })
	require.NoError(t, startPreviewHandoff(t.Context()))
	require.Nil(t, stopPreviewHandoff)
	t.Setenv("DC_MQTT5_PREVIEW_ENABLED", "true")
	require.ErrorContains(t, startPreviewHandoff(t.Context()), "needs an event source")
	t.Setenv("DC_MQTT5_PREVIEW_ENABLED", "")
	t.Setenv("DC_MQTT5_PREVIEW_DRAIN", "true")
	require.ErrorContains(t, startPreviewHandoff(t.Context()), "needs an event source", "draining starts the workers too")
	t.Setenv("DC_MQTT5_PREVIEW_ENABLED", "true")
	require.ErrorContains(t, startPreviewHandoff(t.Context()), "exclusive")
}

// The caps default when unset (an older chart, or none at all) and refuse a value that is set but
// is not a positive integer.
func TestPreviewQueueLimitsFromTheChart(t *testing.T) {
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	limits, err := previewQueueLimits(get, 3)
	require.NoError(t, err)
	require.Equal(t, messaging.MQTT5QueueLimits{MaxBytes: messaging.MQTT5DefaultQueueMaxBytes,
		MaxMsgs: messaging.MQTT5DefaultQueueMaxMsgs, Replicas: 3}, limits)
	env[envQueueMaxBytes], env[envQueueMaxMsgs] = "134217728", "5000"
	limits, err = previewQueueLimits(get, 1)
	require.NoError(t, err)
	require.Equal(t, messaging.MQTT5QueueLimits{MaxBytes: 128 << 20, MaxMsgs: 5000, Replicas: 1}, limits)
	for _, bad := range []string{"0", "-1", "64Mi", "1.5"} {
		env[envQueueMaxMsgs] = bad
		_, err = previewQueueLimits(get, 1)
		require.ErrorContains(t, err, envQueueMaxMsgs, bad)
	}
}
