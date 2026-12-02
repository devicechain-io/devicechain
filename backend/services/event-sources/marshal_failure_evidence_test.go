// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-event-sources/processor"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

// tenantRecordingWriter is a failed-decode stream that remembers the tenant each write was
// scoped to (the writer derives the subject from the context) and can be made to refuse.
type tenantRecordingWriter struct {
	capturingWriter
	tenants []string
	err     error
}

func (w *tenantRecordingWriter) WriteMessages(ctx context.Context, msgs ...messaging.Message) error {
	if w.err != nil {
		return w.err
	}
	tenant, _ := core.TenantFromContext(ctx)
	w.tenants = append(w.tenants, tenant)
	return w.capturingWriter.WriteMessages(ctx, msgs...)
}

// unmarshalable is an event whose protobuf marshal fails (invalid UTF-8 in a string field).
func unmarshalable() *model.UnresolvedEvent {
	return &model.UnresolvedEvent{Device: "bad\xffutf8", EventType: eventtype.Measurement}
}

func failedDecodeFixture(t *testing.T) *tenantRecordingWriter {
	t.Helper()
	sealingFixture(t)
	saved := FailedDecodeWriter
	t.Cleanup(func() { FailedDecodeWriter = saved })
	w := &tenantRecordingWriter{}
	FailedDecodeWriter = w
	return w
}

// A marshal failure is recorded on the failed-decode stream for the event's own tenant, with
// the original payload kept, and the HTTP answer stays the terminal one.
//
// GUARD: kills a builder that drops the event without recording it, one that records it under
// another tenant, and one that loses the payload.
func TestMarshalFailureIsRecordedOnFailedDecodeForItsTenant(t *testing.T) {
	w := failedDecodeFixture(t)
	failed := testutil.ToFloat64(FailedDecodeCounter.WithLabelValues("http"))

	err := onEventDecoded("http", "acme", unmarshalable(), &model.UnresolvedMeasurementsPayload{}, "")
	require.ErrorIs(t, err, processor.ErrEventNotBuilt, "recorded: the drop is terminal, not retryable")
	require.Len(t, w.sent, 1, "exactly one record")
	require.Equal(t, []string{"acme"}, w.tenants)
	require.Equal(t, []byte("http"), w.sent[0].Key)
	require.Contains(t, string(w.sent[0].Value), "bad", "the event as decoded is kept for diagnosis")
	require.Equal(t, failed+1, testutil.ToFloat64(FailedDecodeCounter.WithLabelValues("http")))
}

// Recording is part of building: the builder itself reports ok=false with no refusal once the
// evidence is durable, so a source settles the message nil only AFTER the record is written.
func TestBuilderSettlesOnlyAfterTheEvidenceIsDurable(t *testing.T) {
	w := failedDecodeFixture(t)
	ctx, _, ok := inboundEventMessage("gw", "acme", unmarshalable(), &model.UnresolvedMeasurementsPayload{}, "acme.1")
	require.False(t, ok)
	require.NoError(t, processor.BuildRefusal(ctx), "recorded evidence settles nil")
	require.Len(t, w.sent, 1, "the record was written before the builder answered")
}

// When the failed-decode stream is unavailable the drop is NOT terminal: the message is not
// settled nil, the error says the route is unavailable (so a final-delivery settler does not
// re-attempt it), and the HTTP answer is the retryable one.
func TestMarshalFailureWithUnavailableFailedDecodeIsNotSettled(t *testing.T) {
	w := failedDecodeFixture(t)
	w.err = errors.New("stream down")

	ctx, _, ok := inboundEventMessage("gw", "acme", unmarshalable(), &model.UnresolvedMeasurementsPayload{}, "acme.1")
	require.False(t, ok)
	refusal := processor.BuildRefusal(ctx)
	require.ErrorIs(t, refusal, processor.ErrDeadLetterUnavailable)
	require.ErrorIs(t, refusal, w.err)

	err := onEventDecoded("http", "acme", unmarshalable(), &model.UnresolvedMeasurementsPayload{}, "")
	require.Error(t, err)
	require.NotErrorIs(t, err, processor.ErrEventNotBuilt, "retryable, not the terminal 500")
	require.ErrorIs(t, err, processor.ErrDeadLetterUnavailable)

	require.Error(t, onIntegrationEventDecoded("http", "acme", unmarshalable(), &model.UnresolvedMeasurementsPayload{}, ""))
}

// A source's message is settled exactly once on each outcome: through the async publisher the
// recorded drop settles nil once, the unrecorded one settles its error once.
func TestMarshalFailureSettlesExactlyOnceThroughAPublisher(t *testing.T) {
	w := failedDecodeFixture(t)
	pub, err := processor.NewAsyncEventPublisher("ext", inboundEventMessage,
		processor.PublishHooks{Failed: func(string, error) {}, Backpressured: func(string) {}})
	require.NoError(t, err)

	var calls atomic.Int32
	var got error
	pub.Publish("ext", "acme", unmarshalable(), &model.UnresolvedMeasurementsPayload{}, "", func(e error) { calls.Add(1); got = e })
	require.EqualValues(t, 1, calls.Load())
	require.NoError(t, got)
	require.Len(t, w.sent, 1)

	w.err = errors.New("stream down")
	calls.Store(0)
	pub.Publish("ext", "acme", unmarshalable(), &model.UnresolvedMeasurementsPayload{}, "", func(e error) { calls.Add(1); got = e })
	require.EqualValues(t, 1, calls.Load())
	require.ErrorIs(t, got, processor.ErrDeadLetterUnavailable)
	require.Len(t, w.sent, 1, "nothing more was recorded")
}

// The device-uplink route records its own build failures (with the device's bytes), so the
// builder must not also record one there.
func TestDeviceUplinkRouteDoesNotRecordTwice(t *testing.T) {
	w := failedDecodeFixture(t)
	require.ErrorIs(t, onDeviceUplinkDecoded("http", "acme", unmarshalable(), &model.UnresolvedMeasurementsPayload{}, ""),
		processor.ErrEventNotBuilt)
	require.Empty(t, w.sent)
}
