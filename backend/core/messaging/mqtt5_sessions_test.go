// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestPreviewVisitsLiveOwnerWhileAnotherMemberIsSilent(t *testing.T) {
	b := startGuardBroker(t)
	_, err := b.js.CreateKeyValue(&nats.KeyValueConfig{Bucket: LockBucketName(guardInstance), TTL: 30 * time.Second})
	require.NoError(t, err)
	for _, member := range []string{"live", "silent"} {
		_, err := b.js.Publish(MQTT5MemberSubject(guardInstance, member), []byte("1"))
		require.NoError(t, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	seen := make(chan struct{})
	var once sync.Once
	var ownsLease atomic.Bool
	_, err = SubscribeSynced(b.nc, MQTT5ControlSubject(guardInstance, "silent"), func(*nats.Msg) {
		once.Do(func() { close(seen) })
	})
	require.NoError(t, err)
	_, err = SubscribeSynced(b.nc, MQTT5ControlSubject(guardInstance, "live"), func(msg *nats.Msg) {
		select {
		case <-seen:
			if ownsLease.Load() {
				_ = msg.Respond([]byte(`{"ok":true,"kicked":1,"ownsLease":true}`))
			} else {
				_ = msg.Respond([]byte(`{"ok":true,"kicked":1}`))
			}
		case <-t.Context().Done():
		}
	})
	require.NoError(t, err)
	var killed int
	err = VisitMQTT5Replicas(ctx, b.nc, guardInstance, MQTT5ReplicaControl{Inventory: true}, func(reply MQTT5ReplicaSessions) {
		killed += reply.Kicked
	})
	require.ErrorContains(t, err, "replica did not confirm")
	require.Equal(t, 1, killed, "the confirmed owner's result survives a different member's lost reply")

	ownsLease.Store(true)
	newCtx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	killed = 0
	err = VisitMQTT5Replicas(newCtx, b.nc, guardInstance, MQTT5ReplicaControl{Inventory: true}, func(reply MQTT5ReplicaSessions) {
		killed += reply.Kicked
	})
	require.NoError(t, err, "a confirmed current serving lease rules out live sessions on the silent member")
	require.Equal(t, 1, killed)

	evictCtx, stopEvict := context.WithTimeout(t.Context(), time.Second)
	defer stopEvict()
	killed = 0
	err = VisitMQTT5Replicas(evictCtx, b.nc, guardInstance, MQTT5ReplicaControl{Evict: "client-hash"}, func(reply MQTT5ReplicaSessions) {
		killed += reply.Kicked
	})
	require.NoError(t, err)
	require.NoError(t, evictCtx.Err(), "the caller still needs its deadline to write the new suffix")
	require.Equal(t, 1, killed)
}
