// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package deadletters

import (
	"context"
	"errors"
	"fmt"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"gorm.io/gorm"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/devicechain-io/dc-microservice/storehold/holdtest"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingAck struct{ acks int }

func (r *recordingAck) Ack() error { r.acks++; return nil }

func testConsumer(t *testing.T, s *Store) *Consumer {
	t.Helper()
	c := &Consumer{
		store: s,
		Metrics: Metrics{
			stored:     prometheus.NewCounter(prometheus.CounterOpts{Name: "stored_total"}),
			unstorable: prometheus.NewCounter(prometheus.CounterOpts{Name: "unstorable_total"}),
			unstored:   prometheus.NewCounter(prometheus.CounterOpts{Name: "unstored_total"}),
		},
	}
	c.procCtx, c.procCancel = context.WithCancel(context.Background())
	t.Cleanup(c.procCancel)
	return c
}

// letterMsg builds a consumed dead letter.
//
// 🔴 numDelivered IS A PARAMETER AND IS USED. The first version of this helper took one
// and then hard-coded 1, which made the at-the-cap branch — the one where a letter is
// LOST — unreachable by any test in this file while the tests naming it passed.
func letterMsg(t *testing.T, subject string, e deadletter.Envelope, numDelivered int,
	ack messaging.Acknowledger) messaging.Message {
	t.Helper()
	b, err := deadletter.Marshal(e)
	require.NoError(t, err)
	return messaging.NewConsumedMessage(subject, b, numDelivered, nil, ack)
}

func counterOf(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, c.Write(&m))
	return m.GetCounter().GetValue()
}

func TestALetterIsStoredUnderTheTenantFromItsSubject(t *testing.T) {
	s := testStore(t)
	c := testConsumer(t, s)
	ack := &recordingAck{}
	e := envelope(deadletter.KindNotification, "alarm-1", time.Now().UTC())

	msg := letterMsg(t, "inst.acme.dead-letters", e, 0, ack)
	c.handle(msg)

	page, err := s.List(context.Background(), SearchCriteria{
		Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10}})
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
	assert.Equal(t, "acme", page.Results[0].TenantId,
		"the tenant comes from the subject, which is the only field a producer cannot forge")
	assert.Equal(t, "alarm-1", page.Results[0].Reference)
	assert.Equal(t, 1, ack.acks)
	assert.Equal(t, float64(1), counterOf(t, c.stored))
}

// 🔴 A MESSAGE THAT CAN NEVER BE MADE SENSE OF IS ACKED, NOT RETRIED. No redelivery gives a
// subject a tenant it never had or makes a body parse, so leaving it unacked would park
// the whole store's consumer behind something that will never move.
func TestAnUnintelligibleLetterIsAckedAndCounted(t *testing.T) {
	for name, msg := range map[string]messaging.Message{
		"no tenant in subject": messaging.NewConsumedMessage("dead-letters", []byte(`{}`), 1, nil, nil),
		"not an envelope": messaging.NewConsumedMessage("inst.acme.dead-letters",
			[]byte("not json"), 1, nil, nil),
	} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t)
			c := testConsumer(t, s)
			ack := &recordingAck{}
			m := msg
			m = messaging.NewConsumedMessage(m.Subject, m.Value, 1, nil, ack)

			c.handle(m)

			assert.Equal(t, 1, ack.acks, "an unintelligible letter must be acked, not parked")
			assert.Equal(t, float64(1), counterOf(t, c.unstorable))
			assert.Equal(t, float64(0), counterOf(t, c.stored))
		})
	}
}

// 🔴 BELOW THE CAP A LETTER THAT COULD NOT BE STORED IS LEFT UNACKED, which buys the next
// delivery attempt. Acking here would throw away an attempt that is still available.
func TestALetterThatCannotBeStoredIsLeftUnackedBelowTheCap(t *testing.T) {
	s := testStore(t)
	// Drop the table out from under it: the store then fails the way a database that is
	// away fails, which is the case this disposition exists for.
	require.NoError(t, s.db(context.Background()).Migrator().DropTable(&DeadLetter{}))
	c := testConsumer(t, s)
	ack := &recordingAck{}

	c.handle(letterMsg(t, "inst.acme.dead-letters",
		envelope(deadletter.KindNotification, "a", time.Now().UTC()), 1, ack))

	assert.Equal(t, 0, ack.acks,
		"a letter that could not be stored was acked, throwing away an attempt it still had")
	assert.Equal(t, float64(0), counterOf(t, c.stored))
	assert.Equal(t, float64(0), counterOf(t, c.unstored))
	assert.Equal(t, float64(0), counterOf(t, c.unstorable),
		"a storage failure is not the same as an unintelligible message and must not be counted as one")
}

// 🔴 AT THE CAP IT IS A LOSS, AND MUST BE COUNTED AS ONE. Every reader gets MaxDeliver =
// 5 — it is pinned in the shared consumer config and is not a per-reader option — so after
// the fifth attempt no redelivery follows. Leaving it unacked there would not buy another
// attempt; it would leave the message dangling while the failure it recorded quietly
// stopped being recorded anywhere.
func TestALetterThatCannotBeStoredAtTheCapIsCountedAsLost(t *testing.T) {
	s := testStore(t)
	require.NoError(t, s.db(context.Background()).Migrator().DropTable(&DeadLetter{}))
	c := testConsumer(t, s)
	ack := &recordingAck{}

	c.handle(letterMsg(t, "inst.acme.dead-letters",
		envelope(deadletter.KindNotification, "a", time.Now().UTC()), messaging.MaxDeliver, ack))

	assert.Equal(t, float64(1), counterOf(t, c.unstored),
		"a letter lost on its final attempt was not counted; nothing records that failure now")
	assert.Equal(t, 1, ack.acks, "no redelivery follows, so the message must not be left dangling")
	assert.Equal(t, float64(0), counterOf(t, c.unstorable),
		"a store outage is not a malformed message")
}

// The counterweight for the test above: a storable letter IS acked. Without it a consumer
// that never acked anything would satisfy the assertion there.
func TestAStorableLetterIsAcked(t *testing.T) {
	s := testStore(t)
	c := testConsumer(t, s)
	ack := &recordingAck{}
	c.handle(letterMsg(t, "inst.acme.dead-letters",
		envelope(deadletter.KindNotification, "a", time.Now().UTC()), 1, ack))
	assert.Equal(t, 1, ack.acks)
}

// 🔴 A REBUILT BROKER RESTARTS ITS SEQUENCES AT 1, and keying dedup on the sequence alone
// would collide every new letter with an old row — discarding it, acking it, and counting
// it as stored. This is the restore-drill scenario, and silence there reads exactly like
// success on the one table whose job is to not lose things.
func TestALetterFromARebuiltStreamIsNotMistakenForADuplicate(t *testing.T) {
	s := testStore(t)
	c := testConsumer(t, s)
	e := envelope(deadletter.KindNotification, "before", time.Now().UTC())

	before := messaging.NewConsumedMessage("inst.acme.dead-letters", mustMarshal(t, e), 1,
		nil, &recordingAck{})
	c.handle(atStreamPosition(before, 1, appendAt(1)))

	// The broker is rebuilt: a NEW message arrives on sequence 1 again, with the broker's
	// own write time necessarily later.
	after := envelope(deadletter.KindNotification, "after", time.Now().UTC())
	c.handle(atStreamPosition(messaging.NewConsumedMessage("inst.acme.dead-letters",
		mustMarshal(t, after), 1, nil, &recordingAck{}), 1, appendAt(1).Add(time.Hour)))

	page, err := s.List(context.Background(), SearchCriteria{
		Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10}})
	require.NoError(t, err)
	require.Len(t, page.Results, 2,
		"a letter from a rebuilt stream was discarded as a duplicate of an older one")

	// 🔑 THE COUNTERWEIGHT: the SAME position redelivered is still deduplicated. Without
	// it, a key that separated everything would satisfy the assertion above.
	c.handle(atStreamPosition(messaging.NewConsumedMessage("inst.acme.dead-letters",
		mustMarshal(t, e), 2, nil, &recordingAck{}), 1, appendAt(1)))
	page, err = s.List(context.Background(), SearchCriteria{
		Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10}})
	require.NoError(t, err)
	assert.Len(t, page.Results, 2, "a redelivery of the same position stored a second copy")
}

func mustMarshal(t *testing.T, e deadletter.Envelope) []byte {
	t.Helper()
	b, err := deadletter.Marshal(e)
	require.NoError(t, err)
	return b
}

// atStreamPosition sets the two broker-assigned fields NewConsumedMessage does not take.
//
// 🔴 NewConsumedMessage's THIRD ARGUMENT IS numDelivered, NOT THE SEQUENCE, and conflating
// them left every message in this file at StreamSeq 0 — which made the dedup key
// effectively the append time alone and quietly hid what the key was really doing.
func atStreamPosition(m messaging.Message, seq uint64, at time.Time) messaging.Message {
	m.StreamSeq = seq
	m.AppendTime = at
	return m
}

func TestTheSweeperPrunesOnItsWindow(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	require.NoError(t, s.Record(ctx, "acme", 1, appendAt(1), envelope(deadletter.KindNotification, "old", now.Add(-40*24*time.Hour))))
	require.NoError(t, s.Record(ctx, "acme", 2, appendAt(2), envelope(deadletter.KindNotification, "new", now)))

	sw := &Sweeper{store: s, retention: 30 * 24 * time.Hour}
	sw.RunOnce(ctx)

	page, err := s.List(ctx, SearchCriteria{Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10}})
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
	assert.Equal(t, "new", page.Results[0].Reference)
}

// A sweep that cannot run must not take the loop down with it — the next tick tries again.
func TestASweepThatFailsDoesNotPanic(t *testing.T) {
	s := testStore(t)
	require.NoError(t, s.db(context.Background()).Migrator().DropTable(&DeadLetter{}))
	sw := &Sweeper{store: s, retention: time.Hour}
	assert.NotPanics(t, func() { sw.RunOnce(context.Background()) })
	_ = errors.New("")
}

func TestDeliveryCapDispositionEffects(t *testing.T) {
	for _, tc := range []struct {
		name            string
		err             error
		delivered, acks int
		exhausted       bool
	}{
		{"exhausted", errors.New("db down"), messaging.MaxDeliver, 1, true},
		{"erased final", fmt.Errorf("write: %w", rdb.ErrTenantPurged), messaging.MaxDeliver, 1, false},
		{"erased early", rdb.ErrTenantPurged, 1, 1, false},
		{"hold released", fmt.Errorf("write: %w", messaging.ErrHoldReleased), messaging.MaxDeliver, 0, false},
		{"retry", errors.New("db down"), messaging.MaxDeliver - 1, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := logSink.Capture(t)
			s := testStore(t)
			require.NoError(t, s.db(context.Background()).Callback().Create().Before("gorm:create").Register("test:storage_error", func(db *gorm.DB) { db.AddError(tc.err) }))
			c := testConsumer(t, s)
			ack := &recordingAck{}
			c.handle(letterMsg(t, "inst.acme.dead-letters", envelope(deadletter.KindNotification, "a", time.Now().UTC()), tc.delivered, ack))
			assert.Equal(t, tc.acks, ack.acks)
			wantLoss := float64(0)
			if tc.exhausted {
				wantLoss = 1
			}
			assert.Equal(t, wantLoss, counterOf(t, c.unstored))
			assert.Zero(t, counterOf(t, c.stored))
			assert.Zero(t, counterOf(t, c.unstorable))
			if got := strings.Contains(logs.String(), "LOST a dead letter: every delivery attempt failed to store it, and the failure it recorded is now recorded nowhere."); got != tc.exhausted {
				t.Errorf("exhausted log = %v; logs: %s", got, logs.String())
			}
			if tc.err == rdb.ErrTenantPurged || strings.HasPrefix(tc.name, "erased") {
				if !strings.Contains(logs.String(), `"level":"debug"`) || !strings.Contains(logs.String(), "Dropping message for an erased tenant") {
					t.Errorf("missing erased debug log: %s", logs.String())
				}
			}
		})
	}
}

var logSink *dctest.LogSink

func TestMain(m *testing.M) {
	logSink = dctest.InstallLogSink()
	os.Exit(m.Run())
}

// 🔴 A STORE OUTAGE IS HELD, NOT COUNTED AS A LOSS. The letter is on its FINAL delivery and
// the database refuses writes: with the hold it stays unacked and nothing is counted lost, and
// once the store answers it is stored and acked exactly once. Without the hold the same
// delivery is the loss counted above.
func TestALetterOnItsFinalDeliveryIsHeldThroughAStoreOutage(t *testing.T) {
	c := testConsumer(t, testStore(t))
	store := &holdtest.Store{}
	store.Down.Store(true)
	c.Hold = &storehold.Holder{Name: "dead-letters", Probe: store.Probe, Held: &holdtest.Gauge{}, Tune: holdtest.FastTuning()}
	var writes atomic.Int32
	c.record = func(context.Context, string, uint64, time.Time, deadletter.Envelope) error {
		writes.Add(1)
		if store.Down.Load() {
			return holdtest.DiskFull
		}
		return nil
	}
	ack := &holdtest.Ack{}
	b, err := deadletter.Marshal(envelope(deadletter.KindNotification, "a", time.Now().UTC()))
	require.NoError(t, err)
	msg := messaging.NewConsumedMessage("inst.acme.dead-letters", b, messaging.MaxDeliver, nil, ack)

	done := make(chan struct{})
	go func() { c.handle(msg); close(done) }()
	require.Eventually(t, func() bool { return writes.Load() >= 1 }, 5*time.Second, 5*time.Millisecond)
	time.Sleep(50 * time.Millisecond) // sleep-ok: nothing may happen in this window
	assert.EqualValues(t, 0, ack.Acked.Load(), "a letter was acked while the store refused it")
	assert.Equal(t, float64(0), counterOf(t, c.unstored), "an outage was counted as a lost letter")

	store.Down.Store(false)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the held letter was not released once the store answered")
	}
	assert.EqualValues(t, 1, ack.Acked.Load())
	assert.Equal(t, float64(1), counterOf(t, c.stored))
	assert.Equal(t, float64(0), counterOf(t, c.unstored))
}
