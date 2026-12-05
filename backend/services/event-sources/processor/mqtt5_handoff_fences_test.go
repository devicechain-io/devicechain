// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-sources/integration"
	"github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func rawTarget(t *testing.T) messaging.MQTT5QueueTarget {
	t.Helper()
	target, ok := messaging.MQTT5QueueFor(handoffInstance, messaging.DeviceUplinkSubject(handoffInstance, "acme", "sensor"), true)
	require.True(t, ok)
	return target
}

func queueHasRecords(js nats.JetStreamContext, stream string, count uint64) bool {
	info, err := js.StreamInfo(stream)
	return err == nil && info.State.Msgs == count
}

// A raw-disabled worker must leave an accepted raw uplink for a raw-capable worker.
func TestMQTT5RawOffWorkerLeavesAFreshRawUplinkForARawWorker(t *testing.T) {
	nc, js := handoffBroker(t)
	limits := messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}
	var disposed, forwarded atomic.Int32
	routes := handoffTestRoutes(js, func(context.Context, messaging.Message) error {
		forwarded.Add(1)
		return nil
	})
	routes.Terminal = func(context.Context, string, messaging.Message, error) error {
		disposed.Add(1)
		return nil
	}
	off, err := StartMQTT5Handoff(t.Context(), nc, handoffInstance, false, limits, routes)
	require.NoError(t, err)
	stopHandoff(t, off)
	require.Eventually(t, func() bool { return probeHandoff(nc) == nil }, 10*time.Second, 100*time.Millisecond)

	target := rawTarget(t)
	_, err = publishHandoff(js, target.Subject, "raw frame")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return disposed.Load() != 0 || off.Backlog()[messaging.MQTT5LaneEvents] == 1
	}, 10*time.Second, 50*time.Millisecond, "the raw-off worker must handle the delivery")
	require.Never(t, func() bool { return disposed.Load() != 0 }, time.Second, 50*time.Millisecond,
		"the raw-off worker must retain an acknowledged raw uplink")
	require.NoError(t, probeHandoff(nc), "a deferred raw record keeps the lane healthy")

	stop, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	off.Stop(stop)
	require.Zero(t, forwarded.Load())
	require.True(t, queueHasRecords(js, target.Stream, 1))

	on, err := StartMQTT5Handoff(t.Context(), nc, handoffInstance, true, limits, routes)
	require.NoError(t, err)
	stopHandoff(t, on)
	require.Eventually(t, func() bool {
		return forwarded.Load() == 1 && queueHasRecords(js, target.Stream, 0)
	}, 15*time.Second, 50*time.Millisecond)
	require.Zero(t, disposed.Load())
}

func TestMQTT5RawOffWorkerCompletesAPreviouslyChosenForward(t *testing.T) {
	_, js := handoffBroker(t)
	ctx := t.Context()
	target := rawTarget(t)
	_, err := messaging.EnsureMQTT5Queue(ctx, js, handoffInstance, target.Lane,
		messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100})
	require.NoError(t, err)
	decisions := NewMQTT5Decisions(js, handoffInstance, 1)
	require.NoError(t, decisions.ensure(ctx))
	_, err = publishHandoff(js, target.Subject, "raw frame")
	require.NoError(t, err)
	input, epoch := handoffPull(t, js, target.Lane)
	md, err := input.Metadata()
	require.NoError(t, err)
	record := messaging.Message{DedupID: messaging.MQTT5QueueDedupID("acme", epoch, target.Lane, md.Sequence.Stream),
		StreamSeq: md.Sequence.Stream, AppendTime: md.Timestamp}
	choice, err := decisions.choose(ctx, record, mqtt5ForwardDecision)
	require.NoError(t, err)
	require.Equal(t, mqtt5ForwardDecision, choice)
	forwarded := make(chan messaging.Message, 1)
	source := previewTestSource(func(string, string, time.Time, bool, Origin, int) bool { return true })
	plans := integration.NewDeviceDecoders(&brokerPlanFake{plan: uplinkFramePlan()}, integration.DeviceDecoderConfig{})
	forward, err := source.MQTT5EventForwarder(false, nil, nil,
		func(_ context.Context, _ string, msg messaging.Message, _ *model.UnresolvedEvent, _ interface{}) (func() error, error) {
			return func() error {
				forwarded <- msg
				return nil
			}, nil
		}, func(context.Context, string, messaging.Message, error) error {
			return errors.New("committed forward was replaced by a disposition")
		}, decisions, &DeviceUplinkRoute{Plans: plans})
	require.NoError(t, err)
	routes := handoffTestRoutes(js, forward)
	routes.Decisions = decisions
	w := &MQTT5Handoff{instance: handoffInstance, js: js, routes: routes}
	require.NoError(t, w.settle(ctx, target.Lane, epoch, input))
	require.Len(t, forwarded, 1)
	got := <-forwarded
	require.Equal(t, record.DedupID, got.DedupID)
	require.Equal(t, "raw frame", string(got.Value))
	require.True(t, queueHasRecords(js, target.Stream, 0))
}

// Confirmed erasure drains the record without forwarding it or writing a disposition.
func TestMQTT5WorkerRemovesAConfirmedErasedTenantsRecords(t *testing.T) {
	for _, tc := range []struct {
		name   string
		erased bool
	}{{"confirmed erased", true}, {"unverified", false}} {
		t.Run(tc.name, func(t *testing.T) {
			nc, js := handoffBroker(t)
			var touched, checked atomic.Int32
			r := handoffTestRoutes(js, func(context.Context, messaging.Message) error { touched.Add(1); return nil })
			r.Terminal = func(context.Context, string, messaging.Message, error) error { touched.Add(1); return nil }
			r.TenantGone = func(tenant string) bool {
				checked.Add(1)
				return tenant == "acme"
			}
			r.TenantErased = func(tenant string) bool { return tc.erased && tenant == "acme" }
			w, err := StartMQTT5Handoff(t.Context(), nc, handoffInstance, false, messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}, r)
			require.NoError(t, err)
			stopHandoff(t, w)
			require.Eventually(t, func() bool { return probeHandoff(nc) == nil }, 10*time.Second, 100*time.Millisecond)
			target, ok := messaging.MQTT5QueueFor(handoffInstance, messaging.DeviceEventsSubject(handoffInstance, "acme", "sensor"), false)
			require.True(t, ok)
			_, err = js.Publish(target.Subject, []byte("erased tenant's event"))
			require.NoError(t, err)
			require.Eventually(t, func() bool { return checked.Load() > 0 }, 10*time.Second, 50*time.Millisecond)
			if tc.erased {
				require.Eventually(t, func() bool { return queueHasRecords(js, target.Stream, 0) }, 10*time.Second, 50*time.Millisecond)
			} else {
				require.Never(t, func() bool { return queueHasRecords(js, target.Stream, 0) }, 3*time.Second, 50*time.Millisecond)
				require.True(t, queueHasRecords(js, target.Stream, 1))
			}
			require.Zero(t, touched.Load(), "an erased or unverified tenant's record reaches no destination")
		})
	}
}

// A failed disposition write leaves the refused record subject to the ceiling on redelivery.
func TestMQTT5ForwarderChargesARefusedRecordAgainOnRedelivery(t *testing.T) {
	var exempt []bool
	es := &GatewayJetStreamSource{Id: "gw", allow: func(_ string, _ string, _ time.Time, redelivery bool, _ Origin) bool {
		exempt = append(exempt, redelivery)
		return false
	}}
	fails := true
	forward, err := es.MQTT5EventForwarder(false, nil, nil, nil,
		func(context.Context, string, messaging.Message, error) error {
			if fails {
				fails = false
				return errors.New("disposition store unavailable")
			}
			return nil
		}, nil)
	require.NoError(t, err)
	ctx := core.WithTenant(t.Context(), "acme")
	msg := messaging.Message{Subject: messaging.DeviceEventsSubject(handoffInstance, "acme", "sensor"), DedupID: "mqtt5:acme:1:events:7",
		NumDelivered: 1, AppendTime: time.Now()}
	require.Error(t, forward(ctx, msg), "the refusal could not be recorded, so the record is retried")
	msg.NumDelivered = 2
	require.NoError(t, forward(ctx, msg), "the retry is refused and recorded again")
	require.Equal(t, []bool{false, false}, exempt, "a refused record was treated as already admitted")
}

func TestAdmittedSetIsBounded(t *testing.T) {
	paid := newAdmittedSet(2)
	paid.add("first")
	paid.add("second")
	paid.add("second")
	require.True(t, paid.has("first"))
	paid.add("third")
	require.False(t, paid.has("first"), "the oldest admission is forgotten first")
	require.True(t, paid.has("second"))
	require.True(t, paid.has("third"))
	paid.add("")
	require.False(t, paid.has(""))
}

func TestMQTT5LateSettlementLeavesAReplacementQueueRecord(t *testing.T) {
	_, js := handoffBroker(t)
	ctx := t.Context()
	lane := messaging.MQTT5LaneEvents
	limits := messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}
	target, ok := messaging.MQTT5QueueFor(handoffInstance,
		messaging.DeviceEventsSubject(handoffInstance, "acme", "sensor"), false)
	require.True(t, ok)
	_, err := messaging.EnsureMQTT5Queue(ctx, js, handoffInstance, lane, limits)
	require.NoError(t, err)
	before, err := publishHandoff(js, target.Subject, "old")
	require.NoError(t, err)
	input, epoch := handoffPull(t, js, lane)
	entered, release := make(chan struct{}), make(chan struct{})
	w := &MQTT5Handoff{instance: handoffInstance, js: js, routes: handoffTestRoutes(js, func(ctx context.Context, _ messaging.Message) error {
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})}
	result := make(chan error, 1)
	go func() { result <- w.settle(ctx, lane, epoch, input) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not enter its downstream write")
	}
	require.NoError(t, js.DeleteStream(target.Stream))
	_, err = messaging.EnsureMQTT5Queue(ctx, js, handoffInstance, lane, limits)
	require.NoError(t, err)
	after, err := js.Publish(target.Subject, []byte("replacement"))
	require.NoError(t, err)
	require.Equal(t, before.Sequence, after.Sequence)
	newRecord, _ := handoffPull(t, js, lane)
	oldMetadata, err := input.Metadata()
	require.NoError(t, err)
	newMetadata, err := newRecord.Metadata()
	require.NoError(t, err)
	require.NotEqual(t, oldMetadata.Consumer, newMetadata.Consumer)
	close(release)
	select {
	case err := <-result:
		require.ErrorIs(t, err, errHandoffRecreated)
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not finish settlement")
	}
	stored, err := js.GetMsg(target.Stream, after.Sequence)
	require.NoError(t, err, "the old worker settled the replacement's pending record")
	require.Equal(t, "replacement", string(stored.Data))
	require.NoError(t, newRecord.AckSync())
}

func TestMQTT5UnstampedQueueRecordCannotReachAnActiveReplacementTenant(t *testing.T) {
	_, js := handoffBroker(t)
	ctx := t.Context()
	lane := messaging.MQTT5LaneEvents
	_, err := messaging.EnsureMQTT5Queue(ctx, js, handoffInstance, lane,
		messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100})
	require.NoError(t, err)
	target, ok := messaging.MQTT5QueueFor(handoffInstance,
		messaging.DeviceEventsSubject(handoffInstance, "acme", "sensor"), false)
	require.True(t, ok)
	var forwarded bool
	w := &MQTT5Handoff{instance: handoffInstance, js: js, routes: handoffTestRoutes(js, func(context.Context, messaging.Message) error {
		forwarded = true
		return nil
	})}
	var erased int
	w.routes.Terminal = func(_ context.Context, _ string, msg messaging.Message, reason error) error {
		require.Equal(t, "tenant-erased", MQTT5DispositionReason(reason))
		require.Empty(t, msg.Subject)
		require.Empty(t, msg.Value)
		require.Empty(t, msg.Headers)
		erased++
		return nil
	}
	for _, stamp := range []string{"", handoffTenantCreated.Add(-time.Second).Format(time.RFC3339Nano)} {
		old := nats.NewMsg(target.Subject)
		old.Data = []byte("previous tenant")
		if stamp != "" {
			old.Header.Set(messaging.MQTT5HeaderTenantIncarnation, stamp)
		}
		_, err = js.PublishMsg(old)
		require.NoError(t, err)
		input, epoch := handoffPull(t, js, lane)
		require.NoError(t, w.settle(ctx, lane, epoch, input))
	}
	require.False(t, forwarded)
	require.Equal(t, 2, erased)
	require.True(t, queueHasRecords(js, target.Stream, 0), "the erased record should settle")
}

func TestMQTT5CachedErasureCannotSettleTheSuccessorsUplink(t *testing.T) {
	_, js := handoffBroker(t)
	ctx := t.Context()
	target, ok := messaging.MQTT5QueueFor(handoffInstance,
		messaging.DeviceEventsSubject(handoffInstance, "acme", "sensor"), false)
	require.True(t, ok)
	_, err := messaging.EnsureMQTT5Queue(ctx, js, handoffInstance, target.Lane,
		messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100})
	require.NoError(t, err)
	// The stamp identifies an incarnation even if the clocks that assigned
	// the two stamps disagree about their creation order.
	predecessor := handoffTenantCreated.Add(time.Second)
	current := predecessor
	cachedErased := true
	var forwarded []string
	routes := handoffTestRoutes(js, func(_ context.Context, msg messaging.Message) error {
		forwarded = append(forwarded, string(msg.Value))
		return nil
	})
	routes.TenantGone = func(string) bool { return cachedErased }
	routes.TenantErased = routes.TenantGone
	routes.TenantLifecycle = func(context.Context, string) (time.Time, bool, error) {
		return current, cachedErased, nil
	}
	w := &MQTT5Handoff{instance: handoffInstance, js: js, routes: routes}
	_, err = publishHandoff(js, target.Subject, "successor")
	require.NoError(t, err)
	input, epoch := handoffPull(t, js, target.Lane)
	require.ErrorIs(t, w.settle(ctx, target.Lane, epoch, input), errHandoffTenant)
	require.True(t, queueHasRecords(js, target.Stream, 1))
	require.Empty(t, forwarded)

	current = handoffTenantCreated
	cachedErased = false
	require.NoError(t, w.settle(ctx, target.Lane, epoch, input))
	old := nats.NewMsg(target.Subject)
	old.Data = []byte("predecessor")
	old.Header.Set(messaging.MQTT5HeaderTenantIncarnation, predecessor.Format(time.RFC3339Nano))
	_, err = js.PublishMsg(old)
	require.NoError(t, err)
	input, epoch = handoffPull(t, js, target.Lane)
	require.NoError(t, w.settle(ctx, target.Lane, epoch, input))
	require.Equal(t, []string{"successor"}, forwarded)
	require.True(t, queueHasRecords(js, target.Stream, 0))
}

type previewEventDecoder struct{ Decoder }

func (previewEventDecoder) Decode([]byte, time.Time) (*model.UnresolvedEvent, interface{}, error) {
	return &model.UnresolvedEvent{Device: "sensor"}, nil, nil
}

func previewTestSource(readings ReadingGate) *GatewayJetStreamSource {
	return &GatewayJetStreamSource{Id: "gw", Decoder: previewEventDecoder{}, readings: readings,
		received: func(string, []byte) {}}
}

func previewTestRecord() messaging.Message {
	return messaging.Message{Subject: messaging.DeviceEventsSubject(handoffInstance, "acme", "sensor"),
		DedupID: "mqtt5:acme:1:events:17", NumDelivered: 1, AppendTime: time.Now()}
}

func TestMQTT5RetriesStillChargeReadingsAfterAFailedRefusalWrite(t *testing.T) {
	var charged []bool
	es := previewTestSource(func(_ string, _ string, _ time.Time, exempt bool, _ Origin, _ int) bool {
		charged = append(charged, exempt)
		return false
	})
	commitFailed := errors.New("failed-decode temporarily unavailable")
	var attempts int
	forward, err := es.MQTT5EventForwarder(false, nil, nil, nil,
		func(context.Context, string, messaging.Message, error) error {
			attempts++
			if attempts == 1 {
				return commitFailed
			}
			return nil
		}, nil)
	require.NoError(t, err)
	ctx := core.WithTenant(t.Context(), "acme")
	msg := previewTestRecord()
	require.ErrorIs(t, forward(ctx, msg), commitFailed)
	msg.NumDelivered++
	require.NoError(t, forward(ctx, msg))
	require.Equal(t, []bool{false, false}, charged)
}

type previewEventWriter struct {
	messaging.MessageWriter
	write func(context.Context, ...messaging.Message) error
}

func (w previewEventWriter) WriteMessages(ctx context.Context, msgs ...messaging.Message) error {
	return w.write(ctx, msgs...)
}

func TestMQTT5AnotherReplicaCannotReverseACommittedTerminalDecision(t *testing.T) {
	_, js := handoffBroker(t)
	require.NoError(t, messaging.EnsureMQTT5DecisionStream(t.Context(), js, handoffInstance, 1))
	for _, destination := range []string{"failed", "inbound"} {
		_, err := js.AddStream(&nats.StreamConfig{Name: destination, Subjects: []string{destination}})
		require.NoError(t, err)
	}
	record := func(_ context.Context, _ string, msg messaging.Message, _ error) error {
		_, err := js.Publish("failed", msg.Value, nats.MsgId(msg.DedupID))
		return err
	}
	writer := previewEventWriter{write: func(_ context.Context, msgs ...messaging.Message) error {
		_, err := js.Publish("inbound", msgs[0].Value, nats.MsgId(msgs[0].DedupID))
		return err
	}}
	build := func(_ string, _ string, _ *model.UnresolvedEvent, _ interface{}, id string) (context.Context, messaging.Message, bool) {
		return t.Context(), messaging.Message{DedupID: id}, true
	}
	makeForwarder := func(admit bool) func(context.Context, messaging.Message) error {
		es := previewTestSource(func(string, string, time.Time, bool, Origin, int) bool { return admit })
		forward, err := es.MQTT5EventForwarder(false, build, writer, nil, record, NewMQTT5Decisions(js, handoffInstance, 1))
		require.NoError(t, err)
		return forward
	}
	ctx := core.WithTenant(t.Context(), "acme")
	msg := previewTestRecord()
	queue, ok := messaging.MQTT5QueueFor(handoffInstance, msg.Subject, false)
	require.True(t, ok)
	_, err := messaging.EnsureMQTT5Queue(ctx, js, handoffInstance, queue.Lane,
		messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100})
	require.NoError(t, err)
	_, err = publishHandoff(js, queue.Subject, "metered event")
	require.NoError(t, err)
	input, _ := handoffPull(t, js, queue.Lane)
	metadata, err := input.Metadata()
	require.NoError(t, err)
	msg.StreamSeq, msg.AppendTime = metadata.Sequence.Stream, metadata.Timestamp
	require.NoError(t, makeForwarder(false)(ctx, msg))
	require.True(t, queueHasRecords(js, "failed", 1))
	msg.NumDelivered++
	require.NoError(t, makeForwarder(true)(ctx, msg))
	require.True(t, queueHasRecords(js, "failed", 1))
	require.True(t, queueHasRecords(js, "inbound", 0), "a different limiter must not reverse the terminal choice")
}
