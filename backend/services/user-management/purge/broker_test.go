// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package purge

import (
	"context"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestBrokerSweepFailureClearsCleanWindowUntilSuccessfulRetry(t *testing.T) {
	nc := kvRig(t)
	js, err := nc.JetStream()
	require.NoError(t, err)
	stream := messaging.StreamName("inst1", streams.InboundEvents)
	_, err = js.AddStream(&nats.StreamConfig{Name: stream, Subjects: []string{messaging.StreamSubject("inst1", streams.InboundEvents)}})
	require.NoError(t, err)
	broker := NewBroker(kvConn{nc}, "inst1", nil)
	h := newHarness(t, broker)
	epoch := *h.deleteTenant("acme").PurgeEpoch
	require.NoError(t, h.passResult())
	require.NotNil(t, h.ledger("acme", epoch)[StoreBroker].CleanSince)

	h.clock = h.clock.Add(time.Hour)
	closed := kvRig(t)
	closed.Close()
	broker.conn = kvConn{closed}
	// Store failures are retryable ledger entries. The pass itself finishes.
	require.NoError(t, h.passResult())
	line := h.ledger("acme", epoch)[StoreBroker]
	require.False(t, line.Complete)
	require.NotEmpty(t, line.Failure)
	require.Nil(t, line.CleanSince)
	require.True(t, h.exists("acme"))

	for _, tenant := range []string{"acme", "globex"} {
		_, err = js.Publish(messaging.ScopedSubject("inst1", tenant, streams.InboundEvents), []byte(tenant))
		require.NoError(t, err)
	}
	h.clock = h.clock.Add(time.Minute)
	broker.conn = kvConn{nc}
	require.NoError(t, h.passResult())
	line = h.ledger("acme", epoch)[StoreBroker]
	require.Empty(t, line.Failure)
	require.NotNil(t, line.CleanSince)
	require.True(t, line.CleanSince.Equal(h.clock))
	require.EqualValues(t, 1, line.Rows)
	require.True(t, h.exists("acme"))
	info, err := js.StreamInfo(stream)
	require.NoError(t, err)
	require.EqualValues(t, 1, info.State.Msgs)
	msg, err := js.GetMsg(stream, info.State.LastSeq)
	require.NoError(t, err)
	require.Equal(t, "globex", string(msg.Data))
	h.clock = h.clock.Add(settleWindow)
	require.NoError(t, h.passResult())
	require.False(t, h.exists("acme"))
}

func TestBrokerErasesTenantFromEveryConfiguredGroup(t *testing.T) {
	nc := kvRig(t)
	js, err := nc.JetStream()
	require.NoError(t, err)
	cfg := &config.NatsShardGroupsConfiguration{Count: 3, Suffixes: []string{streams.InboundEvents, streams.ResolvedEvents}}
	for _, suffix := range cfg.Suffixes {
		for g := 0; g < cfg.Count; g++ {
			routed := messaging.GroupSuffix(suffix, g)
			_, err := js.AddStream(&nats.StreamConfig{Name: messaging.StreamName("inst1", routed), Subjects: []string{messaging.StreamSubject("inst1", routed)}})
			require.NoError(t, err)
			for _, tenant := range []string{"acme", "survivor"} {
				_, err = js.Publish(messaging.ScopedSubject("inst1", tenant, routed), []byte(tenant))
				require.NoError(t, err)
			}
		}
	}
	// Exercise the production store registration as well as Broker.Erase.
	stores := DefaultStores(nil, nil, kvConn{nc}, "inst1", nil, nil, cfg)
	var broker Store
	for _, store := range stores {
		if store.Name() == StoreBroker {
			broker = store
		}
	}
	require.NotNil(t, broker)
	out, err := broker.Erase(context.Background(), "acme", time.Now())
	require.NoError(t, err)
	require.EqualValues(t, 6, out.Rows)
	for _, suffix := range cfg.Suffixes {
		for g := 0; g < cfg.Count; g++ {
			routed := messaging.GroupSuffix(suffix, g)
			info, err := js.StreamInfo(messaging.StreamName("inst1", routed))
			require.NoError(t, err)
			require.EqualValues(t, 1, info.State.Msgs)
			raw, err := js.GetMsg(info.Config.Name, info.State.LastSeq)
			require.NoError(t, err)
			require.Equal(t, "survivor", string(raw.Data))
		}
	}
}
