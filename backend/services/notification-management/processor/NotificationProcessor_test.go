// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	dmproto "github.com/devicechain-io/dc-device-management/proto"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
)

// A parseable scoped subject ({instance}.{tenant}.{suffix}) so the worker can derive
// a per-message tenant context (fail-closed).
const testAlarmSubject = "instance1.tenant1.alarm-events"

// recordingAck records the A3 disposition applied to a message so a test can assert
// whether the worker acked (handled / dropped) it. A transient failure is retried by
// leaving the message UNACKED (acked stays 0), so acked==0 means "left for
// AckWait-paced redelivery" (ADR-030).
type recordingAck struct {
	acked int
}

func (r *recordingAck) Ack() error { r.acked++; return nil }

// fakeNotifier records the events handed to it and can be told to fail.
type fakeNotifier struct {
	calls  int
	events []*dmcontract.AlarmStateChangeEvent
	err    error
}

func (f *fakeNotifier) Notify(_ context.Context, e *dmcontract.AlarmStateChangeEvent) error {
	f.calls++
	f.events = append(f.events, e)
	return f.err
}

// newTestProcessor builds a processor with nil metrics (ProcessorMetrics is
// nil-safe) so dispatchOne can be exercised without a Prometheus registry.
func newTestProcessor(n Notifier) *NotificationProcessor {
	// An empty NotifyMetrics leaves every instrument nil, and no sink: the RED metrics are
	// nil-safe, and a nil sink is the disabled shape, which drops. A test that asserts on
	// dead-lettering builds through the constructor instead (processorWithDeadLettersAndRegistry).
	return &NotificationProcessor{Notifier: n}
}

// validEventBytes marshals a representative alarm state-change envelope.
func validEventBytes(t *testing.T) []byte {
	t.Helper()
	val := 42.5
	bytes, err := dmproto.MarshalAlarmStateChangeEvent(&dmcontract.AlarmStateChangeEvent{
		EventType:      dmcontract.AlarmEventRaised,
		AlarmToken:     "alarm-1",
		OriginatorType: "Device",
		OriginatorId:   7,
		AlarmKey:       "over-temp",
		MetricKey:      "temperature",
		State:          "ACTIVE",
		Severity:       "CRITICAL",
		LastValue:      &val,
		RaisedTime:     time.Unix(1_700_000_000, 0).UTC(),
		OccurredTime:   time.Unix(1_700_000_000, 0).UTC(),
	})
	assert.Nil(t, err)
	return bytes
}

// msgWith builds a message as the alarm-events durable reader hands it out, attributable to its
// stream: the dead-letter arm derives the letter's kind and dedup id from that origin.
func msgWith(subject string, value []byte, numDelivered int, ack messaging.Acknowledger) messaging.Message {
	return messaging.NewConsumedMessage(subject, value, numDelivered, nil, ack).
		WithOrigin(messaging.Origin{Suffix: streams.AlarmEvents, Stream: "inst_alarm-events",
			Consumer: "inst_notification-management_alarm-events", Seq: 17})
}

// A well-formed event is dispatched and acked once, exactly once.
func TestDispatchDeliversAndAcks(t *testing.T) {
	n := &fakeNotifier{}
	np := newTestProcessor(n)
	ack := &recordingAck{}

	np.dispatchOne(context.Background(), msgWith(testAlarmSubject, validEventBytes(t), 1, ack))

	assert.Equal(t, 1, n.calls, "notifier should be invoked once")
	assert.Equal(t, 1, ack.acked, "delivered event should be acked")
	if assert.Len(t, n.events, 1) {
		assert.Equal(t, "alarm-1", n.events[0].AlarmToken)
		assert.Equal(t, dmcontract.AlarmEventRaised, n.events[0].EventType)
	}
}

// A subject with no parseable tenant is a poison message: dropped (acked), never
// dispatched, so a tenant-less event can not be routed to a tenant's channels.
func TestDispatchDropsUnparseableTenant(t *testing.T) {
	n := &fakeNotifier{}
	np := newTestProcessor(n)
	ack := &recordingAck{}

	np.dispatchOne(context.Background(), msgWith("bogus", validEventBytes(t), 1, ack))

	assert.Equal(t, 0, n.calls, "notifier must not run without a tenant")
	assert.Equal(t, 1, ack.acked, "poison message should be dropped (acked)")
}

// An undecodable payload is a poison message: dropped (acked), never dispatched.
func TestDispatchDropsUndecodablePayload(t *testing.T) {
	n := &fakeNotifier{}
	np := newTestProcessor(n)
	ack := &recordingAck{}

	np.dispatchOne(context.Background(), msgWith(testAlarmSubject, []byte("not-a-proto"), 1, ack))

	assert.Equal(t, 0, n.calls, "notifier must not run on an undecodable event")
	assert.Equal(t, 1, ack.acked, "poison message should be dropped (acked)")
}

// A transient dispatch failure below the redelivery cap is left UNACKED for
// AckWait-paced redelivery (never an immediate nak that would burn MaxDeliver in ~1.4ms).
func TestDispatchLeavesTransientFailureUnacked(t *testing.T) {
	n := &fakeNotifier{err: errors.New("smtp timeout")}
	np := newTestProcessor(n)
	ack := &recordingAck{}

	np.dispatchOne(context.Background(), msgWith(testAlarmSubject, validEventBytes(t), 1, ack))

	assert.Equal(t, 1, n.calls)
	assert.Equal(t, 0, ack.acked, "a transient failure below the cap must be left unacked (AckWait retry), not acked")
}

// A dispatch failure that has exhausted the redelivery cap is given up on (acked)
// rather than looped forever.
func TestDispatchGivesUpAtMaxDeliver(t *testing.T) {
	n := &fakeNotifier{err: errors.New("smtp timeout")}
	np := newTestProcessor(n)
	ack := &recordingAck{}

	np.dispatchOne(context.Background(), msgWith(testAlarmSubject, validEventBytes(t), messaging.MaxDeliver, ack))

	assert.Equal(t, 1, n.calls)
	assert.Equal(t, 1, ack.acked, "an event past the redelivery cap should be given up (acked)")
}

// The LogNotifier is the always-succeeding baseline: it never fails, so it never
// triggers redelivery.
func TestLogNotifierNeverFails(t *testing.T) {
	ctx := core.WithTenant(context.Background(), "tenant1")
	err := NewLogNotifier().Notify(ctx, &dmcontract.AlarmStateChangeEvent{
		EventType:  dmcontract.AlarmEventRaised,
		AlarmToken: "alarm-1",
		Severity:   "CRITICAL",
		State:      "ACTIVE",
	})
	assert.Nil(t, err)
}

// deadRecorder captures what the arm writes so a test can read the letter back.
// 🔴 IT RECORDS THE CONTEXT'S TENANT. The real writer scopes the subject from the context
// and is fail-closed without one, so an arm handed the wrong context writes nothing and
// counts a loss — indistinguishable from success to a fake that ignores its context.
type deadRecorder struct {
	msgs    []messaging.Message
	tenants []string
	err     error
}

func (d *deadRecorder) WriteMessages(ctx context.Context, msgs ...messaging.Message) error {
	if d.err != nil {
		return d.err
	}
	tenant, _ := core.TenantFromContext(ctx)
	for range msgs {
		d.tenants = append(d.tenants, tenant)
	}
	d.msgs = append(d.msgs, msgs...)
	return nil
}

func processorWithDeadLetters(n Notifier, dead deadletter.Writer) *NotificationProcessor {
	np, _ := processorWithDeadLettersAndRegistry(n, dead)
	return np
}

// processorWithDeadLettersAndRegistry builds the processor the way main.go does: through
// NewNotificationProcessor, over a Microservice with a registry, with the sink from a
// dead-letter producer on that Microservice — so the loss counter can be read back by the
// name it EXPORTS under, the name the alert selects on.
//
// 🔴 THROUGH THE CONSTRUCTOR, NOT A STRUCT LITERAL. A literal sets the sink itself, so a
// constructor that dropped the one it was handed would leave every dead-letter test here
// green while the processor main.go builds dead-lettered nothing: a nil sink is the
// DISABLED shape by design, and it drops without a word.
func processorWithDeadLettersAndRegistry(n Notifier, dead deadletter.Writer) (*NotificationProcessor, *prometheus.Registry) {
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "notification-management"}
	reg := prometheus.NewRegistry()
	ms.UseMetricsRegistry(reg)
	np := NewNotificationProcessor(ms, nil, core.NewNoOpLifecycleCallbacks(), n,
		deadletter.NewProducer(ms).NewSink(dead), NewNotifyMetrics(ms))
	return np, reg
}

const notificationLost = "devicechain_notificationmanagement_dead_letter_lost_total"

// gatheredCounter reads a plain counter off reg by its full exported name.
func gatheredCounter(t *testing.T, reg *prometheus.Registry, name string) float64 {
	t.Helper()
	families, err := reg.Gather()
	if !assert.Nil(t, err) {
		return -1
	}
	for _, f := range families {
		if f.GetName() == name {
			return f.GetMetric()[0].GetCounter().GetValue()
		}
	}
	t.Fatalf("the registry exports no %s", name)
	return -1
}

func counterOf(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	var m dto.Metric
	assert.Nil(t, c.Write(&m))
	return m.GetCounter().GetValue()
}

// 🔴 THE ARM. An alarm that reached nobody used to end as a log line, and an alarm nobody
// was paged about is exactly the failure an operator most needs to be able to find.
func TestANotificationThatReachedNobodyIsDeadLettered(t *testing.T) {
	dead := &deadRecorder{}
	np, reg := processorWithDeadLettersAndRegistry(&fakeNotifier{err: errors.New("smtp is down")}, dead)
	ack := &recordingAck{}

	np.dispatchOne(context.Background(),
		msgWith(testAlarmSubject, validEventBytes(t), messaging.MaxDeliver, ack))

	if !assert.Len(t, dead.msgs, 1, "no dead letter was written for an alarm that reached nobody") {
		return
	}
	e, err := deadletter.Unmarshal(dead.msgs[0].Value)
	assert.Nil(t, err)
	assert.Equal(t, deadletter.KindNotification, e.Kind)
	assert.Equal(t, "notification-management", e.Source, "the letter must name the service that wrote it")
	assert.Equal(t, "alarm-1", e.Reference, "the letter must name the alarm nobody was paged about")
	assert.Equal(t, messaging.MaxDeliver, e.Attempts)
	assert.EqualValues(t, 17, e.Sequence, "the letter locates the original by its origin sequence")
	assert.Equal(t, "mdl.inst_alarm-events.inst_notification-management_alarm-events.17", dead.msgs[0].DedupID,
		"the letter must carry the id the max-delivery recorder derives for the same delivery")
	assert.Contains(t, e.Detail, "smtp is down", "the delivery error is what makes the letter diagnosable")
	assert.NotEmpty(t, e.Payload)
	assert.Equal(t, "tenant1", dead.tenants[0],
		"the letter was written under the wrong tenant; the real writer is fail-closed on it")
	// The ack still happens: at the cap no redelivery follows, so leaving it unacked
	// would strand the message rather than retry it.
	assert.Equal(t, 1, ack.acked)

	// 🔴 THE COUNTER PAIR READS THE SAME EITHER WAY ROUND unless something asserts it:
	// one says "recorded", the other says "gone", and the alert rests on the second.
	assert.Equal(t, float64(1), counterOf(t, np.deadLettered))
	assert.Equal(t, float64(0), gatheredCounter(t, reg, notificationLost))
}

// The other half of that pair: a letter that could not be written counts as LOST and NOT
// as written, or the alert that exists for this case never fires.
func TestANotificationThatCannotBeDeadLetteredCountsAsLost(t *testing.T) {
	dead := &deadRecorder{err: errors.New("broker is away")}
	np, reg := processorWithDeadLettersAndRegistry(&fakeNotifier{err: errors.New("smtp is down")}, dead)
	ack := &recordingAck{}

	np.dispatchOne(context.Background(),
		msgWith(testAlarmSubject, validEventBytes(t), messaging.MaxDeliver, ack))

	assert.Equal(t, float64(1), gatheredCounter(t, reg, notificationLost))
	assert.Equal(t, float64(0), counterOf(t, np.deadLettered))
	assert.Equal(t, 0, ack.acked, "a letter that was not written keeps its source for the max-delivery recorder")
}

// 🔴 AND NOT BELOW THE CAP — an alarm still being retried has not been given up on.
func TestANotificationBelowTheCapIsNotDeadLettered(t *testing.T) {
	dead := &deadRecorder{}
	np := processorWithDeadLetters(&fakeNotifier{err: errors.New("smtp is down")}, dead)
	ack := &recordingAck{}

	np.dispatchOne(context.Background(), msgWith(testAlarmSubject, validEventBytes(t), 1, ack))

	assert.Empty(t, dead.msgs, "an alarm still being retried was reported as given up on")
	assert.Equal(t, 0, ack.acked)
}

// 🔴 AN UNDECODABLE ENVELOPE STAYS A DROP. It is not work the platform accepted and failed
// to finish; filing it under the subject's tenant would attribute to them a message that
// was never demonstrably theirs.
func TestAnUndecodableAlarmIsNotDeadLettered(t *testing.T) {
	dead := &deadRecorder{}
	np := processorWithDeadLetters(&fakeNotifier{}, dead)
	ack := &recordingAck{}

	np.dispatchOne(context.Background(),
		msgWith(testAlarmSubject, []byte("not protobuf at all"), messaging.MaxDeliver, ack))

	assert.Empty(t, dead.msgs)
	assert.Equal(t, 1, ack.acked)
}

// A processor with no sink — the shape a deployment without the stream has, and the shape
// every other test in this file builds — must still drop rather than panic.
func TestANotificationDropsWithNoDeadLetterSink(t *testing.T) {
	np := newTestProcessor(&fakeNotifier{err: errors.New("smtp is down")})
	ack := &recordingAck{}
	np.dispatchOne(context.Background(),
		msgWith(testAlarmSubject, validEventBytes(t), messaging.MaxDeliver, ack))
	assert.Equal(t, 1, ack.acked)
}

// 🔴 A PURGED TENANT'S REFUSAL IS PERMANENT, AND THE PROCESSOR IS THE FUNNEL THAT SAYS SO.
//
// The ADR-077 erasure fence refuses this area's writes for a deleted tenant. That refusal
// arrives here as an ordinary error, which everything else on this path reads as
// transient: five redeliveries an AckWait apart, refused identically each time, and then a
// dead letter announcing an alarm that reached nobody — for a tenant there is nobody left
// to reach, and a fresh row about a tenant being erased.
//
// PolicyNotifier classifies this on the two paths where it knows the write it attempted.
// This check is what makes the disposition hold for whatever Notifier is behind the seam,
// and it is asserted BELOW the cap on purpose: at the cap the message is acked either way,
// so a test at NumDelivered == MaxDeliver could not tell the classification from the
// give-up branch.
func TestAPurgedTenantsNotificationIsDroppedNotRetried(t *testing.T) {
	dead := &deadRecorder{}
	np := processorWithDeadLetters(
		&fakeNotifier{err: fmt.Errorf("stamping cleared_at: %w (tenant %q)", rdb.ErrTenantPurged, "tenant1")},
		dead)
	ack := &recordingAck{}

	np.dispatchOne(context.Background(), msgWith(testAlarmSubject, validEventBytes(t), 1, ack))

	assert.Equal(t, 1, ack.acked,
		"a write the erasure fence refuses can never succeed on a later attempt; leaving it "+
			"unacked spends the whole redelivery budget to be refused identically five times")
	assert.Empty(t, dead.msgs,
		"a deleted tenant's alarm must not be dead-lettered: the letter would report a page "+
			"nobody could have received, and would write a new row about a tenant being erased")
}

// The counterweight, and the one that keeps the check above from being "ack everything":
// an ordinary transient failure at the same delivery count must still be left unacked.
func TestAnOrdinaryFailureIsStillLeftForRedelivery(t *testing.T) {
	dead := &deadRecorder{}
	np := processorWithDeadLetters(&fakeNotifier{err: errors.New("smtp is down")}, dead)
	ack := &recordingAck{}

	np.dispatchOne(context.Background(), msgWith(testAlarmSubject, validEventBytes(t), 1, ack))

	assert.Equal(t, 0, ack.acked, "a transient failure must be left unacked for AckWait-paced redelivery")
	assert.Empty(t, dead.msgs)
}

// An alarm event type this build does not know is not a notification anyone can send. Acking
// it after a WARN made it vanish; it now fails Notify and takes the ordinary AckWait-paced
// retry. It is NOT dead-lettered on the first delivery: during a rolling upgrade
// device-management may publish a type this notification-management has not been rolled to
// yet, the dead-letter stream cannot be replayed, and a type that is new would be lost for
// good instead of delayed. At the cap it is dead-lettered with reason unprocessable.
func TestAnUnknownAlarmEventTypeRetriesThenIsDeadLetteredAsUnprocessable(t *testing.T) {
	dead := &deadRecorder{}
	n := &PolicyNotifier{adapters: map[string]ChannelAdapter{}, attempts: 1, timeout: time.Second}
	np := processorWithDeadLetters(n, dead)

	bytes, err := dmproto.MarshalAlarmStateChangeEvent(&dmcontract.AlarmStateChangeEvent{
		EventType: "TELEPORTED", AlarmToken: "alarm-1", Severity: "CRITICAL",
		OccurredTime: time.Unix(1_700_000_000, 0).UTC(),
	})
	assert.NoError(t, err)

	early := &recordingAck{}
	np.dispatchOne(context.Background(), msgWith(testAlarmSubject, bytes, 1, early))
	assert.Equal(t, 0, early.acked, "a type this build does not know yet is left for redelivery")
	assert.Empty(t, dead.msgs, "and is not dead-lettered on the first delivery")

	last := &recordingAck{}
	np.dispatchOne(context.Background(), msgWith(testAlarmSubject, bytes, messaging.MaxDeliver, last))
	assert.Equal(t, 1, last.acked)
	if assert.Len(t, dead.msgs, 1, "at the cap it reaches the dead-letter stream, not vanishes") {
		env, err := deadletter.Unmarshal(dead.msgs[0].Value)
		assert.NoError(t, err)
		assert.Equal(t, deadletter.ReasonUnprocessable, env.Reason)
	}
}
