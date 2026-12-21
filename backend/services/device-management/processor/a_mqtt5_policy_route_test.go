// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// askPolicy asks the tenant's mode the number of times given, each within the bound the listener
// itself gives a question (messaging.MQTT5DownlinkPolicyLease), and returns how many went
// unanswered.
func askPolicy(t *testing.T, rig *previewDoorRig, times int) int {
	t.Helper()
	unanswered := 0
	for range times {
		ctx, cancel := context.WithTimeout(t.Context(), messaging.MQTT5DownlinkPolicyLease)
		mode, err := rig.authorizer.DownlinkMode(ctx, "acme")
		cancel()
		if err != nil {
			unanswered++
			continue
		}
		require.Equal(t, control.ModeShadow, mode)
	}
	return unanswered
}

// 🔴 A DEVICE-MANAGEMENT POD THAT PREDATES THE POLICY QUESTION MUST NEVER RECEIVE ONE. During a
// rolling upgrade the listener's question would otherwise reach a v1.18 responder in the same
// queue group about as often as a current one: that responder decodes the door request with
// unknown fields refused, drops it unanswered, and the listener closes the session at its next
// downlink. The predecessor is planted here exactly as it subscribes: the CONNECT doors, the
// responders' queue group, nothing answered. Every question has to be answered by the current
// responder, and none may reach the predecessor, through either CONNECT door generation.
func TestMQTT5PolicyQuestionsNeverReachAPredecessorResponder(t *testing.T) {
	rig := newPreviewDoorRig(t)
	var predecessor atomic.Int64
	for _, subject := range []string{messaging.MQTT5AuthorizeSubject(previewInstance), natsauth.MQTT5StampedAuthorizeSubject(previewInstance)} {
		sub, err := rig.service.QueueSubscribe(subject, frontendAuthQueue, func(*nats.Msg) { predecessor.Add(1) })
		require.NoError(t, err)
		t.Cleanup(func() { _ = sub.Unsubscribe() })
	}
	require.NoError(t, messaging.ConfirmSubscribed(rig.service))

	for _, stamped := range []bool{false, true} {
		rig.authorizer.Stamped = stamped
		require.Zero(t, askPolicy(t, rig, 16), "stamped=%v: a policy question went unanswered", stamped)
	}
	require.Zero(t, predecessor.Load(), "a policy question reached a responder that cannot answer it")

	// Premise: the planted predecessor does share the CONNECT door, so it would have seen them.
	rig.authorizer.Stamped = true
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err := rig.authorizer.Authorize(ctx, "acme:"+previewBearer, nil, previewClientID)
	require.Error(t, err, "premise: only the predecessor serves the stamped CONNECT door here")
	require.Equal(t, int64(1), predecessor.Load())
}

// 🔴 A CONNECT BURST MUST NOT STARVE THE POLICY QUESTIONS. Every CONNECT slot is held here by a
// device whose authorization is still waiting on user-management; a further CONNECT is dropped
// as busy. The listener's question about a tenant it already serves must still be answered: it
// has slots of its own.
func TestMQTT5PolicyQuestionsHaveTheirOwnCapacity(t *testing.T) {
	release := make(chan struct{})
	var held atomic.Int32
	rig := previewDoorRigWithLookup(t, func(context.Context, string) (time.Time, error) {
		held.Add(1)
		<-release
		return time.Time{}, context.DeadlineExceeded
	})
	// Registered after the rig, so it runs before the responder waits for its work to end.
	t.Cleanup(func() { close(release) })
	rig.authorizer.Stamped = true

	for i := range frontendAuthMaxInFlight {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), messaging.MQTT5DoorWindow)
			defer cancel()
			_, _ = rig.authorizer.Authorize(ctx, "acme:"+previewBearer, nil, fmt.Sprintf("%s-%d", previewClientID, i))
		}()
	}
	require.Eventually(t, func() bool { return held.Load() == frontendAuthMaxInFlight }, 3*time.Second, 10*time.Millisecond,
		"premise: every CONNECT slot is held")
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	_, err := rig.authorizer.Authorize(ctx, "acme:"+previewBearer, nil, previewClientID)
	require.Error(t, err, "premise: a CONNECT beyond the slots is dropped")

	require.Zero(t, askPolicy(t, rig, 4), "a policy question waited behind the CONNECT door")
	require.Equal(t, int32(frontendAuthMaxInFlight), held.Load(), "premise: the CONNECTs still hold their slots")
}
