// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"testing"
	"time"

	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/require"
)

// The listener stamps Deadline = its own now + MQTT5DoorWindow and the responder judges it by its
// own clock, so the two clocks differ by whatever the nodes' skew is. A listener ahead of the
// responder by less than MQTT5DoorClockSkew must still be answered; beyond it, refused.
func TestMQTT5DoorRequestToleratesBoundedClockSkew(t *testing.T) {
	key, err := nkeys.CreateUser()
	require.NoError(t, err)
	public, err := key.PublicKey()
	require.NoError(t, err)
	reply := InboxPrefix(MQTT5FrontendPrincipal) + ".inbox"
	responderNow := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name          string
		listenerAhead time.Duration
		want          bool
	}{
		{"same clock", 0, true},
		{"listener ahead within the allowance", MQTT5DoorClockSkew - 100*time.Millisecond, true},
		{"listener ahead by exactly the allowance", MQTT5DoorClockSkew, true},
		{"listener ahead beyond the allowance", MQTT5DoorClockSkew + 100*time.Millisecond, false},
		{"listener behind", -3 * time.Second, true},
		{"listener behind past the whole window", -MQTT5DoorWindow - time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listenerNow := responderNow.Add(tc.listenerAhead)
			req := MQTT5DoorRequest{Instance: "inst-1", Reply: reply, UserNkey: public,
				Deadline: listenerNow.Add(MQTT5DoorWindow)}
			require.Equal(t, tc.want, req.Valid("inst-1", reply, responderNow))
		})
	}
	// I1, that a replay entry outlives any deadline a skewed replica can still accept, is checked
	// against the store's configured retention in device-management, which owns that store.
}
