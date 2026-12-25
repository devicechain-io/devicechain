// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replayinput

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type joinReader struct{ msgs []messaging.Message }

func (r *joinReader) Read(context.Context) (messaging.Message, error) {
	if len(r.msgs) == 0 {
		return messaging.Message{}, io.EOF
	}
	m := r.msgs[0]
	r.msgs = r.msgs[1:]
	return m, nil
}
func (r *joinReader) Close() error { return nil }

// A replay sees a reading and the values stored after it as one, as live detection did, and never
// takes the stored values for a reading.
func TestComputedValuesRejoinTheirReading(t *testing.T) {
	start := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	event := func(at, stored time.Duration, incarnation uint64, computed bool, name string) messaging.Message {
		b, err := resolvedevent.MarshalResolvedEvent(&resolvedevent.ResolvedEvent{SourceDeviceToken: "d", DeviceIncarnation: incarnation,
			OccurredTime: start.Add(at), ProcessedTime: start.Add(at), EventType: eventtype.Measurement, Computed: computed,
			Payload: &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{
				OccurredTime: start.Add(at), Entries: []resolvedevent.ResolvedMeasurementEntry{{Name: name, Value: "1"}}}}}})
		require.NoError(t, err)
		return messaging.Message{Subject: "dc.acme.resolved-events", Value: b, AppendTime: start.Add(stored)}
	}
	msgs := []messaging.Message{
		event(0, 0, 1, false, "temp"),
		event(time.Second, time.Second, 1, false, "temp"),
		event(0, 9*time.Second, 2, true, "other"), // another device that had the token
		event(0, 10*time.Second, 1, true, "rise"),
		event(5*time.Minute, 5*time.Minute, 1, false, "temp"),
		event(time.Second, 5*time.Minute, 1, true, "rise"), // far too late to join
	}
	for _, join := range []bool{true, false} {
		var got [][]string
		counts, _, err := Scan(context.Background(), &joinReader{msgs}, Admission{Tenant: "acme", JoinComputed: join,
			Span: TimeRange{Start: start, End: start.Add(time.Hour)}}, func(_ messaging.Message, ev *resolvedevent.ResolvedEvent, _ bool) {
			var names []string
			for _, m := range ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries {
				names = append(names, m.Name)
			}
			got = append(got, names)
		})
		require.NoError(t, err)
		assert.Equal(t, 3, counts.Scanned)
		if join {
			assert.Equal(t, [][]string{{"temp", "rise"}, {"temp"}, {"temp"}}, got)
		} else {
			assert.Equal(t, [][]string{{"temp"}, {"temp"}, {"temp"}}, got)
		}
	}
}
