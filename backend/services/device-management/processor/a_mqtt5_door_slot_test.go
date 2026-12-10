// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

// A Preview grant records its client-id slot and, if the grant is never delivered, gives it back.
// A CONNECT with the same client id that was admitted on that slot in between (on the broker door,
// say) has a live session the slot now counts, so the release must leave it.
func TestAnUndeliveredGrantKeepsASlotAnotherConnectUsed(t *testing.T) {
	ctx := context.Background()
	b := &sessionBound{store: newMemKV(), key: testIndexKey(t), evictor: newFakeEvictor(), max: 2}
	required := clientID("acme", "dev", "")
	now := time.Unix(1_780_000_000, 0)

	grantCtx, slot := withSlotRecorder(ctx)
	require.Empty(t, b.admit(grantCtx, "acme", "dev", required, ":a", now))
	require.NotEmpty(t, slot.id, "the Preview grant recorded a new slot")
	require.Empty(t, b.admit(ctx, "acme", "dev", required, ":a", now.Add(time.Second)),
		"a second CONNECT with the same client id is admitted on the recorded slot")

	require.NoError(t, b.release(ctx, slot.key, slot.id, slot.grant))
	entry, err := b.store.Get(ctx, slot.key)
	require.NoError(t, err)
	require.Contains(t, string(entry.Value()), slot.id, "the slot of a live session must not be released")

	// Control: with no CONNECT in between, the undelivered grant's slot is given back.
	grantCtx, slot = withSlotRecorder(ctx)
	require.Empty(t, b.admit(grantCtx, "acme", "dev", required, ":b", now))
	require.NoError(t, b.release(ctx, slot.key, slot.id, slot.grant))
	entry, err = b.store.Get(ctx, slot.key)
	require.NoError(t, err)
	require.NotContains(t, string(entry.Value()), slot.id)
}

// The cleanup of an undelivered grant must not release the slot a LATER grant recorded for the
// same client id: with a cap of one, the first grant's slot is evicted for another id and then
// recorded again by a second Preview CONNECT, whose session the slot now counts.
func TestAnUndeliveredGrantKeepsASlotALaterGrantRecorded(t *testing.T) {
	ctx := context.Background()
	b := &sessionBound{store: newMemKV(), key: testIndexKey(t), evictor: newFakeEvictor(), max: 1}
	required := clientID("acme", "dev", "")
	now := time.Unix(1_780_000_000, 0)

	firstCtx, first := withSlotRecorder(ctx)
	require.Empty(t, b.admit(firstCtx, "acme", "dev", required, ":a", now))
	require.Empty(t, b.admit(ctx, "acme", "dev", required, ":b", now.Add(time.Second)), "evicts :a")
	secondCtx, second := withSlotRecorder(ctx)
	require.Empty(t, b.admit(secondCtx, "acme", "dev", required, ":a", now.Add(2*time.Second)), "evicts :b, records :a again")
	require.Equal(t, first.id, second.id, "the slot id is the same digest both times")

	require.NoError(t, b.release(ctx, first.key, first.id, first.grant))
	entry, err := b.store.Get(ctx, first.key)
	require.NoError(t, err)
	require.Contains(t, string(entry.Value()), second.id, "the later grant's slot must not be released")

	require.NoError(t, b.release(ctx, second.key, second.id, second.grant))
	entry, err = b.store.Get(ctx, second.key)
	require.NoError(t, err)
	require.NotContains(t, string(entry.Value()), second.id, "its own grant's cleanup still releases it")
}

// A replay claim the store never acknowledges must not spend the whole request: the refusal that
// follows still has time to reach the listener, which otherwise waits out its CONNECT deadline.
func TestMQTT5DoorAnswersAReplayClaimThatIsNeverAcknowledged(t *testing.T) {
	drops := dropCounter()
	rig := newPreviewDoorRig(t, func(r *CalloutResponder, _ *nats.Conn) { r.WithFrontendDropCounter(drops) })
	// The store goes away and something that never answers takes its subject: the claim gets no
	// acknowledgement and no "no responders" either.
	js, err := rig.admin.JetStream()
	require.NoError(t, err)
	require.NoError(t, js.DeleteStream(messaging.MQTT5ReplayStream(previewInstance)))
	silent, err := rig.admin.SubscribeSync(messaging.MQTT5NonceSubject(previewInstance, "*"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = silent.Unsubscribe() })
	require.NoError(t, rig.admin.Flush())

	started := time.Now()
	reply := sendDoor(t, rig, messaging.MQTT5DoorWindow, nil)
	require.NotNil(t, reply, "an unacknowledged replay claim is answered, not left to the listener's deadline")
	require.Equal(t, genericAuthFailure, reply.Error)
	require.Empty(t, reply.JWT)
	require.Less(t, time.Since(started), messaging.MQTT5DoorWindow-messaging.MQTT5DoorClockSkew)
	require.Equal(t, 1.0, testutil.ToFloat64(drops.WithLabelValues(frontendDropReplayStore)))
}

// I1: a replay entry must outlive any deadline a skewed replica can still accept, read from the
// retention the store is actually configured with.
func TestTheReplayStoreOutlivesEveryAcceptedDeadline(t *testing.T) {
	cfg := FrontendReplayStoreConfig(previewInstance)
	require.GreaterOrEqual(t, cfg.MaxAge, messaging.MQTT5DoorWindow+2*messaging.MQTT5DoorClockSkew)
}
