// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/writerbatch"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// The consumer starts before its stream exists and through a broker that cannot answer, and still
// reads the stream once both are there: turning the setting on needs no restart.
func TestOptionalConsumerOpensOnceItsStreamExists(t *testing.T) {
	retry, hold := optionalRetry, optionalHold
	optionalRetry, optionalHold = 20*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { optionalRetry, optionalHold = retry, hold })

	g := newUnreadRig(t, 0)
	js := g.nmgr.js
	info, err := js.StreamInfo(g.stream)
	require.NoError(t, err)
	require.NoError(t, js.DeleteStream(g.stream))
	other, err := g.nmgr.nc.JetStream(nats.APIPrefix("nobody.answers"))
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// First a broker that does not answer: not "stream not found", and not the end either.
	g.nmgr.js = other
	fault, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	require.Nil(t, g.nmgr.awaitOptionalReader(fault, unreadSuffix))
	require.Error(t, fault.Err(), "returned before its context ended")
	stop()
	g.nmgr.js = js

	const total = 3 * writerbatch.MaxSize
	var acked, tries, largest atomic.Int32
	var open atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		g.nmgr.RunOptionalConsumer(ctx, unreadSuffix, func(batch []Message) (held []Message) {
			largest.Store(max(largest.Load(), int32(len(batch))))
			for i, m := range batch {
				if m.StreamSeq%2 == 1 && !open.Load() { // every other message waits
					tries.Add(1)
					held = append(held, batch[i])
					continue
				}
				_ = m.Ack()
				acked.Add(1)
			}
			return held
		})
	}()
	require.Never(t, func() bool { _, err := js.StreamInfo(g.stream); return err == nil },
		100*time.Millisecond, 20*time.Millisecond, "the consumer created the stream it should wait for")

	_, err = js.AddStream(&info.Config)
	require.NoError(t, err)
	g.publish("t1", total)
	require.Eventually(t, func() bool { return acked.Load() == total/2 && tries.Load() > 3*total }, 20*time.Second, 10*time.Millisecond,
		"the held messages must not stop the others, and must be tried again")
	open.Store(true)
	require.Eventually(t, func() bool { return acked.Load() == total }, 10*time.Second, 10*time.Millisecond)
	require.LessOrEqual(t, largest.Load(), int32(writerbatch.MaxSize))
	ci, err := js.ConsumerInfo(g.stream, g.durable)
	require.NoError(t, err)
	require.EqualValues(t, total, ci.Delivered.Consumer, "a held message was delivered again")
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the consumer did not stop")
	}
}

// Neither waiting to be handled, nor a slow handler, nor being held uses up a delivery.
func TestEveryFetchedMessageStaysInProgress(t *testing.T) {
	hold, renew := optionalHold, optionalRenew
	optionalHold, optionalRenew = 5*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { optionalHold, optionalRenew = hold, renew })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const total = writerbatch.MaxSize + 1 // the last one waits while the first batch is handled
	q := &heldQueue{arrived: make(chan struct{}, 1)}
	beats := make([]progressCounter, total)
	for i := range beats {
		q.put(NewConsumedMessage("s", nil, MaxDeliver, nil, &beats[i]))
	}
	renewed := func(least int32) bool {
		for i := range beats {
			if beats[i].beats.Load() < least {
				return false
			}
		}
		return true
	}
	done := make(chan struct{})
	go func() { defer close(done); q.renew(ctx) }()
	var calls, seen int
	q.run(ctx, func(batch []Message) []Message {
		calls++
		seen += len(batch)
		least := beats[0].beats.Load() + 3
		require.Eventually(t, func() bool { return renewed(least) }, 5*time.Second, time.Millisecond, "call %d", calls)
		if seen >= 3*total {
			cancel()
			return nil
		}
		return batch
	})
	<-done
	require.GreaterOrEqual(t, seen, 3*total, "held messages come back")
}

type progressCounter struct{ beats atomic.Int32 }

func (p *progressCounter) Ack() error        { return nil }
func (p *progressCounter) InProgress() error { p.beats.Add(1); return nil }
