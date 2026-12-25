// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package react

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/stretchr/testify/require"
)

type captureWriter struct {
	messaging.MessageWriter
	payloads [][]byte
}

func (w *captureWriter) WriteMessages(_ context.Context, msgs ...messaging.Message) error {
	for _, m := range msgs {
		w.payloads = append(w.payloads, m.Value)
	}
	return nil
}

type silentPublishMetrics struct{}

func (silentPublishMetrics) RecordFanout(int, int)                      {}
func (silentPublishMetrics) RecordDerivedPublished()                    {}
func (silentPublishMetrics) RecordDerivedRejected(runtime.RejectReason) {}
func (silentPublishMetrics) RecordWindowedMetric(string)                {}
func (silentPublishMetrics) RecordDerivedPublishAck(time.Duration)      {}

// From the engine to what command-delivery is asked: an absence with no known unit is dated by
// the reading that armed it, so one armed before a unit swap reads as before it although it
// fires after. command-delivery binds such a command only when the date is after the new unit
// went into service, and refuses one with no date on a replaced device.
func TestAbsenceCommandIsDatedByItsArmingReading(t *testing.T) {
	base := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	swapped := base.Add(5 * time.Minute)
	engineRules := []core.Rule{{ID: "acme/p@1/r1", Kind: core.Absence, Timeout: 9 * time.Minute}}
	reg := runtime.NewRuleRegistry([]runtime.ScopedRule{{Tenant: "acme", ProfileVersionToken: "p@1",
		Compiled: &rules.CompiledRule{ID: "acme/p@1/r1", Type: rules.TypeAbsence}}})
	rule := sendCmdRule("reboot", "")
	rule.Type = rules.TypeAbsence

	sent := func(received time.Time) time.Time {
		e := core.NewEngine(engineRules, time.Minute)
		key := core.SeriesKey{Rule: "acme/p@1/r1", Series: "device-1"}
		e.ProcessReceived(1, received, core.Receipt{Received: received, Stored: received},
			[]core.Event{{Seq: 1, Key: key, Time: received}})
		fired := received.Add(10 * time.Minute)
		e.Advance(fired)
		detections := e.Drain()
		require.Len(t, detections, 1)

		w := &captureWriter{}
		require.NoError(t, runtime.NewPublisher(w, reg, silentPublishMetrics{}).Publish(context.Background(), detections[0], fired))
		require.Len(t, w.payloads, 1)
		var ev runtime.DerivedEvent
		require.NoError(t, json.Unmarshal(w.payloads[0], &ev))
		ev.StampedAt = ev.TriggeredAt
		require.True(t, ev.StampedAt.After(swapped), "the absence fires after the swap either way")

		sink := &fakeSink{}
		d := NewDispatcher(fakeResolver{rule: rule, found: true}, sink, nil, nil, nil, newFakeMetrics())
		require.Equal(t, Done, d.Dispatch(context.Background(), ev).Outcome)
		require.Len(t, sink.sent, 1)
		return sink.sent[0].Cause.TriggeredAt
	}

	before, after := swapped.Add(-time.Second), swapped.Add(2*time.Minute)
	require.True(t, sent(before).Equal(before), "armed before the swap")
	require.True(t, sent(after).Equal(after), "armed by a reading received after it")
}
