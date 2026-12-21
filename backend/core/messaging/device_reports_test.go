// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDeviceReportSegmentHasOneSpelling(t *testing.T) {
	for _, id := range []uint{0, 1, 42} {
		token, got, ok := ParseDeviceReportSegment(DeviceReportSegment("pump-1", id))
		require.True(t, ok)
		require.Equal(t, "pump-1", token)
		require.Equal(t, id, got)
	}
	require.Equal(t, "pump-1", DeviceReportSegment("pump-1", 0))
	require.Equal(t, "pump-1~42", DeviceReportSegment("pump-1", 42))
	for _, bad := range []string{"", "~1", "pump-1~", "pump-1~0", "pump-1~01", "pump-1~+1", "pump-1~-1", "pump-1~1~2",
		"pump-1~x", "pump-1~99999999999999999999999", "pump.1", "pump-1~*"} {
		_, _, ok := ParseDeviceReportSegment(bad)
		require.False(t, ok, bad)
	}
}

func TestDevicePublishedAtNeedsProof(t *testing.T) {
	append1 := time.Date(2026, 12, 20, 12, 0, 0, 5, time.UTC)
	accepted := append1.Add(-7 * time.Hour)
	for name, c := range map[string]struct {
		headers map[string]string
		append  time.Time
		want    time.Time
	}{
		"gateway qos 0":          {map[string]string{mqttGatewayHeader: "0"}, append1, append1},
		"gateway qos 1":          {map[string]string{mqttGatewayHeader: "1"}, append1, append1},
		"gateway qos 2":          {map[string]string{mqttGatewayHeader: "2"}, append1, time.Time{}},
		"mqtt 5 qos 0":           {map[string]string{MQTT5HeaderQoS: "0"}, append1, append1},
		"mqtt 5 handoff, silent": {map[string]string{MQTT5HeaderQoS: "1"}, append1, time.Time{}},
		"older forwarder":        {map[string]string{"Nats-Msg-Id": "x"}, append1, time.Time{}},
		"no headers":             {nil, append1, time.Time{}},
		"no append time":         {map[string]string{mqttGatewayHeader: "1"}, time.Time{}, time.Time{}},
		"stated":                 {StampDeviceAccepted(map[string]string{MQTT5HeaderQoS: "1"}, accepted), append1, accepted},
		"stated wins":            {StampDeviceAccepted(map[string]string{mqttGatewayHeader: "1"}, accepted), append1, accepted},
		"stated, unreadable":     {map[string]string{HeaderDeviceAcceptedAt: "soon", mqttGatewayHeader: "1"}, append1, time.Time{}},
		"nothing to state":       {StampDeviceAccepted(map[string]string{HeaderDeviceAcceptedAt: "x"}, time.Time{}), append1, time.Time{}},
	} {
		at, ok := DevicePublishedAt(Message{Headers: c.headers, AppendTime: c.append})
		require.Equal(t, !c.want.IsZero(), ok, name)
		if ok {
			require.True(t, at.Equal(c.want), name)
		}
	}
}
