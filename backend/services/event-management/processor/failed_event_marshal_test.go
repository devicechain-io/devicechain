// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	emtest "github.com/devicechain-io/dc-event-management/test"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/test/msgtest"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// The two ways an event-management failure is reported to the failed-events subject
// have to agree about what happens when the failure itself will not encode.
//
// 🔴 THEY DID NOT. OnFailedEvent marshals inside an if/else and publishes nothing on a
// marshal error; ProcessFailedEvent logged the error and FELL THROUGH, publishing a
// message whose Value was nil — an undecodable record with the reason in its key, which
// is strictly worse than no record, since the only signal a consumer receives is one it
// cannot parse.
//
// The branch is unreachable through the real encoder (PFailedEvent is all scalars, so
// proto.Marshal has nothing to reject), which is exactly why the bug survived: nothing
// could enter it. marshalFailedEvent exists as a seam so this test can.

// recordingWriter captures what is published rather than merely that something was.
//
// The shared MockMessageWriter cannot serve here: its WriteMessages calls Called() with
// no arguments, so a mock expectation can see that a publish happened and never what it
// carried. The defect under test is a publish whose BODY is nil, which is invisible to
// an assertion that only counts calls.
type recordingWriter struct {
	messages []messaging.Message
	// tenants is the tenant each message was published under (its context's), so a test can
	// see WHERE a report went as well as what it carried.
	tenants []string
}

func (w *recordingWriter) WriteMessages(ctx context.Context, msgs ...messaging.Message) error {
	tenant, _ := core.TenantFromContext(ctx)
	for range msgs {
		w.tenants = append(w.tenants, tenant)
	}
	w.messages = append(w.messages, msgs...)
	return nil
}

func (w *recordingWriter) WriteToDevice(_ context.Context, _ string, msgs ...messaging.Message) error {
	w.messages = append(w.messages, msgs...)
	return nil
}

func (w *recordingWriter) HandleResponse(error) {}

// newFailedEventProcessor builds a processor over a recording writer, isolated from the
// suite next door so the two cannot share a channel.
func newFailedEventProcessor(t *testing.T) (*EventPersistenceProcessor, *recordingWriter) {
	t.Helper()
	failed := &recordingWriter{}
	eproc := NewEventPersistenceProcessor(
		emtest.EventManagementMicroservice,
		new(msgtest.MockMessageReader),
		failed,
		core.NewNoOpLifecycleCallbacks(),
		new(emtest.MockApi),
		NewPersistMetrics(emtest.EventManagementMicroservice),
		// No tenant here is erased: the fence reads clear. The fence's own cases are in
		// TestAnErasedTenantsUnreadableEventIsNotArchived.
		WithInvalidEventFence(func(context.Context, string) error { return nil }))
	require.NoError(t, eproc.Initialize(context.Background()))
	// Initialize starts the writers; stop them so none outlives the test (see the suite's
	// TearDownTest). Refused, harmlessly, if the test already stopped the processor.
	t.Cleanup(func() { _ = eproc.Stop(context.Background()) })
	return eproc, failed
}

// failedItemForTest is one queued failure, ready to be drained by ProcessFailedEvent.
func failedItemForTest() failedItem {
	return failedItem{
		tenant: "tenant1",
		event: *resolvedevent.NewFailedEvent(uint(resolvedevent.FailureReason_Invalid), "event-management",
			"message could not be parsed", errors.New("boom"), []byte("payload")),
		correlationId: "corr-1",
		complete:      func(error) {},
	}
}

// A failure that will not encode publishes NOTHING. Publishing an empty record here is
// the defect, so the assertion is on the writer never being called at all.
func TestUnmarshalableFailedEventPublishesNothing(t *testing.T) {
	eproc, failed := newFailedEventProcessor(t)

	original := marshalFailedEvent
	marshalFailedEvent = func(*resolvedevent.FailedEvent) ([]byte, error) {
		return nil, errors.New("encoder refused the event")
	}
	t.Cleanup(func() { marshalFailedEvent = original })

	// The writer accepts anything it is given, so nothing but the code under test can
	// be the reason no message is recorded.
	eproc.failed <- failedItemForTest()
	eof := eproc.ProcessFailedEvent(context.Background())

	require.False(t, eof, "a handled failure is not the end of the stream")
	require.Empty(t, failed.messages,
		"an unencodable failure must publish nothing at all, not an empty record")
}

// The control, and it is the half that makes the test above mean something: with a
// working encoder the same path DOES publish, and publishes a non-empty payload. A fix
// that simply stopped publishing would pass the assertion above and fail here.
func TestEncodableFailedEventIsPublishedWithItsPayload(t *testing.T) {
	eproc, failed := newFailedEventProcessor(t)

	eproc.failed <- failedItemForTest()
	eof := eproc.ProcessFailedEvent(context.Background())

	require.False(t, eof)
	require.Len(t, failed.messages, 1, "an encodable failure must still be published")
	sent := failed.messages[0]
	require.NotEmpty(t, sent.Value, "a published failure must carry a decodable body")

	decoded, err := resolvedevent.UnmarshalFailedEvent(sent.Value)
	require.NoError(t, err, "what is published must decode as a failed event")
	require.Equal(t, "message could not be parsed", decoded.Message)
}

func TestPersistenceFailureProvenance(t *testing.T) {
	direct, unknown := resolvedevent.PrincipalKind_DEVICE_DIRECT, resolvedevent.PrincipalKind_UNKNOWN
	broker := resolvedevent.PrincipalKind_BROKER_TOPIC_ASSERTED
	for _, tc := range []struct {
		name        string
		reason      resolvedevent.FailureReason
		kind        *resolvedevent.PrincipalKind
		id          string
		incarnation uint64
		wantKind    resolvedevent.PrincipalKind
	}{
		{"deterministic", resolvedevent.FailureReason_Invalid, &direct, "verified", 72, direct},
		{"exhausted", resolvedevent.FailureReason_ApiCallFailed, &direct, "verified", 72, direct},
		{"token-only broker assertion", resolvedevent.FailureReason_ApiCallFailed, &broker, "", 72, broker},
		{"legacy authentication mode", resolvedevent.FailureReason_ApiCallFailed, &unknown, "", 72, unknown},
		{"missing incarnation", resolvedevent.FailureReason_ApiCallFailed, &direct, "verified", 0, unknown},
		{"older resolved writer", resolvedevent.FailureReason_ApiCallFailed, nil, "", 72, unknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eproc, writer := newFailedEventProcessor(t)
			now := time.Now()
			event := resolvedevent.ResolvedEvent{
				SourceDeviceToken: "verified", DeviceIncarnation: tc.incarnation,
				SenderPrincipalKind: tc.kind, SenderPrincipalId: tc.id,
				OccurredTime: now, ProcessedTime: now, EventType: eventtype.Measurement,
				Payload: &resolvedevent.ResolvedMeasurementsPayload{},
			}
			eproc.OnFailedEvent("tenant1", uint(tc.reason), event, errors.New("insert failed"), "", "", func(error) {})
			eproc.ProcessFailedEvent(context.Background())
			require.Len(t, writer.messages, 1)
			rec, err := ParseFailedRecord(writer.messages[0].Value)
			require.NoError(t, err)
			require.EqualValues(t, tc.reason, rec.Reason)
			if tc.kind == nil {
				require.Nil(t, rec.Provenance)
				return
			}
			require.NotNil(t, rec.Provenance)
			require.Equal(t, tc.wantKind, rec.Provenance.PrincipalKind)
			require.Equal(t, resolvedevent.FailureStage_PERSISTENCE, rec.Provenance.Stage)
			require.Equal(t, "tenant1", rec.Provenance.TenantId)
			require.Equal(t, "verified", rec.Provenance.TargetDeviceToken)
			require.Equal(t, tc.incarnation, rec.Provenance.TargetDeviceIncarnation)
			if tc.wantKind == broker {
				var row model.FailedEventRecord
				indexProvenance(&row, rec.Provenance, "tenant1")
				eligible, reason := resolvedevent.ReplayEligible(recordedReplayProvenance(row), resolvedevent.ReplayDevice{
					Token: "verified", Incarnation: 72,
				})
				require.False(t, eligible)
				require.Equal(t, resolvedevent.ReplayBrokerAsserted, reason)
			}
			if tc.wantKind == direct {
				require.Equal(t, "verified", rec.Provenance.PrincipalId)
				eligible, reason := resolvedevent.ReplayEligible(rec.Provenance, resolvedevent.ReplayDevice{Token: "verified", Incarnation: 73})
				require.False(t, eligible)
				require.Equal(t, resolvedevent.ReplayIncarnationMismatch, reason)
			} else {
				require.Empty(t, rec.Provenance.PrincipalId)
			}
		})
	}
}

func TestUnparseableResolvedPayloadCannotAuthenticateAFailure(t *testing.T) {
	eproc, writer := newFailedEventProcessor(t)
	direct := resolvedevent.PrincipalKind_DEVICE_DIRECT
	body, err := proto.Marshal(&resolvedevent.PResolvedEvent{
		SourceDeviceToken: "claimed", SenderPrincipalKind: &direct, SenderPrincipalId: "claimed", DeviceIncarnation: 72,
	})
	require.NoError(t, err)
	_, err = resolvedevent.UnmarshalResolvedEvent(body)
	require.Error(t, err, "the envelope has no required timestamps")
	eproc.OnInvalidEvent(err, messaging.Message{Subject: "inst.tenant1.resolved-events", Value: body}, func(error) {})
	eproc.ProcessFailedEvent(context.Background())
	require.Len(t, writer.messages, 1)
	rec, err := ParseFailedRecord(writer.messages[0].Value)
	require.NoError(t, err)
	require.NotNil(t, rec.Provenance)
	require.Equal(t, resolvedevent.FailureStage_FAILURE_STAGE_UNSPECIFIED, rec.Provenance.Stage)
	require.Equal(t, resolvedevent.PrincipalKind_UNKNOWN, rec.Provenance.GetPrincipalKind())
	require.Empty(t, rec.Provenance.TargetDeviceToken)
}
