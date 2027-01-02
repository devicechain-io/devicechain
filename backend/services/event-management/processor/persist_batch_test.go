// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	emconfig "github.com/devicechain-io/dc-event-management/config"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Batched persistence, by VALUE: how many transactions a set of messages takes, which
// messages were acknowledged and when, what each table holds, and what was reported. Most
// of these drive a worker SYNCHRONOUSLY over a channel that is filled and closed before
// Process runs, so what forms a batch is decided by MaxBatch alone and nothing races.

var batchT0 = time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)

// failure is one event the worker reported on the failed-events path.
type failure struct {
	tenant string
	reason uint
	device string
}

// batchRig is one worker over the fenced sqlite database, with everything it reports
// recorded.
type batchRig struct {
	ep      *EventPersistenceWorker
	api     *txApi
	db      *gorm.DB
	counter *rdbtest.StatementCounter
	acks    *ackLog
	reg     *prometheus.Registry
	lookup  tenantLifecycleLookup
	// stop is the processor stopping: it closes Halt, once.
	stop func()

	mu       sync.Mutex
	failures []failure
	invalid  int
}

func newBatchRig(t *testing.T, maxBatch int) *batchRig {
	t.Helper()
	ep, db, counter := newFencedPersistenceWorker(t)
	api := newTxApi(ep)
	r := &batchRig{ep: ep, api: api, db: db, counter: counter, acks: &ackLog{api: api}, reg: prometheus.NewRegistry(),
		lookup: func(context.Context, string) error { return governance.ErrNoTenantIncarnation }}
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "event-management"}
	ms.UseMetricsRegistry(r.reg)
	ep.Api = api
	ep.MaxBatch = maxBatch
	// The fence holder's goroutines stop with the test.
	halt := make(chan struct{})
	ep.Halt = halt
	var once sync.Once
	r.stop = func() { once.Do(func() { close(halt) }) }
	t.Cleanup(func() {
		r.stop()
		if ep.fence != nil {
			ep.fence.goroutines.Wait() // the holder reads global tuning that other tests reset
		}
	})
	// Every test through the rig collects under a Collector, as the processor's writers do.
	ep.collector = &messaging.Collector{}
	ep.metrics = NewPersistMetrics(ms)
	ep.Invalid = func(_ error, _ messaging.Message, complete func(error)) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.invalid++
		complete(nil)
	}
	ep.Failed = func(tenant string, reason uint, ev resolvedevent.ResolvedEvent, _ error, _, _ string, complete func(error)) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.failures = append(r.failures, failure{tenant: tenant, reason: reason, device: ev.SourceDeviceToken})
		complete(nil)
	}
	return r
}

// run hands msgs to the worker and returns once it has persisted every one of them.
func (r *batchRig) run(msgs []messaging.Message) {
	ch := make(chan messaging.Message, len(msgs))
	for _, m := range msgs {
		ch <- m
	}
	close(ch)
	r.ep.Unpersisted = ch
	r.ep.Process(context.WithValue(context.Background(), persistenceTenantLookupKey{}, r.lookup))
}

func (r *batchRig) reported() []failure {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]failure(nil), r.failures...)
}

// metric reads a counter's value, or a histogram's observation count, by full name and
// label (label "" for none).
func (r *batchRig) metric(t *testing.T, name, label, value string) float64 {
	t.Helper()
	families, err := r.reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.GetMetric() {
			match := label == ""
			for _, lp := range m.GetLabel() {
				if lp.GetName() == label && lp.GetValue() == value {
					match = true
				}
			}
			if !match {
				continue
			}
			switch {
			case m.GetCounter() != nil:
				return m.GetCounter().GetValue()
			case m.GetHistogram() != nil:
				return float64(m.GetHistogram().GetSampleCount())
			}
		}
	}
	return 0
}

// histogramSum is the sum of a histogram's observations.
func (r *batchRig) histogramSum(t *testing.T, name string) float64 {
	t.Helper()
	families, err := r.reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	for _, f := range families {
		if f.GetName() == name && len(f.GetMetric()) == 1 {
			return f.GetMetric()[0].GetHistogram().GetSampleSum()
		}
	}
	return 0
}

const (
	metricFallbacks = "devicechain_eventmanagement_persist_batch_fallbacks_total"
	metricBatchSize = "devicechain_eventmanagement_persist_batch_size"
	metricMessages  = "devicechain_eventmanagement_persist_messages_total"
)

// messages builds n measurement messages for tenant, message i from device dev-i.
func (r *batchRig) messages(t *testing.T, n int, tenant string, withAltId bool) []messaging.Message {
	t.Helper()
	out := make([]messaging.Message, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, consumed(t, r.acks, i, tenant, 1, batchEvent(i, withAltId, batchT0)))
	}
	return out
}

// poisoned is message i with a measurement value no column can hold.
func poisoned(t *testing.T, log *ackLog, i int, tenant string) messaging.Message {
	t.Helper()
	ev := batchEvent(i, true, batchT0)
	ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Value = "not-a-number"
	return consumed(t, log, i, tenant, 1, ev)
}

// eventsFor counts the events rows whose device is dev.
func eventsFor(t *testing.T, db *gorm.DB, dev string) (events, measurements int64) {
	t.Helper()
	if err := sysDB(db).Model(&model.Event{}).Where("device_token = ?", dev).Count(&events).Error; err != nil {
		t.Fatalf("count events: %v", err)
	}
	if err := sysDB(db).Model(&model.MeasurementEvent{}).Where("device_token = ?", dev).Count(&measurements).Error; err != nil {
		t.Fatalf("count measurements: %v", err)
	}
	return events, measurements
}

func tenantEvents(t *testing.T, db *gorm.DB, tenant string) int64 {
	t.Helper()
	var n int64
	if err := sysDB(db).Model(&model.Event{}).Where("tenant_id = ?", tenant).Count(&n).Error; err != nil {
		t.Fatalf("count tenant events: %v", err)
	}
	return n
}

// A batch is bounded by MaxBatch: 100 messages at 32 are four transactions (32+32+32+4),
// and every message is stored and acknowledged once.
func TestABatchHoldsAtMostMaxBatchMessages(t *testing.T) {
	r := newBatchRig(t, 32)
	r.run(r.messages(t, 100, fenceCostTenant, true))

	if got := r.api.txs.Load(); got != 4 {
		t.Errorf("100 messages at a batch of 32 took %d transactions; want 4", got)
	}
	if e, m, a := rowCounts(t, r.db); e != 100 || m != 300 || a != 100 {
		t.Errorf("stored %d/%d/%d rows; want 100/300/100", e, m, a)
	}
	acked := r.acks.acked()
	if len(acked) != 100 {
		t.Errorf("%d messages acknowledged; want 100", len(acked))
	}
	for i, n := range acked {
		if n != 1 {
			t.Errorf("message %d acknowledged %d times; want 1", i, n)
		}
	}
	if got, sum := r.metric(t, metricBatchSize, "", ""), r.histogramSum(t, metricBatchSize); got != 4 || sum != 100 {
		t.Errorf("batch-size histogram holds %v observations summing to %v; want 4 summing to 100", got, sum)
	}
	// Each message carries three measurement entries, so 100 messages are 300 rows, in the
	// same four transactions, each of which was timed.
	if got := r.metric(t, "devicechain_eventmanagement_persist_rows_total", "", ""); got != 300 {
		t.Errorf("persist_rows_total = %v; want 300", got)
	}
	if got, sum := r.metric(t, "devicechain_eventmanagement_persist_batch_rows", "", ""), r.histogramSum(t, "devicechain_eventmanagement_persist_batch_rows"); got != 4 || sum != 300 {
		t.Errorf("batch-rows histogram holds %v observations summing to %v; want 4 summing to 300", got, sum)
	}
	if got := r.metric(t, "devicechain_eventmanagement_persist_commit_duration_seconds", "", ""); got != 4 {
		t.Errorf("commit-duration histogram holds %v observations; want 4", got)
	}
}

// The default batch is taken whole: 128 messages at the default maxBatch are exactly two
// transactions of 64 each. This pins the default as BEHAVIOUR, not just as a setting: a cap
// anywhere on the path from the setting to CollectBatch (at 32, say) would still read 64
// from the config and store every message, and only the transaction count shows it.
func TestADefaultBatchCommitsMaxBatchMessagesInOneTransaction(t *testing.T) {
	b := emconfig.DefaultPersistenceMaxBatch
	r := newBatchRig(t, b)
	r.run(r.messages(t, 2*b, fenceCostTenant, true))

	if got := r.api.txs.Load(); got != 2 {
		t.Errorf("%d messages at the default batch of %d took %d transactions; want 2", 2*b, b, got)
	}
	if got := r.api.committed.Load(); got != 2 {
		t.Errorf("%d transactions committed; want 2", got)
	}
	if e := tenantEvents(t, r.db, fenceCostTenant); e != int64(2*b) {
		t.Errorf("stored %d events; want %d", e, 2*b)
	}
	if got := len(r.acks.acked()); got != 2*b {
		t.Errorf("%d messages acknowledged; want %d", got, 2*b)
	}
	// Two observations summing to 2b, neither above b (the transaction count), so each is b.
	if got, sum := r.metric(t, metricBatchSize, "", ""), r.histogramSum(t, metricBatchSize); got != 2 || sum != float64(2*b) {
		t.Errorf("batch-size histogram holds %v observations summing to %v; want 2 summing to %d", got, sum, 2*b)
	}
}

// Every acknowledgement is sent after the transaction holding the message committed.
func TestABatchIsAcknowledgedOnlyAfterItCommits(t *testing.T) {
	r := newBatchRig(t, 8)
	r.run(r.messages(t, 8, fenceCostTenant, true))

	if got := r.api.txs.Load(); got != 1 {
		t.Fatalf("8 messages at a batch of 8 took %d transactions; want 1", got)
	}
	acks := r.acks.snapshot()
	if len(acks) != 8 {
		t.Fatalf("%d acks; want 8", len(acks))
	}
	for _, a := range acks {
		if a.committed != 1 {
			t.Errorf("message %d was acknowledged when %d transactions had committed; want 1 (after the commit)",
				a.idx, a.committed)
		}
	}
}

// A message whose value cannot be stored is reported and acknowledged exactly as it was
// before batching; the seven around it are stored and acknowledged, committed together
// without it. The clean row is the negative control: with nothing refused there is one
// transaction and no fallback.
func TestARefusedMessageDoesNotFailItsBatchMates(t *testing.T) {
	for _, tc := range []struct {
		name   string
		poison bool
	}{{"one message is refused", true}, {"control: nothing is refused", false}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newBatchRig(t, 8)
			msgs := r.messages(t, 8, fenceCostTenant, true)
			if tc.poison {
				msgs[3] = poisoned(t, r.acks, 3, fenceCostTenant)
			}
			r.run(msgs)

			wantTxs, wantFallbacks, wantEvents := int64(1), 0.0, int64(8)
			if tc.poison {
				// The batch that failed, the refused message on its own, the other seven.
				wantTxs, wantFallbacks, wantEvents = 3, 1, 7
			}
			if got := r.api.txs.Load(); got != wantTxs {
				t.Errorf("took %d transactions; want %d", got, wantTxs)
			}
			if got := r.metric(t, metricFallbacks, "", ""); got != wantFallbacks {
				t.Errorf("fallbacks = %v; want %v", got, wantFallbacks)
			}
			if e, _, _ := rowCounts(t, r.db); e != wantEvents {
				t.Errorf("stored %d events; want %d", e, wantEvents)
			}
			if got := len(r.acks.acked()); got != 8 {
				t.Errorf("%d messages acknowledged; want all 8", got)
			}
			var want []failure
			if tc.poison {
				want = []failure{{tenant: fenceCostTenant, reason: uint(resolvedevent.FailureReason_Invalid), device: "dev-3"}}
			}
			if got := r.reported(); len(got) != len(want) || (len(want) == 1 && got[0] != want[0]) {
				t.Errorf("reported %+v; want %+v", got, want)
			}
			if tc.poison {
				if e, m := eventsFor(t, r.db, "dev-3"); e != 0 || m != 0 {
					t.Errorf("the refused message left %d/%d event/measurement rows; want none", e, m)
				}
			}
		})
	}
}

// A message refused AFTER some of its own rows were written — its anchors, after its event
// and measurements — leaves none of them behind, and the messages before it in the batch
// are stored, not just acknowledged.
func TestAMessageRefusedPartWayLeavesNoRowsAndItsBatchMatesAreStored(t *testing.T) {
	r := newBatchRig(t, 8)
	r.api.failAnchorsFor = "dev-3"
	r.run(r.messages(t, 8, fenceCostTenant, true))

	if e, m := eventsFor(t, r.db, "dev-3"); e != 0 || m != 0 {
		t.Errorf("the refused message left %d/%d event/measurement rows; want none", e, m)
	}
	for _, dev := range []string{"dev-0", "dev-1", "dev-2", "dev-4", "dev-7"} {
		if e, m := eventsFor(t, r.db, dev); e != 1 || m != 3 {
			t.Errorf("%s has %d/%d event/measurement rows; want 1/3", dev, e, m)
		}
	}
	if got := r.reported(); len(got) != 1 || got[0].device != "dev-3" ||
		got[0].reason != uint(resolvedevent.FailureReason_Invalid) {
		t.Errorf("reported %+v; want dev-3 as invalid", got)
	}
	if got := len(r.acks.acked()); got != 8 {
		t.Errorf("%d messages acknowledged; want 8", got)
	}
}

// A steady stream of refused messages does not push every message back to a transaction of
// its own: each refusal costs its batch one failed transaction and one transaction for the
// refused message, and the rest still commit together. 64 messages, every eighth refused,
// in batches of 32: 2 x (4 failed + 4 alone + 1) = 18. Falling back to one transaction per
// message would take 2 x (1 + 32) = 66.
func TestAStreamOfRefusedMessagesStillCommitsInBatches(t *testing.T) {
	r := newBatchRig(t, 32)
	msgs := r.messages(t, 64, fenceCostTenant, true)
	for i := 7; i < 64; i += 8 {
		msgs[i] = poisoned(t, r.acks, i, fenceCostTenant)
	}
	r.run(msgs)

	if got := r.api.txs.Load(); got != 18 {
		t.Errorf("took %d transactions; want 18", got)
	}
	if e, _, _ := rowCounts(t, r.db); e != 56 {
		t.Errorf("stored %d events; want 56", e)
	}
	if got := len(r.reported()); got != 8 {
		t.Errorf("reported %d failures; want 8", got)
	}
	if got := len(r.acks.acked()); got != 64 {
		t.Errorf("%d messages acknowledged; want 64", got)
	}
}

// The erasure fence still refuses a purged tenant's messages inside a batch that carries
// other tenants' messages, and their batch-mates are stored. The purged tenant's messages
// leave no rows and are settled on whatever delivery they are on — the first as much as the
// last, because the fence refuses that tenant on every delivery — and NOTHING about them is
// reported: a failed-events copy of an erased tenant's event would be a new record of the
// data being erased. The lifted-fence row is the negative control: the same batch commits
// whole, so the refusals above came from the fence.
func TestAFencedTenantInABatchIsRefusedAndItsBatchMatesAreStored(t *testing.T) {
	for _, tc := range []struct {
		name      string
		fenced    bool
		delivered int
	}{
		{"fenced, first delivery", true, 1},
		{"fenced, last delivery", true, messaging.MaxDeliver},
		{"control: fence lifted", false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newBatchRig(t, 8)
			plantFence(t, r.db, "gone")
			if !tc.fenced {
				liftFence(t, r.db, "gone")
			}
			var msgs []messaging.Message
			for i := 0; i < 8; i++ {
				tenant := fenceCostTenant
				if i%2 == 1 {
					tenant = "gone"
				}
				delivered := 1
				if tenant == "gone" {
					delivered = tc.delivered
				}
				msgs = append(msgs, consumed(t, r.acks, i, tenant, delivered, batchEvent(i, true, batchT0)))
			}
			r.run(msgs)

			acked := r.acks.acked()
			if !tc.fenced {
				if got := r.api.txs.Load(); got != 1 || len(acked) != 8 || tenantEvents(t, r.db, "gone") != 4 {
					t.Errorf("with the fence lifted: %d transactions, %d acked, %d rows for the tenant; want 1, 8, 4",
						got, len(acked), tenantEvents(t, r.db, "gone"))
				}
				if got := r.metric(t, metricFallbacks, "", ""); got != 0 {
					t.Errorf("fallbacks = %v; want 0", got)
				}
				return
			}
			if got := tenantEvents(t, r.db, fenceCostTenant); got != 4 {
				t.Errorf("stored %d events for the live tenant; want 4", got)
			}
			if got := tenantEvents(t, r.db, "gone"); got != 0 {
				t.Errorf("stored %d events for the purged tenant; want none", got)
			}
			// One failed batch, which settles every message of the purged tenant at once with
			// its refusal, and the live four together. Writing each purged message again on
			// its own would take 1 + 4 + 1 = 6; setting them aside one failed batch at a time,
			// 4 + 4 + 1 = 9.
			if got := r.api.txs.Load(); got != 2 {
				t.Errorf("took %d transactions; want 2", got)
			}
			if got := r.metric(t, metricFallbacks, "", ""); got != 1 {
				t.Errorf("fallbacks = %v; want 1", got)
			}
			if got := r.reported(); len(got) != 0 {
				t.Errorf("reported %+v on the failed-events path; want nothing about an erased tenant", got)
			}
			for i := 0; i < 8; i++ {
				if acked[i] != 1 {
					t.Errorf("message %d acknowledged %d times; want 1 (live: stored; purged: settled)", i, acked[i])
				}
			}
			if got := r.metric(t, metricMessages, "result", core.ResultErased); got != 4 {
				t.Errorf("recorded %v erased; want the purged tenant's 4", got)
			}
			for _, result := range []string{core.ResultRetry, core.ResultFailed} {
				if got := r.metric(t, metricMessages, "result", result); got != 0 {
					t.Errorf("recorded %v %s; want 0", got, result)
				}
			}
		})
	}
}

func TestFenceRefusalChecksLifecycleAfterRollback(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		hold bool
	}{
		{"active", nil, true},
		{"purging", fmt.Errorf("purging: %w", governance.ErrNoTenantIncarnation), false},
		{"absent", governance.ErrNoTenantIncarnation, false},
		{"unknown lifecycle", errors.Join(governance.ErrUnrecognizedTenantLifecycle, governance.ErrNoTenantIncarnation), true},
		{"timeout", context.DeadlineExceeded, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newBatchRig(t, 4)
			plantFence(t, r.db, "fenced")
			sqlDB, err := r.db.DB()
			require.NoError(t, err)
			var lookedUp []string
			lookup := tenantLifecycleLookup(func(ctx context.Context, tenant string) error {
				lookedUp = append(lookedUp, tenant)
				require.Zero(t, sqlDB.Stats().InUse, "the refused write must have rolled back")
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				require.LessOrEqual(t, time.Until(deadline), fenceLifecycleTimeout)
				if errors.Is(tc.err, context.DeadlineExceeded) {
					<-ctx.Done()
					return ctx.Err()
				}
				return tc.err
			})
			ctx := context.WithValue(t.Context(), persistenceTenantLookupKey{}, lookup)
			var batch []pendingEvent
			for i, tenant := range []string{"fenced", fenceCostTenant, "fenced"} {
				msg := consumed(t, r.acks, i, tenant, messaging.MaxDeliver, batchEvent(i, true, batchT0))
				batch = r.ep.admitInto(ctx, batch, msg, r.ep.metrics.start())
			}
			r.ep.persistBatch(ctx, batch)
			require.Equal(t, []string{"fenced"}, lookedUp, "one lookup for both fenced events and none for the healthy tenant")
			require.EqualValues(t, 1, tenantEvents(t, r.db, fenceCostTenant))
			require.Zero(t, tenantEvents(t, r.db, "fenced"))
			require.Empty(t, r.reported())
			if tc.hold {
				r.ep.fence.mu.Lock()
				require.Len(t, r.ep.fence.held, 2)
				r.ep.fence.mu.Unlock()
				require.Equal(t, map[int]int{1: 1}, r.acks.acked())
				require.Zero(t, r.metric(t, metricMessages, "result", core.ResultErased))
			} else {
				require.Nil(t, r.ep.fence)
				require.Equal(t, map[int]int{0: 1, 1: 1, 2: 1}, r.acks.acked())
				require.EqualValues(t, 2, r.metric(t, metricMessages, "result", core.ResultErased))
			}
		})
	}
}

// The counterweight to the test above: an UNREADABLE fence is a database that could not
// answer, not a refusal, so nothing is settled — every message is left for redelivery,
// nothing is stored, and nothing is reported. Were the fence-read error taken for the
// refusal, a broken fence table would silently discard every tenant's events.
func TestAnUnreadableFenceInABatchSettlesNothing(t *testing.T) {
	r := newBatchRig(t, 8)
	if err := r.db.Migrator().DropTable(&rdb.PurgedTenant{}); err != nil {
		t.Fatalf("drop the fence table: %v", err)
	}
	r.run(r.messages(t, 8, fenceCostTenant, true))

	if got := tenantEvents(t, r.db, fenceCostTenant); got != 0 {
		t.Errorf("stored %d events over an unreadable fence; want none", got)
	}
	if got := len(r.acks.acked()); got != 0 {
		t.Errorf("%d messages acknowledged over an unreadable fence; want none", got)
	}
	if got := r.metric(t, metricMessages, "result", core.ResultRetry); got != 8 {
		t.Errorf("recorded %v retries; want 8", got)
	}
	if got := r.metric(t, metricMessages, "result", core.ResultErased); got != 0 {
		t.Errorf("recorded %v erased over an unreadable fence; want 0", got)
	}
	if got := r.reported(); len(got) != 0 {
		t.Errorf("reported %+v on a first delivery; want nothing", got)
	}
}

// A purged tenant still sending costs its batch-mates one transaction, not their batching:
// 31 live messages and 1 refused take 2 transactions — the refused batch, then the 31 — not
// 33, and the refused message is settled without a transaction of its own.
func TestASinglePurgedTenantMessageCostsItsBatchTwoTransactions(t *testing.T) {
	r := newBatchRig(t, 32)
	plantFence(t, r.db, "gone")
	msgs := r.messages(t, 32, fenceCostTenant, true)
	msgs[10] = consumed(t, r.acks, 10, "gone", 1, batchEvent(10, true, batchT0))
	r.run(msgs)

	if got := r.api.txs.Load(); got != 2 {
		t.Errorf("took %d transactions; want 2", got)
	}
	if got := tenantEvents(t, r.db, fenceCostTenant); got != 31 {
		t.Errorf("stored %d live events; want 31", got)
	}
	if got := len(r.acks.acked()); got != 32 {
		t.Errorf("%d acknowledged; want all 32: the 31 live messages stored, the purged one settled", got)
	}
}

// A purged tenant sending half of every batch costs each batch one failed transaction, not
// one per purged message: 16 of 32 messages from it take 2 transactions, the refused batch
// and the live 16, because the refusal settles all 16 at once. Writing each again on its own
// would take 1 + 16 + 1 = 18; setting them aside one failed batch at a time 16 + 16 + 1 = 33,
// rolling back about 16 x 16 / 2 live writes on the way.
func TestAPurgedTenantIsSetAsideFromItsBatchAllAtOnce(t *testing.T) {
	r := newBatchRig(t, 32)
	plantFence(t, r.db, "gone")
	var msgs []messaging.Message
	for i := 0; i < 32; i++ {
		tenant := fenceCostTenant
		if i%2 == 1 {
			tenant = "gone"
		}
		msgs = append(msgs, consumed(t, r.acks, i, tenant, 1, batchEvent(i, true, batchT0)))
	}
	r.run(msgs)

	if got := r.api.txs.Load(); got != 2 {
		t.Errorf("took %d transactions; want 2", got)
	}
	if got := r.metric(t, metricFallbacks, "", ""); got != 1 {
		t.Errorf("fallbacks = %v; want 1", got)
	}
	if got := tenantEvents(t, r.db, fenceCostTenant); got != 16 {
		t.Errorf("stored %d live events; want 16", got)
	}
	if got := tenantEvents(t, r.db, "gone"); got != 0 {
		t.Errorf("stored %d events for the purged tenant; want none", got)
	}
	if got := r.metric(t, metricMessages, "result", core.ResultErased); got != 16 {
		t.Errorf("recorded %v erased; want the purged tenant's 16", got)
	}
	acked := r.acks.acked()
	for i := 0; i < 32; i++ {
		if acked[i] != 1 {
			t.Errorf("message %d acknowledged %d times; want 1", i, acked[i])
		}
	}
}

// A connection that fails at one message's statement blames no message: every message is
// written again on its own, and the one whose statement kept failing is left for
// redelivery. Setting it aside and re-batching the rest instead would, through an outage,
// cost connection attempts on every re-batch of every batch. The control is a transient
// refusal that is NOT a connection failure: the same message is set aside and the other
// seven commit together, and it is left for redelivery just the same. The refused
// statement carried all eight messages' anchors, so the control first writes the batch
// again one message at a time to find dev-3 — one more transaction and one more fallback —
// and the last transaction writes the seven grouped again (5 statements, not 7 x 4 + 1).
// A connection failure is never sent down that path: it blames nobody, grouped or not.
func TestAConnectionFailureWritesEveryMessageAgainOnItsOwn(t *testing.T) {
	for _, tc := range []struct {
		name       string
		err        error
		connection bool
	}{
		{"connection exception, SQLSTATE 08006", &pgconn.PgError{Code: "08006", Message: "injected: connection failure"}, true},
		{"server shutting down, SQLSTATE 57P01", &pgconn.PgError{Code: "57P01", Message: "injected: admin shutdown"}, true},
		{"a bad connection", fmt.Errorf("injected: %w", driver.ErrBadConn), true},
		{"a network error", &net.OpError{Op: "read", Net: "tcp", Err: errors.New("injected: connection reset")}, true},
		{"control: serialization failure, SQLSTATE 40001", &pgconn.PgError{Code: "40001", Message: "injected: could not serialize"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newBatchRig(t, 8)
			r.api.failAnchorsFor = "dev-3"
			r.api.anchorErrFor = tc.err
			// Count the statements of the LAST transaction only: the seven written again
			// after dev-3 is set aside.
			r.api.beforeTx = func() { r.counter.Reset() }
			r.run(r.messages(t, 8, fenceCostTenant, true))
			lastAll, _ := r.counter.Counts()

			// The failed batch, then each message on its own; or, for the control, the
			// failed grouped batch, the same batch one message at a time, dev-3 on its own
			// and the other seven together.
			wantTxs, wantFallbacks := int64(4), 2.0
			if tc.connection {
				wantTxs, wantFallbacks = 11, 1 // the 9, the probe after the batch failed, and the probe after dev-3 failed on its own (a cached probe from before that write is not believed)
			}
			if got := r.api.txs.Load(); got != wantTxs {
				t.Errorf("took %d transactions; want %d", got, wantTxs)
			}
			if got := r.metric(t, metricFallbacks, "", ""); got != wantFallbacks {
				t.Errorf("fallbacks = %v; want %v", got, wantFallbacks)
			}
			if !tc.connection && lastAll != 6 {
				// probe, events, measurement_events, event_anchors, fence read
				t.Errorf("the seven were written again with %d statements; want 6 (grouped)", lastAll)
			}
			if e, _, _ := rowCounts(t, r.db); e != 7 {
				t.Errorf("stored %d events; want 7", e)
			}
			if e, m := eventsFor(t, r.db, "dev-3"); e != 0 || m != 0 {
				t.Errorf("the failing message left %d/%d event/measurement rows; want none", e, m)
			}
			acked := r.acks.acked()
			for i := 0; i < 8; i++ {
				want := 1
				if i == 3 {
					want = 0
				}
				if acked[i] != want {
					t.Errorf("message %d acknowledged %d times; want %d", i, acked[i], want)
				}
			}
			if got := r.metric(t, metricMessages, "result", core.ResultRetry); got != 1 {
				t.Errorf("recorded %v retries; want 1", got)
			}
			if got := r.metric(t, metricMessages, "result", core.ResultOK); got != 7 {
				t.Errorf("recorded %v ok; want 7", got)
			}
			if got := len(r.reported()); got != 0 {
				t.Errorf("reported %d failures; want none", got)
			}
		})
	}
}

// One transaction carries several tenants' messages, each written under its own tenant.
func TestABatchMixingTenantsWritesEachUnderItsOwnTenant(t *testing.T) {
	r := newBatchRig(t, 8)
	var msgs []messaging.Message
	for i := 0; i < 8; i++ {
		tenant := fenceCostTenant
		if i%2 == 1 {
			tenant = "globex"
		}
		msgs = append(msgs, consumed(t, r.acks, i, tenant, 1, batchEvent(i, true, batchT0)))
	}
	r.run(msgs)

	if got := r.api.txs.Load(); got != 1 {
		t.Errorf("took %d transactions; want 1", got)
	}
	if got := r.metric(t, metricFallbacks, "", ""); got != 0 {
		t.Errorf("fallbacks = %v; want 0", got)
	}
	for i := 0; i < 8; i++ {
		want := fenceCostTenant
		if i%2 == 1 {
			want = "globex"
		}
		var ev model.Event
		if err := sysDB(r.db).Where("device_token = ?", batchEvent(i, true, batchT0).SourceDeviceToken).
			Take(&ev).Error; err != nil {
			t.Fatalf("read message %d's event: %v", i, err)
		}
		if ev.TenantId != want {
			t.Errorf("message %d was stored under tenant %q; want %q", i, ev.TenantId, want)
		}
	}
	if a, g := tenantEvents(t, r.db, fenceCostTenant), tenantEvents(t, r.db, "globex"); a != 4 || g != 4 {
		t.Errorf("tenant event counts %d/%d; want 4/4", a, g)
	}
}

// Idempotency. Each case runs with and without an alternate id: with none, the altId
// probe cannot short-circuit, so the content-derived event id and the ON CONFLICT
// arbiters are the only thing that keeps a replay from writing twice.
func TestReplayingMessagesWritesNothingTwice(t *testing.T) {
	for _, alt := range []bool{true, false} {
		name := "without an alternate id"
		if alt {
			name = "with an alternate id"
		}
		t.Run("the same message twice in one batch, "+name, func(t *testing.T) {
			r := newBatchRig(t, 8)
			msgs := []messaging.Message{
				consumed(t, r.acks, 0, fenceCostTenant, 1, batchEvent(0, alt, batchT0)),
				consumed(t, r.acks, 1, fenceCostTenant, 1, batchEvent(0, alt, batchT0)),
			}
			r.run(msgs)
			if e, m, a := rowCounts(t, r.db); e != 1 || m != 3 || a != 1 {
				t.Errorf("stored %d/%d/%d rows; want 1/3/1", e, m, a)
			}
			if got, fb := r.api.txs.Load(), r.metric(t, metricFallbacks, "", ""); got != 1 || fb != 0 {
				t.Errorf("%d transactions, %v fallbacks; want 1, 0", got, fb)
			}
			if got := len(r.acks.snapshot()); got != 2 {
				t.Errorf("%d acks; want 2", got)
			}
		})
		t.Run("a batch persisted again, "+name, func(t *testing.T) {
			r := newBatchRig(t, 8)
			r.run(r.messages(t, 8, fenceCostTenant, alt))
			r.counter.Reset()
			r.run(r.messages(t, 8, fenceCostTenant, alt))
			all, fence := r.counter.Counts()
			if e, m, a := rowCounts(t, r.db); e != 8 || m != 24 || a != 8 {
				t.Errorf("stored %d/%d/%d rows; want 8/24/8", e, m, a)
			}
			if got := len(r.acks.snapshot()); got != 16 {
				t.Errorf("%d acks; want 16", got)
			}
			if fb := r.metric(t, metricFallbacks, "", ""); fb != 0 {
				t.Errorf("fallbacks = %v; want 0", fb)
			}
			// What the replay actually executed — the proof the no-alternate-id row reached
			// the arbiters rather than stopping at the probe. With an alternate id: one
			// probe for the batch's tenant, which finds all eight, and nothing else.
			// Without: one events, one measurement_events and one event_anchors insert
			// carrying all eight, and one fence read for the transaction. Written one
			// message at a time these were 8 probes, or 8 x 3 inserts + 1 = 25.
			wantAll, wantFence := int64(1), int64(0)
			if !alt {
				wantAll, wantFence = 5, 1
			}
			if all != wantAll || fence != wantFence {
				t.Errorf("the replay made %d statements with %d fence reads; want %d with %d",
					all, fence, wantAll, wantFence)
			}
		})
	}
}

// A COMMIT that fails rolls the whole batch back and every message is written again on its
// own; a COMMIT that succeeded but was reported as failed — a connection lost at the
// commit — is written again too, and adds nothing twice.
func TestAFailedCommitWritesEveryMessageAgainOnItsOwn(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ambiguous bool
		alt       bool
	}{
		{"rolled back", false, true},
		{"committed but reported failed, with an alternate id", true, true},
		{"committed but reported failed, without an alternate id", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newBatchRig(t, 8)
			if tc.ambiguous {
				r.api.ambiguousCommit.Store(1)
			} else {
				r.api.failCommit.Store(1)
			}
			r.run(r.messages(t, 8, fenceCostTenant, tc.alt))

			if got := r.api.txs.Load(); got != 9 {
				t.Errorf("took %d transactions; want 9 (the batch, then each message)", got)
			}
			if got := r.metric(t, metricFallbacks, "", ""); got != 1 {
				t.Errorf("fallbacks = %v; want 1", got)
			}
			if e, m, a := rowCounts(t, r.db); e != 8 || m != 24 || a != 8 {
				t.Errorf("stored %d/%d/%d rows; want 8/24/8", e, m, a)
			}
			acked := r.acks.acked()
			if len(acked) != 8 {
				t.Errorf("%d messages acknowledged; want 8", len(acked))
			}
			for i, n := range acked {
				if n != 1 {
					t.Errorf("message %d acknowledged %d times; want 1", i, n)
				}
			}
			if got := r.metric(t, metricMessages, "result", core.ResultOK); got != 8 {
				t.Errorf("recorded %v ok; want 8", got)
			}
		})
	}
}

// A batch size of 1 is one transaction per message — the path every message took before
// batching, and the negative control for the capacity test's transaction count.
func TestABatchSizeOfOneIsOneTransactionPerMessage(t *testing.T) {
	r := newBatchRig(t, 1)
	r.run(r.messages(t, 64, fenceCostTenant, true))
	if got := r.api.txs.Load(); got != 64 {
		t.Errorf("64 messages at a batch of 1 took %d transactions; want 64", got)
	}
	if got := len(r.acks.acked()); got != 64 {
		t.Errorf("%d acknowledged; want 64", got)
	}
	// Each per-message commit is a batch of one to the histogram, as the docs read it.
	if got, sum := r.metric(t, metricBatchSize, "", ""), r.histogramSum(t, metricBatchSize); got != 64 || sum != 64 {
		t.Errorf("batch-size histogram holds %v observations summing to %v; want 64 summing to 64", got, sum)
	}
}

// The per-message results and the batch signals: 8 clean messages, then a batch of 8 with
// one refused. ok counts every stored message, failed the refused one, and the histogram
// sees the two commits of 8 and 7.
func TestBatchPersistenceRecordsEveryMessagesResult(t *testing.T) {
	r := newBatchRig(t, 8)
	r.run(r.messages(t, 8, fenceCostTenant, true))
	var msgs []messaging.Message
	for i := 8; i < 16; i++ {
		msgs = append(msgs, consumed(t, r.acks, i, fenceCostTenant, 1, batchEvent(i, true, batchT0)))
	}
	msgs[3] = poisoned(t, r.acks, 11, fenceCostTenant)
	r.run(msgs)

	if got := r.metric(t, metricMessages, "result", core.ResultOK); got != 15 {
		t.Errorf("ok = %v; want 15", got)
	}
	if got := r.metric(t, metricMessages, "result", core.ResultFailed); got != 1 {
		t.Errorf("failed = %v; want 1", got)
	}
	if got := r.metric(t, metricFallbacks, "", ""); got != 1 {
		t.Errorf("fallbacks = %v; want 1", got)
	}
	if got, sum := r.metric(t, metricBatchSize, "", ""), r.histogramSum(t, metricBatchSize); got != 2 || sum != 15 {
		t.Errorf("batch sizes: %v commits summing to %v; want 2 summing to 15", got, sum)
	}
}

// With a linger a writer waits for more messages before committing a batch that is not
// full; without one it commits what is waiting. Two messages 20ms apart: one transaction
// with a linger, two without.
func TestLingerGathersMessagesThatArriveWithinIt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		linger  time.Duration
		wantTxs int64
	}{{"with a linger", 5 * time.Second, 1}, {"control: no linger", 0, 2}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newBatchRig(t, 8)
			r.ep.Linger = tc.linger
			ch := make(chan messaging.Message, 2)
			ch <- consumed(t, r.acks, 0, fenceCostTenant, 1, batchEvent(0, true, batchT0))
			r.ep.Unpersisted = ch
			go func() {
				time.Sleep(20 * time.Millisecond)
				ch <- consumed(t, r.acks, 1, fenceCostTenant, 1, batchEvent(1, true, batchT0))
				time.Sleep(30 * time.Millisecond)
				close(ch)
			}()
			r.ep.Process(context.Background())
			if got := r.api.txs.Load(); got != tc.wantTxs {
				t.Errorf("took %d transactions; want %d", got, tc.wantTxs)
			}
			if got := len(r.acks.acked()); got != 2 {
				t.Errorf("%d acknowledged; want 2", got)
			}
		})
	}
}

// A linger ends: a lone message is committed once it runs out, without waiting for a
// full batch or for the channel to close.
func TestLingerIsBounded(t *testing.T) {
	r := newBatchRig(t, 8)
	r.ep.Linger = 100 * time.Millisecond
	ch := make(chan messaging.Message, 1)
	ch <- consumed(t, r.acks, 0, fenceCostTenant, 1, batchEvent(0, true, batchT0))
	r.ep.Unpersisted = ch
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.ep.Process(context.Background())
	}()
	r.acks.waitFor(t, 1, time.Second)
	close(ch)
	<-done
}

// Shutdown persists the last, partial batch: ExecuteStop returns only once every message
// handed off has been stored and acknowledged.
func TestShutdownPersistsThePartialBatch(t *testing.T) {
	ep, db, _ := newFencedPersistenceWorker(t)
	singleConnection(t, db)
	api := newTxApi(ep)
	api.gate = make(chan struct{})
	acks := &ackLog{api: api}
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "event-management"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	proc := NewEventPersistenceProcessor(ms, nil, nil, core.NewNoOpLifecycleCallbacks(), api, NewPersistMetrics(ms),
		WithPersistence(emconfig.PersistenceConfiguration{Writers: 1, MaxBatch: 8}))
	if err := proc.Initialize(context.Background()); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	for i := 0; i < 20; i++ {
		if !proc.handOff(context.Background(), consumed(t, acks, i, fenceCostTenant, 1, batchEvent(i, true, batchT0))) {
			t.Fatalf("hand-off %d refused", i)
		}
	}
	stopped := make(chan int)
	go func() {
		_ = proc.ExecuteStop(context.Background())
		stopped <- len(acks.snapshot())
	}()
	close(api.gate)
	select {
	case n := <-stopped:
		if n != 20 {
			t.Errorf("ExecuteStop returned with %d of 20 messages acknowledged", n)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ExecuteStop did not return")
	}
	if e, _, _ := rowCounts(t, db); e != 20 {
		t.Errorf("stored %d events; want 20", e)
	}
}

// The configured writer count and batch settings reach the writers Initialize starts, and
// so do the defaults. The wanted settings are literals: a want built as a
// PersistenceConfiguration would read an unset linger as the default on both sides, and
// agree with any default.
func TestTheWritersRunTheConfiguredSettings(t *testing.T) {
	for _, tc := range []struct {
		name        string
		opts        []ProcessorOption
		wantWriters int
		wantBatch   int
		wantLinger  time.Duration
	}{
		{"configured", []ProcessorOption{WithPersistence(emconfig.PersistenceConfiguration{Writers: 3, MaxBatch: 4, LingerMillis: millis(7)})},
			3, 4, 7 * time.Millisecond},
		{"defaults", nil, 10, 64, 10 * time.Millisecond},
		// An explicit 0 survives the processor's own defaulting: it turns the wait off.
		{"linger turned off", []ProcessorOption{WithPersistence(emconfig.PersistenceConfiguration{Writers: 2, MaxBatch: 8, LingerMillis: millis(0)})},
			2, 8, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ms := &core.Microservice{InstanceId: "test", FunctionalArea: "event-management"}
			ms.UseMetricsRegistry(prometheus.NewRegistry())
			proc := NewEventPersistenceProcessor(ms, nil, nil, core.NewNoOpLifecycleCallbacks(), nil,
				NewPersistMetrics(ms), tc.opts...)
			if err := proc.Initialize(context.Background()); err != nil {
				t.Fatalf("initialize: %v", err)
			}
			defer func() { _ = proc.ExecuteStop(context.Background()) }()
			writers := proc.Writers()
			if len(writers) != tc.wantWriters {
				t.Fatalf("%d writers started; want %d", len(writers), tc.wantWriters)
			}
			for i, w := range writers {
				if w.MaxBatch != tc.wantBatch || w.Linger != tc.wantLinger {
					t.Errorf("writer %d runs batch %d linger %s; want %d and %s",
						i, w.MaxBatch, w.Linger, tc.wantBatch, tc.wantLinger)
				}
			}
		})
	}
}

func millis(n int) *int { return &n }

// A relationship between two other tenants' measurements commits with its batch.
// Unsupported types are the control: one fallback, settled Invalid on delivery one.
func TestANewRelationshipDoesNotRollBackItsBatchMates(t *testing.T) {
	for _, unsupported := range []bool{false, true} {
		t.Run(fmt.Sprintf("unsupported=%v", unsupported), func(t *testing.T) {
			r := newBatchRig(t, 8)
			ev := relationshipEvent()
			msgs := []messaging.Message{
				consumed(t, r.acks, 0, "tenant-a", 1, batchEvent(0, false, batchT0)),
				consumed(t, r.acks, 1, "tenant-b", 1, ev),
				consumed(t, r.acks, 2, "tenant-c", 1, batchEvent(2, false, batchT0)),
			}
			if unsupported {
				// The wire decoder refuses type 5 before persistence. Admit a readable
				// message, then inject the unsupported discriminator at the batch seam.
				var batch []pendingEvent
				for _, msg := range msgs {
					pending, ok := r.ep.admit(context.Background(), msg, r.ep.metrics.start())
					if !ok {
						t.Fatal("fixture was not admitted")
					}
					batch = append(batch, pending)
				}
				batch[1].event.EventType = eventtype.CommandInvocation
				r.ep.persistBatch(context.Background(), batch)
			} else {
				r.run(msgs)
			}
			wantFallback, wantB := 0.0, int64(1)
			if unsupported {
				wantFallback, wantB = 1, 0
			}
			if got := r.metric(t, metricFallbacks, "", ""); got != wantFallback {
				t.Errorf("fallbacks=%v; want %v", got, wantFallback)
			}
			if !unsupported && r.api.txs.Load() != 1 {
				t.Errorf("transactions=%d; want 1", r.api.txs.Load())
			}
			for tenant, want := range map[string]int64{"tenant-a": 1, "tenant-b": wantB, "tenant-c": 1} {
				if got := tenantEvents(t, r.db, tenant); got != want {
					t.Errorf("%s: rows=%d; want %d", tenant, got, want)
				}
			}
			for i := 0; i < 3; i++ {
				if got := r.acks.acked()[i]; got != 1 {
					t.Errorf("message %d acked %d times", i, got)
				}
			}
			failures := r.reported()
			if unsupported {
				if len(failures) != 1 || failures[0].tenant != "tenant-b" || failures[0].reason != uint(resolvedevent.FailureReason_Invalid) {
					t.Errorf("failures=%+v; want tenant-b Invalid", failures)
				}
				if got := r.metric(t, metricMessages, "result", core.ResultRetry); got != 0 {
					t.Errorf("retries=%v; want 0", got)
				}
			} else if len(failures) != 0 {
				t.Errorf("failures=%+v", failures)
			}
		})
	}
}

// ONE TENANT'S FENCE CONFLICT MUST NOT STOP THE WRITERS. More conflict batches for tenant A than
// there are writers: the writer used to hold each batch itself and block until it cleared, so
// tenant B's events behind them were never collected. They are held by the processor's holder
// instead, and B is stored meanwhile.
func TestAFenceConflictNeverStopsAnotherTenantsWrites(t *testing.T) {
	fastProbes(t)
	r := newBatchRig(t, 4)
	r.lookup = func(context.Context, string) error { return nil } // active tenant: held
	plantFence(t, r.db, "tenant-a")
	var msgs []messaging.Message
	for i := 0; i < 12; i++ { // three batches of A, with one writer
		msgs = append(msgs, consumed(t, r.acks, i, "tenant-a", 1, batchEvent(i, true, batchT0)))
	}
	for i := 12; i < 16; i++ {
		msgs = append(msgs, consumed(t, r.acks, i, fenceCostTenant, 1, batchEvent(i, true, batchT0)))
	}
	done := r.runAsync(msgs)
	r.finishWithin(t, done)
	require.EqualValues(t, 4, tenantEvents(t, r.db, fenceCostTenant), "the healthy tenant was stored")
	require.Equal(t, map[int]int{12: 1, 13: 1, 14: 1, 15: 1}, r.acks.acked())
	// A held event under retry is counted twice for a moment, so wait for the value.
	waitUntil(t, "all twelve of tenant A to be held", func() bool { return r.gauge(t, metricFenceHeld) == 12 })
	require.Zero(t, r.gauge(t, metricHeld))
}

// A conflict that ends in a deterministic failure is reported and acknowledged, and the alert
// clears: the event was held for the fence but is poison once the fence lifts.
func TestAHeldEventThatFailsDeterministicallyAfterTheFenceLiftsIsReported(t *testing.T) {
	fastProbes(t)
	r := newBatchRig(t, 4)
	r.lookup = func(context.Context, string) error { return nil }
	plantFence(t, r.db, fenceCostTenant)
	r.api.failAnchorsFor = "dev-0" // refused as a class-22 error once the fence stops refusing first
	r.run(r.messages(t, 1, fenceCostTenant, true))
	waitUntil(t, "the event to be held", func() bool { return r.gauge(t, metricFenceHeld) == 1 })
	require.Empty(t, r.acks.acked())
	liftFence(t, r.db, fenceCostTenant)
	waitUntil(t, "the poison event to be settled", func() bool { return len(r.reported()) == 1 })
	waitUntil(t, "the alert to clear", func() bool { return r.gauge(t, metricFenceHeld) == 0 })
	require.Equal(t, map[int]int{0: 1}, r.acks.acked())
	require.Equal(t, uint(resolvedevent.FailureReason_Invalid), r.reported()[0].reason)
}

// Past the cap an event is reported to failed-events and acknowledged once that report is
// durable; it is never held without bound and never acked without a record.
func TestAnEventPastTheFenceCapIsReportedThenAcknowledged(t *testing.T) {
	fastProbes(t)
	old := maxFenceHeld
	maxFenceHeld = 2
	t.Cleanup(func() { maxFenceHeld = old })
	r := newBatchRig(t, 8)
	r.lookup = func(context.Context, string) error { return nil }
	plantFence(t, r.db, fenceCostTenant)
	r.run(r.messages(t, 5, fenceCostTenant, true))
	waitUntil(t, "two events to be held", func() bool { return r.gauge(t, metricFenceHeld) == 2 })
	require.Len(t, r.reported(), 3, "the three past the cap are recorded")
	require.Len(t, r.acks.acked(), 3, "and acknowledged after their report")
}

// STOPPING DURING A RETRY with several events held: the holder finishes the one it is on, tries
// no more, and leaves every held event unacknowledged and unreported. The next pod gets them.
func TestStoppingDuringAFenceRetryTriesNoMoreHeldEvents(t *testing.T) {
	fastProbes(t)
	r := newBatchRig(t, 8)
	gate := make(chan struct{})
	var blocking atomic.Bool
	var calls atomic.Int32
	r.lookup = func(ctx context.Context, _ string) error {
		if blocking.Load() {
			calls.Add(1)
			select {
			case <-gate:
			case <-ctx.Done():
			}
		}
		return nil // active tenant: held
	}
	plantFence(t, r.db, fenceCostTenant)
	r.run(r.messages(t, 5, fenceCostTenant, true))
	waitUntil(t, "all five to be held", func() bool { return r.gauge(t, metricFenceHeld) == 5 })
	blocking.Store(true)
	waitUntil(t, "the holder to be inside a retry", func() bool { return calls.Load() >= 1 })
	r.stop()
	close(gate)
	r.ep.fence.goroutines.Wait()
	require.EqualValues(t, 1, calls.Load(), "the retry went on past the stop")
	require.Zero(t, r.gauge(t, metricFenceHeld))
	require.Empty(t, r.acks.acked())
	require.Empty(t, r.reported())
}

// An event handed to the holder after the stop is left unacknowledged and starts nothing.
func TestAnEventTakenAfterTheStopStartsNothing(t *testing.T) {
	r := newBatchRig(t, 4)
	r.stop()
	ctx := context.WithValue(context.Background(), persistenceTenantLookupKey{}, r.lookup)
	p, ok := r.ep.admit(ctx, r.messages(t, 1, fenceCostTenant, true)[0], func(string) {})
	require.True(t, ok)
	require.True(t, r.ep.fenceHolder().take(r.ep, p))
	r.ep.fence.mu.Lock()
	kept := len(r.ep.fence.held)
	r.ep.fence.mu.Unlock()
	require.Zero(t, kept, "an event taken after the stop is not even held")
	r.ep.fence.goroutines.Wait()
	require.Zero(t, r.gauge(t, metricFenceHeld))
	require.Empty(t, r.acks.acked())
	require.Empty(t, r.reported())
}

// The retry loop copies each held event while the beat loop writes its progress time: under the
// race detector the copy has to be taken under the lock.
func TestRetryingHeldEventsWhileTheyAreBeatenIsRaceFree(t *testing.T) {
	fastProbes(t)
	old := holdTuning.ProgressEvery
	holdTuning.ProgressEvery = 2 * time.Millisecond
	t.Cleanup(func() { holdTuning.ProgressEvery = old })
	r := newBatchRig(t, 64)
	r.lookup = func(context.Context, string) error { return nil }
	plantFence(t, r.db, fenceCostTenant)
	r.run(r.messages(t, 40, fenceCostTenant, true))
	time.Sleep(300 * time.Millisecond) // sleep-ok: several retry passes under the beat
	liftFence(t, r.db, fenceCostTenant)
	waitUntil(t, "every held event to be stored", func() bool { return len(r.acks.acked()) == 40 })
}

// The cap is per tenant: one tenant at its cap does not push another tenant's events into the
// failed record.
func TestTheFenceCapIsPerTenant(t *testing.T) {
	fastProbes(t)
	old := maxFenceHeld
	maxFenceHeld = 2
	t.Cleanup(func() { maxFenceHeld = old })
	r := newBatchRig(t, 8)
	r.lookup = func(context.Context, string) error { return nil }
	plantFence(t, r.db, "tenant-a")
	plantFence(t, r.db, fenceCostTenant)
	var msgs []messaging.Message
	for i := 0; i < 2; i++ {
		msgs = append(msgs, consumed(t, r.acks, i, "tenant-a", 1, batchEvent(i, true, batchT0)))
	}
	for i := 2; i < 4; i++ {
		msgs = append(msgs, consumed(t, r.acks, i, fenceCostTenant, 1, batchEvent(i, true, batchT0)))
	}
	r.run(msgs)
	waitUntil(t, "both tenants to hold their two", func() bool { return r.gauge(t, metricFenceHeld) == 4 })
	require.Empty(t, r.reported())
	require.Empty(t, r.acks.acked())
}

// A held event whose retry meets a store outage keeps its place: when the store is back and the
// fence still stands it is taken again even though the holder is full.
func TestAHeldEventWhoseRetryMeetsAnOutageIsNeverRefusedItsPlace(t *testing.T) {
	fastProbes(t)
	old := maxFenceHeld
	maxFenceHeld = 1
	t.Cleanup(func() { maxFenceHeld = old })
	r := newBatchRig(t, 4)
	r.lookup = func(context.Context, string) error { return nil }
	plantFence(t, r.db, fenceCostTenant)
	ctx := context.WithValue(context.Background(), persistenceTenantLookupKey{}, r.lookup)
	msgs := r.messages(t, 2, fenceCostTenant, true)
	filler, ok := r.ep.admit(ctx, msgs[1], func(string) {})
	require.True(t, ok)
	require.True(t, r.ep.fenceHolder().take(r.ep, filler), "the holder is now full for this tenant")
	held, ok := r.ep.admit(ctx, msgs[0], func(string) {})
	require.True(t, ok)
	held.fenceConflict = true // it was held for the fence before
	r.api.storeErr = &pgconn.PgError{Code: "53100", Message: "No space left on device"}
	r.api.storeDown.Store(true)
	r.ep.persistOne(held)
	require.Len(t, r.ep.held, 1, "the store hold took it")
	require.True(t, r.ep.held[0].fenceConflict, "and it still remembers the fence")
	r.api.storeDown.Store(false)
	r.ep.settleHeld(context.Background()) // the store is back; the fence still stands
	waitUntil(t, "two events to be held", func() bool { return r.gauge(t, metricFenceHeld) == 2 })
	require.Empty(t, r.reported(), "a held event is never refused its place")
}
