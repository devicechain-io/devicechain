// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/base64"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	nats "github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type handoverReader struct{ binds, reads atomic.Int32 }

func (r *handoverReader) BindTerm() error {
	r.binds.Add(1)
	return nil
}
func (*handoverReader) UnbindTerm() error { return nil }
func (r *handoverReader) ReadMessage(context.Context) (messaging.Message, error) {
	r.reads.Add(1)
	return messaging.Message{}, errors.New("unexpected consumption")
}
func (*handoverReader) HandleResponse(error) {}

func TestAnUncleanPredecessorIsWaitedOutBeforeAnyStateIsRead(t *testing.T) {
	testHandover(t, false, false, false)
}

func TestACleanPredecessorNeedsNoHandoverWait(t *testing.T) {
	testHandover(t, true, false, false)
}

// TestCancellationDuringHandoverWithholdsTheLeaseWithoutReadingState: a term cancelled
// while it waits out an unclean predecessor reads nothing, and leaves its entry to
// expire rather than releasing it (see endTerm).
func TestCancellationDuringHandoverWithholdsTheLeaseWithoutReadingState(t *testing.T) {
	testHandover(t, false, true, false)
}

// TestAnOwnerThatExpiredAfterACleanReleaseIsWaitedOut is the race between reading the
// release and acquiring over it. The partition's last state is a clean release when the
// supervisor goes to acquire — but before its write lands, another replica takes the
// partition and its entry EXPIRES under it, the shape a replica partitioned from the
// broker while still processing produces. The acquisition then succeeds on an empty key,
// and the release read before it is stale: that intervening owner never released, and
// may still be writing, so the term must wait it out like any other unclean handover.
func TestAnOwnerThatExpiredAfterACleanReleaseIsWaitedOut(t *testing.T) {
	testHandover(t, true, false, true)
}

// interveningLease lets another replica acquire the partition, never renew it and never
// release it, and lets its entry expire, immediately before the supervisor's first
// acquisition. It embeds the real lease, so every other method — and the acquisition
// itself — is the production one.
type interveningLease struct {
	*messaging.DistributedLease
	t       *testing.T
	store   nats.KeyValue
	once    sync.Once
	expired atomic.Bool
}

// Acquire runs on the supervisor's goroutine, so it reports with Errorf rather than FailNow,
// and a failure leaves expired false, which the test asserts.
func (l *interveningLease) Acquire(p string) (*messaging.Lease, error) {
	l.once.Do(func() {
		if _, err := l.DistributedLease.Acquire(p); err != nil {
			l.t.Errorf("the intervening owner could not take the partition: %v", err)
			return
		}
		key := base64.RawURLEncoding.EncodeToString([]byte(p))
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if _, err := l.store.Get(key); errors.Is(err, nats.ErrKeyNotFound) {
				l.expired.Store(true)
				return
			}
		}
		l.t.Errorf("the intervening owner's entry never expired")
	})
	return l.DistributedLease.Acquire(p)
}

// handoverRig is one replica's DETECT supervisor with spies on everything a term must
// not touch before its handover is over: the snapshot read and the consumer bind.
type handoverRig struct {
	rp      *ResolvedEventsProcessor
	r       *handoverReader
	loads   *atomic.Int32
	loadErr error
}

func newHandoverRig(t *testing.T, lease PartitionLease) *handoverRig {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.DetectSnapshot{}))
	h := &handoverRig{loads: &atomic.Int32{}, loadErr: errors.New("test: snapshot read reached after handover")}
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("handover:load", func(tx *gorm.DB) {
		h.loads.Add(1)
		tx.AddError(h.loadErr)
	}))
	h.rp = newTestProcessor(model.NewSnapshotStore(&rdb.RdbManager{Database: db}), nil, 1)
	ms := &core.Microservice{InstanceId: "handover", FunctionalArea: "event-processing"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	h.rp.metrics = NewDetectMetrics(ms)
	h.rp.Lease, h.rp.Gate = lease, NewTermGate()
	require.NoError(t, h.rp.ExecuteInitialize(context.Background()))
	h.r = &handoverReader{}
	h.rp.ResolvedEventsReader = h.r
	return h
}

// assertUntouched fails if this replica read a snapshot or bound or read a consumer.
func (h *handoverRig) assertUntouched(t *testing.T) {
	t.Helper()
	require.Zero(t, h.loads.Load(), "snapshot read before handover finished")
	require.Zero(t, h.r.binds.Load(), "consumer bound before handover finished")
	require.Zero(t, h.r.reads.Load(), "consumer read before handover finished")
}

// handoverTerm is one beginTermWithWait running on its own goroutine, with the
// handover timer under the test's control.
type handoverTerm struct {
	waitAsked chan time.Duration
	timer     chan time.Time
	done      chan struct{}
	err       error
}

func (h *handoverRig) startTerm(t *testing.T) *handoverTerm {
	t.Helper()
	term := &handoverTerm{waitAsked: make(chan time.Duration, 2), timer: make(chan time.Time), done: make(chan struct{})}
	t.Cleanup(func() {
		h.rp.supCancel()
		select {
		case <-term.done:
		case <-time.After(5 * time.Second):
			t.Error("handover did not unwind after cancellation")
		}
	})
	go func() {
		defer close(term.done)
		_, term.err = h.rp.beginTermWithWait(func(d time.Duration) <-chan time.Time {
			term.waitAsked <- d
			return term.timer
		})
	}()
	return term
}

// awaitWaitAsked requires the term to ask for exactly the handover wait, within
// deadline (which has to outlast any expiry the acquisition is waiting on), and then to
// stay parked on it.
func (h *handoverRig) awaitWaitAsked(t *testing.T, term *handoverTerm, deadline time.Duration) {
	t.Helper()
	select {
	case d := <-term.waitAsked:
		require.Equal(t, termSlack, d)
		require.Equal(t, 20*time.Second, d, "handover safety bound must not shrink")
	case <-term.done:
		t.Fatalf("term ended without asking for the handover wait: %v", term.err)
	case <-time.After(deadline):
		t.Fatal("term never asked for the handover wait")
	}
	h.assertUntouched(t)
	// Asking for a timer is insufficient: the term must remain parked until that timer
	// fires, even though acquisition and the holder watch succeeded.
	select {
	case <-term.done:
		t.Fatal("term did not wait for the handover timer")
	case <-time.After(100 * time.Millisecond):
	}
	h.assertUntouched(t)
}

func (term *handoverTerm) awaitDone(t *testing.T) {
	t.Helper()
	select {
	case <-term.done:
	case <-time.After(5 * time.Second):
		t.Fatal("term did not finish after handover or cancellation")
	}
	select {
	case d := <-term.waitAsked:
		t.Fatalf("unexpected extra handover wait: %v", d)
	default:
	}
}

func testHandover(t *testing.T, clean, cancelDuringWait, intervene bool) {
	t.Helper()
	b := startOutageBroker(t)
	nmgr := b.manager(t)
	// The intervening owner has to EXPIRE inside the test, so its arm runs on a short
	// lease window; the others keep the production one.
	ttl := messaging.DefaultLeaseTTL
	if intervene {
		ttl = 2 * time.Second
	}
	dl, err := nmgr.NewDistributedLease(ttl)
	require.NoError(t, err)

	var lease PartitionLease = dl
	var intervening *interveningLease
	if intervene {
		store, err := nmgr.KeyValueStore(kv.BucketLeases, messaging.LeaseBucketName(nmgr.Microservice.InstanceId), ttl)
		require.NoError(t, err)
		intervening = &interveningLease{DistributedLease: dl, t: t, store: store}
		lease = intervening
	}
	h := newHandoverRig(t, lease)
	rp := h.rp
	if clean {
		prior, err := dl.Acquire(rp.cfg.PartitionId)
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = prior.ReleaseWithin(ctx)
		cancel()
		require.NoError(t, err)
	}
	// What the partition looks like when the supervisor goes to acquire it. In the
	// intervening arm this is a clean release too — the point is that it goes stale.
	require.Equal(t, clean, dl.PriorOwnerReleasedCleanly(rp.cfg.PartitionId))
	expectWait := !clean || intervene

	term := h.startTerm(t)
	if expectWait {
		// The intervening owner's entry has to expire first, which is up to the broker's
		// expiry sweep; the deadline here only has to outlast it.
		h.awaitWaitAsked(t, term, 20*time.Second)
		if intervene {
			// Without this the arm proves nothing: a term that asked for the wait
			// before the intervening owner expired was never offered a stale release.
			require.True(t, intervening.expired.Load(), "the intervening owner did not expire before the acquisition")
		}
		if cancelDuringWait {
			rp.pcancel()
		} else {
			close(term.timer)
		}
	}
	term.awaitDone(t)
	if cancelDuringWait {
		require.ErrorIs(t, term.err, context.Canceled)
		h.assertUntouched(t)
	} else {
		require.ErrorIs(t, term.err, h.loadErr)
		require.ErrorIs(t, term.err, errTermBuildFailed)
		require.EqualValues(t, 1, h.r.binds.Load(), "consumer spy must observe the build")
		require.EqualValues(t, 1, h.loads.Load(), "snapshot spy must observe the build")
	}
	require.ErrorIs(t, rp.pctx().Err(), context.Canceled)
	require.False(t, rp.Gate.Held(), "ended term must close its gate")
	if cancelDuringWait {
		// A term cancelled during its wait for an unclean predecessor still owes that
		// wait, so it must NOT leave a release marker — that would be a clean verdict for
		// its successor about a predecessor nobody waited out. Its entry stays until it
		// expires: the next owner is refused now and pays the wait later
		// (TestATermCancelledDuringItsHandoverWaitPassesTheWaitOn).
		require.False(t, dl.PriorOwnerReleasedCleanly(rp.cfg.PartitionId),
			"a term that had not finished its handover wait released the partition cleanly")
		_, err := dl.Acquire(rp.cfg.PartitionId)
		require.ErrorIs(t, err, messaging.ErrLeaseHeld, "the withheld entry must stand until it expires")
		return
	}
	// A term whose wait completed (or that never owed one) releases. Read the broker's
	// release marker AND reacquire: a local gate alone does not prove the successor can
	// take over.
	require.True(t, dl.PriorOwnerReleasedCleanly(rp.cfg.PartitionId))
	next, err := dl.Acquire(rp.cfg.PartitionId)
	require.NoError(t, err, "handover must release the lease")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, next.ReleaseWithin(ctx))
}

// TestATermCancelledDuringItsHandoverWaitPassesTheWaitOn is three owners in a row. A
// takes the partition and expires without releasing — a replica cut off from the broker
// but possibly still writing. B acquires over that (unclean) and is cancelled while it is
// still waiting A out. C comes next.
//
// B must not hand C a clean handover: B never established that A stopped. Had B released,
// C's acquisition would replace B's marker, read as clean, skip its wait and read state
// inside the very interval B was waiting out. So C must find the partition unclean, wait
// the full handover period, and touch nothing before it ends.
func TestATermCancelledDuringItsHandoverWaitPassesTheWaitOn(t *testing.T) {
	b := startOutageBroker(t)
	nmgr := b.manager(t)
	const ttl = 2 * time.Second
	dl, err := nmgr.NewDistributedLease(ttl)
	require.NoError(t, err)

	ownerB := newHandoverRig(t, dl)
	ownerC := newHandoverRig(t, dl)
	partition := ownerB.rp.cfg.PartitionId
	require.Equal(t, partition, ownerC.rp.cfg.PartitionId)

	// A: acquires, never renews, never releases.
	_, err = dl.Acquire(partition)
	require.NoError(t, err)

	// B: stands by until A's entry expires, then acquires unclean and waits.
	termB := ownerB.startTerm(t)
	ownerB.awaitWaitAsked(t, termB, 30*time.Second)
	ownerB.rp.pcancel()
	termB.awaitDone(t)
	require.ErrorIs(t, termB.err, context.Canceled)
	ownerB.assertUntouched(t)
	require.False(t, ownerB.rp.Gate.Held(), "B's ended term must close its gate")
	require.False(t, dl.PriorOwnerReleasedCleanly(partition),
		"B released although it never finished waiting out A; C would skip its handover wait")

	// C: stands by until B's withheld entry expires, then must wait A out in its turn.
	termC := ownerC.startTerm(t)
	ownerC.awaitWaitAsked(t, termC, 30*time.Second)
	ownerB.assertUntouched(t)

	// Positive control: once C's wait ends, C does build — so "untouched" above was the
	// wait, not a term that could never read anything.
	close(termC.timer)
	termC.awaitDone(t)
	require.ErrorIs(t, termC.err, ownerC.loadErr)
	require.EqualValues(t, 1, ownerC.r.binds.Load(), "consumer spy must observe C's build")
	require.EqualValues(t, 1, ownerC.loads.Load(), "snapshot spy must observe C's build")
	// C's wait completed, so its term released normally.
	require.True(t, dl.PriorOwnerReleasedCleanly(partition), "C finished its wait and must release cleanly")
}
