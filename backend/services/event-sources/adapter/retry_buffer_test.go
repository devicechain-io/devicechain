// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package adapter

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type retryCall struct {
	ctx  context.Context
	msgs []messaging.Message
	done func(error)
}

type retryWriter struct{ calls chan retryCall }

type retryWriterFunc func(context.Context, []messaging.Message, func(error))

func (f retryWriterFunc) Submit(ctx context.Context, msgs []messaging.Message, done func(error)) {
	f(ctx, msgs, done)
}

func freezeRetryClock(b *RetryBuffer) *atomic.Int64 {
	clock := new(atomic.Int64)
	clock.Store(time.Now().UnixNano())
	b.now = func() time.Time { return time.Unix(0, clock.Load()) }
	return clock
}

func (w *retryWriter) Submit(ctx context.Context, msgs []messaging.Message, done func(error)) {
	select {
	case w.calls <- retryCall{ctx, msgs, done}:
	case <-ctx.Done():
		done(ctx.Err())
	}
}

func nextRetry(t *testing.T, w *retryWriter) retryCall {
	t.Helper()
	select {
	case c := <-w.calls:
		return c
	case <-time.After(3 * time.Second):
		t.Fatal("no retry submission")
		return retryCall{}
	}
}

func testRetryBuffer(t *testing.T, max, tenant int64) (*RetryBuffer, *retryWriter) {
	t.Helper()
	w := &retryWriter{calls: make(chan retryCall, 10)}
	b, err := NewRetryBuffer(w, RetryBufferOptions{MaxBytes: max, TenantBytes: tenant, RetryInterval: time.Millisecond})
	require.NoError(t, err)
	return b, w
}

func runRetryBuffer(t *testing.T, b *RetryBuffer) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- b.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-ended:
			require.ErrorIs(t, err, context.Canceled)
		case <-time.After(3 * time.Second):
			t.Error("buffer did not stop on cancellation")
		}
	})
	return cancel
}

func retryPublication(t *testing.T, tenant string, delivered *atomic.Int64) *Publication {
	t.Helper()
	msgs, _, err := NewEmitter(&fakeWriter{}, fixedNow, "sp", true).
		BuildMeasurements(tenant, "src", "dev-1", numberedSamples(600))
	require.NoError(t, err)
	require.Len(t, msgs, 3)
	return &Publication{Tenant: tenant, Messages: msgs, Delivered: func() { delivered.Add(1) }}
}

// Use a real JetStream dedup table; a fake store keyed by DedupID would merely assume
// the guarantee this test is meant to prove.
func retryStore(t *testing.T) nats.JetStreamContext {
	t.Helper()
	s, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir()})
	require.NoError(t, err)
	s.Start()
	t.Cleanup(s.Shutdown)
	require.True(t, s.ReadyForConnections(3*time.Second))
	nc, err := nats.Connect(s.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	_, err = js.AddStream(&nats.StreamConfig{Name: "retry", Subjects: []string{"retry.*"}, Storage: nats.MemoryStorage,
		Duplicates: time.Duration(streams.DuplicateWindowSecondsFor(streams.InboundEvents)) * time.Second})
	require.NoError(t, err)
	return js
}

func storeRetry(t *testing.T, js nats.JetStreamContext, tenant string, m messaging.Message) *nats.PubAck {
	t.Helper()
	nm := nats.NewMsg("retry." + tenant)
	nm.Data = m.Value
	nm.Header.Set(nats.MsgIdHdr, m.DedupID)
	ack, err := js.PublishMsg(nm)
	require.NoError(t, err)
	return ack
}

func TestRetryBufferOutageRecoveryAndAmbiguousAck(t *testing.T) {
	for _, ambiguous := range []bool{false, true} {
		t.Run(map[bool]string{false: "outage", true: "ambiguous_ack"}[ambiguous], func(t *testing.T) {
			js := retryStore(t)
			var delivered atomic.Int64
			pub := retryPublication(t, "acme", &delivered)
			b, w := testRetryBuffer(t, 1<<20, 1<<19)
			require.NoError(t, b.Enqueue(pub))
			before := b.Snapshot()
			require.Positive(t, before.BacklogBytes)
			runRetryBuffer(t, b)
			first := nextRetry(t, w)
			tenant, ok := core.TenantFromContext(first.ctx)
			require.True(t, ok)
			assert.Equal(t, "acme", tenant)
			assert.Equal(t, pub.Messages, first.msgs)
			assert.Equal(t, before.BacklogBytes, b.Snapshot().BacklogBytes, "Submit is not an ack")
			assert.Zero(t, delivered.Load())
			if ambiguous {
				// A prefix landed, but its PubAck was lost. The whole built publication
				// must be offered again without changing ANY stamps or identifiers.
				storeRetry(t, js, pub.Tenant, first.msgs[0])
			}
			first.done(errors.New("broker unavailable or ack lost"))
			second := nextRetry(t, w)
			firstDeadline, firstOK := first.ctx.Deadline()
			secondDeadline, secondOK := second.ctx.Deadline()
			require.True(t, firstOK, "first attempt must carry a deadline")
			require.True(t, secondOK, "retry must carry a deadline")
			expiry := b.entriesExpiryForTest(pub.Tenant)
			assert.False(t, firstDeadline.After(expiry), "first attempt must fit the original lifetime")
			assert.False(t, secondDeadline.After(expiry), "retry must not extend the original lifetime")
			assert.Equal(t, first.msgs, second.msgs, "retry rebuilt or restamped the publication")
			assert.Equal(t, pub.Messages, second.msgs)
			for i, m := range second.msgs {
				ack := storeRetry(t, js, pub.Tenant, m)
				assert.Equal(t, ambiguous && i == 0, ack.Duplicate)
			}
			assert.Zero(t, delivered.Load(), "still awaiting acknowledgment")
			second.done(nil)
			require.Eventually(t, func() bool { return delivered.Load() == 1 }, time.Second, time.Millisecond)
			assert.Zero(t, b.Snapshot().BacklogBytes)
			assert.Zero(t, b.Snapshot().OldestAge)
			assert.EqualValues(t, 1, b.Snapshot().Delivered)
			info, err := js.StreamInfo("retry")
			require.NoError(t, err)
			assert.EqualValues(t, len(pub.Messages), info.State.Msgs)
			for i, m := range pub.Messages {
				stored, err := js.GetMsg("retry", uint64(i+1))
				require.NoError(t, err)
				assert.Equal(t, m.Value, stored.Data, "stored stamps must be the original stamps")
			}
		})
	}
}

// An entry with less than a quarter of its lifetime left must have EVERY attempt
// capped at the original expiry. The quarter-lifetime bound alone would let the
// attempt outlive the entry, and cancellation alone is not a publish cutoff.
func TestRetryBufferAttemptsAreCappedAtOriginalExpiry(t *testing.T) {
	var delivered atomic.Int64
	b, w := testRetryBuffer(t, 1<<20, 1<<19)
	b.maxAge = 10 * time.Second
	// Age the entry to 90% of its lifetime; the clock still tracks real time so
	// the attempt contexts (which use the real clock) compare against it.
	b.now = func() time.Time { return time.Now().Add(-9 * time.Second) }
	pub := retryPublication(t, "acme", &delivered)
	require.NoError(t, b.Enqueue(pub))
	expiry := b.entriesExpiryForTest(pub.Tenant)
	require.Less(t, time.Until(expiry), b.maxAge/4, "less than a quarter of the lifetime must remain")
	runRetryBuffer(t, b)
	first := nextRetry(t, w)
	firstDeadline, ok := first.ctx.Deadline()
	require.True(t, ok, "first attempt must carry a deadline")
	assert.False(t, firstDeadline.After(expiry), "first attempt must be capped at the original expiry")
	first.done(errors.New("broker unavailable"))
	second := nextRetry(t, w)
	secondDeadline, ok := second.ctx.Deadline()
	require.True(t, ok, "retry must carry a deadline")
	assert.False(t, secondDeadline.After(expiry), "retry must be capped at the original expiry")
	second.done(nil)
	require.Eventually(t, func() bool { return delivered.Load() == 1 }, time.Second, time.Millisecond)
}

func TestRetryBufferByteCapAndTenantFairness(t *testing.T) {
	var delivered atomic.Int64
	a := retryPublication(t, "aaaa", &delivered)
	bpub := retryPublication(t, "bbbb", &delivered)
	cpub := retryPublication(t, "cccc", &delivered)
	cost := retryPublicationBytes(a)
	otherCost := retryPublicationBytes(bpub)
	// Content hashes are variable-width base36. Every tenant must fit its own
	// quota, so the third admission can ONLY be refused by the aggregate cap.
	share := max(cost, otherCost, retryPublicationBytes(cpub))
	total := cost + otherCost
	b, w := testRetryBuffer(t, total, share)
	require.NoError(t, b.Enqueue(a))
	for i := 0; i < 4; i++ {
		require.ErrorIs(t, b.Enqueue(a), ErrRetryBufferFull)
	}
	require.NoError(t, b.Enqueue(bpub), "the noisy tenant must leave the other's share available")
	require.ErrorIs(t, b.Enqueue(cpub), ErrRetryBufferFull)
	assert.Equal(t, total, b.Snapshot().BacklogBytes)
	assert.EqualValues(t, 5, b.Snapshot().Overflow)
	assert.Zero(t, delivered.Load(), "overflow must never be counted as delivery")
	runRetryBuffer(t, b)
	first := nextRetry(t, w)
	assert.Equal(t, a.Messages, first.msgs)
	first.done(errors.New("refusal"))
	second := nextRetry(t, w)
	assert.Equal(t, bpub.Messages, second.msgs, "a failing tenant must not monopolize retries")
	second.done(nil)
	third := nextRetry(t, w)
	assert.Equal(t, a.Messages, third.msgs, "another tenant's admission must not evict existing work")
	third.done(nil)
	require.Eventually(t, func() bool { return delivered.Load() == 2 }, time.Second, time.Millisecond)
	assert.EqualValues(t, 2, b.Snapshot().Delivered)
	assert.Zero(t, b.Snapshot().BacklogBytes)

	tooSmall, _ := testRetryBuffer(t, cost-1, cost-1)
	require.ErrorIs(t, tooSmall.Enqueue(a), ErrRetryBufferFull, "a single oversize publication cannot bypass the cap")
	assert.Zero(t, tooSmall.Snapshot().BacklogBytes)
	assert.EqualValues(t, 1, tooSmall.Snapshot().Overflow)
	assert.EqualValues(t, 2, delivered.Load())
}

func TestRetryBufferCancellationAbandonsIncludingInFlight(t *testing.T) {
	var delivered atomic.Int64
	b, w := testRetryBuffer(t, 1<<20, 1<<19)
	require.NoError(t, b.Enqueue(retryPublication(t, "acme", &delivered)))
	require.NoError(t, b.Enqueue(retryPublication(t, "other", &delivered)))
	cancel := runRetryBuffer(t, b)
	inFlight := nextRetry(t, w)
	otherInFlight := nextRetry(t, w)
	cancel()
	require.Eventually(t, func() bool { return b.Snapshot().Abandoned == 2 }, time.Second, time.Millisecond)
	assert.Zero(t, b.Snapshot().BacklogBytes)
	assert.Zero(t, b.Snapshot().OldestAge)
	assert.Zero(t, b.Snapshot().Delivered)
	assert.Zero(t, b.Snapshot().Overflow)
	assert.Zero(t, delivered.Load())
	require.ErrorIs(t, b.Enqueue(retryPublication(t, "acme", &delivered)), ErrRetryBufferClosed)
	// The writer can finish after cancellation. It must not resurrect delivery or block.
	inFlight.done(nil)
	otherInFlight.done(nil)
	assert.Zero(t, delivered.Load())
	select {
	case <-inFlight.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("in-flight publish context was not cancelled")
	}
	assert.Empty(t, w.calls, "nothing may be resubmitted after Run returns")
}

func TestRetryBufferTenantRotationWhenAllReady(t *testing.T) {
	var delivered atomic.Int64
	b, calls := testRetryBuffer(t, 1<<22, 1<<21)
	clock := freezeRetryClock(b)
	a1 := retryPublication(t, "aaaa", &delivered)
	a2 := retryPublication(t, "aaaa", &delivered)
	a2.Messages[0].DedupID += "-second"
	other := retryPublication(t, "bbbb", &delivered)
	require.NoError(t, b.Enqueue(a1))
	require.NoError(t, b.Enqueue(a2))
	require.NoError(t, b.Enqueue(other))
	var attempts atomic.Int64
	b.writer = retryWriterFunc(func(ctx context.Context, msgs []messaging.Message, done func(error)) {
		calls.Submit(ctx, msgs, done)
		if attempts.Add(1) == 1 {
			// Complete synchronously so the failure is processed before choosing
			// again. A2 and B remain ready at exactly the same injected time.
			done(errors.New("first tenant failed"))
		}
	})
	runRetryBuffer(t, b)
	first := nextRetry(t, calls)
	require.Equal(t, a1.Messages, first.msgs, "oldest ready publication goes first")
	second := nextRetry(t, calls)
	require.Equal(t, other.Messages, second.msgs, "rotate tenants even when A has another ready entry")
	second.done(nil)
	third := nextRetry(t, calls)
	require.Equal(t, a2.Messages, third.msgs, "choose the oldest ready entry, skipping A1's backoff")
	third.done(nil)
	require.Eventually(t, func() bool { return delivered.Load() == 2 }, time.Second, time.Millisecond)
	clock.Add(int64(b.opts.RetryInterval))
	b.signal()
	fourth := nextRetry(t, calls)
	require.Equal(t, a1.Messages, fourth.msgs)
	fourth.done(nil)
	require.Eventually(t, func() bool { return delivered.Load() == 3 }, time.Second, time.Millisecond)
}

func TestRetryBufferConstructorUsesStreamWindow(t *testing.T) {
	w := &retryWriter{calls: make(chan retryCall, 10)}
	opts := RetryBufferOptions{MaxBytes: 1024, TenantBytes: 512, RetryInterval: time.Second}
	var ages []time.Duration
	for _, suffix := range []string{streams.InboundEvents, streams.DeadLetters} {
		b, err := newRetryBuffer(w, opts, suffix)
		require.NoError(t, err)
		window := time.Duration(streams.DuplicateWindowSecondsFor(suffix)) * time.Second
		require.Equal(t, window/2, b.maxAge, suffix)
		ages = append(ages, b.maxAge)
	}
	require.NotEqual(t, ages[0], ages[1], "the test streams must have different duplicate windows")
	_, err := newRetryBuffer(w, opts, "undeclared-retry-stream")
	require.Error(t, err)
}

func TestRetryBufferLossCallbacksAndQuotaReasons(t *testing.T) {
	for _, trigger := range []string{"snapshot", "enqueue", "run", "abandoned", "tenant", "total"} {
		t.Run(trigger, func(t *testing.T) {
			var delivered atomic.Int64
			pub := retryPublication(t, "aaaa", &delivered)
			cost := retryPublicationBytes(pub)
			maxBytes, tenantBytes := cost*4, cost*2
			if trigger == "tenant" {
				tenantBytes = cost
			} else if trigger == "total" {
				maxBytes, tenantBytes = cost, cost
			}
			b, w := testRetryBuffer(t, maxBytes, tenantBytes)
			clock := freezeRetryClock(b)
			type loss struct {
				reason string
				err    error
			}
			losses := make(chan loss, 10)
			pub.Dropped = func(reason string, err error) { losses <- loss{reason, err} }
			require.NoError(t, b.Enqueue(pub))
			// Admission owns its callbacks as well as message storage.
			pub.Dropped = func(string, error) { t.Error("callback changed after admission") }
			wantReason, wantErr := "expired", error(context.DeadlineExceeded)
			var late *retryCall
			switch trigger {
			case "snapshot", "enqueue", "run":
				clock.Add(int64(b.maxAge))
				switch trigger {
				case "snapshot":
					b.Snapshot()
				case "enqueue":
					require.NoError(t, b.Enqueue(retryPublication(t, "bbbb", &delivered)))
				case "run":
					runRetryBuffer(t, b)
				}
			case "abandoned":
				cancel := runRetryBuffer(t, b)
				call := nextRetry(t, w)
				late = &call
				cancel()
				wantReason, wantErr = "abandoned", context.Canceled
			case "tenant", "total":
				refused := retryPublication(t, "aaaa", &delivered)
				refused.Dropped = func(reason string, err error) { losses <- loss{reason, err} }
				if trigger == "tenant" {
					wantErr = ErrRetryBufferTenantFull
				} else {
					refused.Tenant = "bbbb"
					wantErr = ErrRetryBufferTotalFull
				}
				wantReason = "overflow"
				err := b.Enqueue(refused)
				require.ErrorIs(t, err, ErrRetryBufferFull)
				require.ErrorIs(t, err, wantErr)
				if trigger == "tenant" {
					require.NotErrorIs(t, err, ErrRetryBufferTotalFull)
				} else {
					require.NotErrorIs(t, err, ErrRetryBufferTenantFull)
				}
			}
			select {
			case got := <-losses:
				assert.Equal(t, wantReason, got.reason)
				assert.ErrorIs(t, got.err, wantErr)
			case <-time.After(time.Second):
				t.Fatal("loss callback was not invoked")
			}
			if late != nil {
				late.done(nil)
			}
			b.Snapshot()
			assert.Empty(t, losses, "loss must be reported exactly once")
			assert.Zero(t, delivered.Load(), "loss is never delivery")
		})
	}
}

func TestRetryBufferLossCallbackCanSnapshot(t *testing.T) {
	for _, reason := range []string{"expired", "overflow", "abandoned"} {
		t.Run(reason, func(t *testing.T) {
			var delivered atomic.Int64
			pub := retryPublication(t, "aaaa", &delivered)
			cost := retryPublicationBytes(pub)
			b, _ := testRetryBuffer(t, cost, cost)
			clock := freezeRetryClock(b)
			observed := make(chan RetryBufferSnapshot, 1)
			pub.Dropped = func(string, error) { observed <- b.Snapshot() }
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				switch reason {
				case "expired":
					_ = b.Enqueue(pub)
					clock.Add(int64(b.maxAge))
					b.Snapshot()
				case "overflow":
					tooLarge := *pub
					tooLarge.Messages = append(tooLarge.Messages, pub.Messages...)
					_ = b.Enqueue(&tooLarge)
				case "abandoned":
					_ = b.Enqueue(pub)
					ctx, cancel := context.WithCancel(context.Background())
					cancel()
					_ = b.Run(ctx)
				}
			}()
			select {
			case <-finished:
			case <-time.After(time.Second):
				t.Fatal("loss callback deadlocked calling Snapshot")
			}
			select {
			case snapshot := <-observed:
				assert.Zero(t, snapshot.BacklogBytes)
				assert.EqualValues(t, 1, snapshot.Expired+snapshot.Overflow+snapshot.Abandoned)
			default:
				t.Fatal("missing reentrant loss callback")
			}
		})
	}
}

func TestRetryBufferAgeCapDerivedAndEnforced(t *testing.T) {
	var delivered atomic.Int64
	b, w := testRetryBuffer(t, 1<<20, 1<<19)
	window := time.Duration(streams.DuplicateWindowSecondsFor(streams.InboundEvents)) * time.Second
	require.Positive(t, b.maxAge)
	require.Less(t, b.maxAge, window)
	assert.Equal(t, window/2, b.maxAge, "derive from the actual inbound stream, not a copied literal")
	now := time.Now()
	b.now = func() time.Time { return now }
	require.NoError(t, b.Enqueue(retryPublication(t, "acme", &delivered)))
	now = now.Add(b.maxAge - time.Nanosecond)
	assert.Equal(t, b.maxAge-time.Nanosecond, b.Snapshot().OldestAge)
	assert.Positive(t, b.Snapshot().BacklogBytes)
	now = now.Add(time.Nanosecond)
	runRetryBuffer(t, b)
	require.Eventually(t, func() bool { return b.Snapshot().Expired == 1 }, time.Second, time.Millisecond)
	assert.Zero(t, b.Snapshot().BacklogBytes)
	assert.Zero(t, delivered.Load())
	assert.Empty(t, w.calls, "expired work must never be submitted")
}

func TestRetryBufferInFlightExpiresWithoutAck(t *testing.T) {
	var delivered atomic.Int64
	b, w := testRetryBuffer(t, 1<<20, 1<<19)
	// Shorten only the test instance so a lost callback can be exercised without
	// waiting half the production duplicate window.
	b.maxAge = 100 * time.Millisecond
	require.NoError(t, b.Enqueue(retryPublication(t, "acme", &delivered)))
	runRetryBuffer(t, b)
	c := nextRetry(t, w)
	deadline, ok := c.ctx.Deadline()
	require.True(t, ok)
	require.LessOrEqual(t, time.Until(deadline), b.maxAge)
	require.Eventually(t, func() bool { return b.Snapshot().Expired == 1 }, time.Second, time.Millisecond)
	c.done(nil)
	assert.Zero(t, delivered.Load())
	assert.Zero(t, b.Snapshot().BacklogBytes)
	assert.Empty(t, w.calls)
}

func TestRetryBufferSlowTenantDoesNotBlockOthers(t *testing.T) {
	var delivered atomic.Int64
	b, w := testRetryBuffer(t, 1<<22, 1<<21)
	for i := 0; i < 3; i++ {
		require.NoError(t, b.Enqueue(retryPublication(t, "aaaa", &delivered)))
	}
	require.NoError(t, b.Enqueue(retryPublication(t, "bbbb", &delivered)))
	runRetryBuffer(t, b)
	first := nextRetry(t, w)
	tenant, _ := core.TenantFromContext(first.ctx)
	require.Equal(t, "aaaa", tenant)
	// A's writer only calls back when its attempt context ends.
	go func() { <-first.ctx.Done(); first.done(first.ctx.Err()) }()
	second := nextRetry(t, w)
	tenant, _ = core.TenantFromContext(second.ctx)
	require.Equal(t, "bbbb", tenant, "B must precede any second A attempt")
	second.done(nil)
	require.Eventually(t, func() bool { return delivered.Load() == 1 }, time.Second, time.Millisecond)
	assert.Empty(t, w.calls, "only one attempt per tenant may be in flight")
}

func TestRetryBufferBlockedAdmissionDoesNotBlockOtherTenant(t *testing.T) {
	var delivered atomic.Int64
	b, _ := testRetryBuffer(t, 1<<22, 1<<21)
	b.maxAge = 2 * time.Second
	started := make(chan context.Context, 1)
	bDone := make(chan struct{}, 1)
	b.writer = retryWriterFunc(func(ctx context.Context, _ []messaging.Message, done func(error)) {
		tenant, _ := core.TenantFromContext(ctx)
		if tenant == "cccc" {
			return // Lost acknowledgment; only Run's timer can report its expiry.
		}
		if tenant == "aaaa" {
			select {
			case started <- ctx:
			default:
			}
			<-ctx.Done() // Block Submit itself, rather than just delaying its callback.
			done(ctx.Err())
			return
		}
		done(nil)
	})
	// C will expire while A is still inside Submit. Its loss callback must run
	// promptly, even though the admission worker cannot take any more work yet.
	lost := make(chan string, 1)
	old := retryPublication(t, "cccc", &delivered)
	old.Dropped = func(reason string, _ error) { lost <- reason }
	b.now = func() time.Time { return time.Now().Add(-b.maxAge + 100*time.Millisecond) }
	require.NoError(t, b.Enqueue(old))
	b.now = time.Now
	require.NoError(t, b.Enqueue(retryPublication(t, "aaaa", &delivered)))
	runRetryBuffer(t, b)
	var aCtx context.Context
	select {
	case aCtx = <-started:
	case <-time.After(time.Second):
		t.Fatal("A never entered Submit")
	}
	select {
	case reason := <-lost:
		require.Equal(t, "expired", reason)
	case <-time.After(300 * time.Millisecond):
		t.Fatal("blocked admission stalled Run's expiry timer")
	}
	other := retryPublication(t, "bbbb", &delivered)
	other.Delivered = func() { bDone <- struct{}{} }
	require.NoError(t, b.Enqueue(other))
	select {
	case <-bDone:
	case <-time.After(time.Second):
		t.Fatal("B stalled behind A's admission until the entry lifetime")
	}
	deadline, ok := aCtx.Deadline()
	require.True(t, ok)
	require.True(t, deadline.Before(b.entriesExpiryForTest("aaaa")), "bound the accepted publication too, not just its handoff")
	assert.Zero(t, delivered.Load(), "failed admission must not count as delivery")
}

func TestRetryBufferSharedDispatcherYieldsBeforeExpiry(t *testing.T) {
	var delivered atomic.Int64
	b, w := testRetryBuffer(t, 1<<22, 1<<21)
	b.maxAge = 2 * time.Second
	// A timed-out B cannot retry within the progress bound. Its first handoff
	// must have time left after A's deadline and capacity-release delay.
	b.opts.RetryInterval = b.maxAge / 2
	w.calls = make(chan retryCall) // The shipped async writer's unbuffered handoff.
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	started := make(chan struct{}, 1)
	go func() {
		defer close(stopped)
		for {
			select {
			case c := <-w.calls:
				tenant, _ := core.TenantFromContext(c.ctx)
				if tenant == "aaaa" {
					select {
					case started <- struct{}{}:
					default:
					}
					// Submit has returned, but dispatching A's remaining pieces
					// occupies the one dispatcher until its publish deadline.
					select {
					case <-c.ctx.Done():
						// Ordered-writer capacity is released after settling and
						// failure backoff, rather than exactly at the deadline.
						select {
						case <-time.After(b.maxAge / 16):
						case <-ctx.Done():
						}
					case <-ctx.Done():
					}
					c.done(context.DeadlineExceeded)
				} else {
					c.done(c.ctx.Err())
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	require.NoError(t, b.Enqueue(retryPublication(t, "aaaa", &delivered)))
	runRetryBuffer(t, b)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("dispatcher never took A")
	}
	other := retryPublication(t, "bbbb", &delivered)
	bDone := make(chan struct{}, 1)
	other.Delivered = func() { bDone <- struct{}{} }
	require.NoError(t, b.Enqueue(other))
	select {
	case <-bDone:
	case <-time.After(time.Second):
		t.Fatal("shared dispatcher held B until A's entry expired")
	}
	assert.Zero(t, delivered.Load())
}

func TestRetryBufferRunExpiresWithoutSnapshot(t *testing.T) {
	var delivered atomic.Int64
	b, w := testRetryBuffer(t, 1<<20, 1<<19)
	b.maxAge = 100 * time.Millisecond
	pub := retryPublication(t, "acme", &delivered)
	lost := make(chan retryLoss, 2)
	pub.Dropped = func(reason string, err error) { lost <- retryLoss{reason: reason, err: err} }
	require.NoError(t, b.Enqueue(pub))
	runRetryBuffer(t, b)
	c := nextRetry(t, w) // Return from Submit but never acknowledge or signal the buffer.
	select {
	case loss := <-lost:
		assert.Equal(t, "expired", loss.reason)
		assert.ErrorIs(t, loss.err, context.DeadlineExceeded)
	case <-time.After(time.Second):
		t.Fatal("Run did not expire an unacknowledged entry autonomously")
	}
	b.mu.Lock()
	stats := b.stats // Snapshot would itself expire entries and mask a missing timer.
	b.mu.Unlock()
	assert.EqualValues(t, 1, stats.Expired)
	assert.Zero(t, stats.BacklogBytes)
	require.Error(t, c.ctx.Err())
	c.done(nil)
	assert.Zero(t, delivered.Load())
	assert.Empty(t, lost, "expiry must notify exactly once")
}

func (b *RetryBuffer) entriesExpiryForTest(tenant string) time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, e := range b.entries {
		if e.pub.Tenant == tenant {
			return e.added.Add(b.maxAge)
		}
	}
	return time.Time{}
}

func TestRetryBufferOwnsBuiltMessageStorage(t *testing.T) {
	var delivered atomic.Int64
	m := messaging.Message{Subject: "inbound", Key: []byte("dev"), Value: []byte("original"),
		DedupID: "acme-1", Headers: map[string]string{"trace": "original"}}
	pub := &Publication{Tenant: "acme", Messages: []messaging.Message{m}, Delivered: func() { delivered.Add(1) }}
	cost := retryPublicationBytes(pub)
	b, w := testRetryBuffer(t, cost, cost)
	require.NoError(t, b.Enqueue(pub))
	pub.Tenant = "other"
	pub.Messages[0].Subject = "changed"
	pub.Messages[0].Key[0] = 'X'
	pub.Messages[0].Value[0] = 'X'
	pub.Messages[0].DedupID = "changed"
	pub.Messages[0].Headers["trace"] = "changed"
	runRetryBuffer(t, b)
	c := nextRetry(t, w)
	tenant, ok := core.TenantFromContext(c.ctx)
	require.True(t, ok)
	assert.Equal(t, "acme", tenant)
	require.Len(t, c.msgs, 1)
	assert.Equal(t, messaging.Message{Subject: "inbound", Key: []byte("dev"), Value: []byte("original"),
		DedupID: "acme-1", Headers: map[string]string{"trace": "original"}}, c.msgs[0])
	assert.Equal(t, cost, b.Snapshot().BacklogBytes)
	c.done(nil)
	require.Eventually(t, func() bool { return delivered.Load() == 1 }, time.Second, time.Millisecond)
}
