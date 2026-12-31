// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replayinput

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/eventenvelope"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"google.golang.org/protobuf/proto"
)

type fakeReader struct {
	msgs []messaging.Message
	err  error
}

func (r *fakeReader) Read(context.Context) (messaging.Message, error) {
	if len(r.msgs) == 0 {
		if r.err != nil {
			return messaging.Message{}, r.err
		}
		return messaging.Message{}, io.EOF
	}
	m := r.msgs[0]
	r.msgs = r.msgs[1:]
	return m, nil
}
func (r *fakeReader) Close() error { return nil }

var at = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func message(t *testing.T, seq uint64, dev string) messaging.Message {
	t.Helper()
	b, e := resolvedevent.MarshalResolvedEvent(&resolvedevent.ResolvedEvent{Source: "test", SourceDeviceToken: dev, ProfileVersionToken: "p@1", OccurredTime: at, EventType: eventtype.Measurement, Payload: &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{OccurredTime: at, Entries: []resolvedevent.ResolvedMeasurementEntry{{Name: "temp", Value: "1"}}}}}})
	if e != nil {
		t.Fatal(e)
	}
	return messaging.Message{Subject: "dc.acme.resolved-events", StreamSeq: seq, Value: b}
}
func TestAdmissionCapsAndSequences(t *testing.T) {
	for _, tc := range []struct {
		name        string
		adm         Admission
		want        int
		stop        Stop
		first, last uint64
	}{
		{"all", Admission{}, 3, "", 2, 4},
		{"devices", Admission{Devices: map[string]bool{"a": true}}, 2, "", 2, 4},
		{"upper", Admission{UpperSeq: 2}, 1, StopUpperBound, 2, 3},
		{"read", Admission{MaxRead: 1}, 1, StopReadCap, 2, 3},
		{"scan", Admission{MaxScan: 1}, 1, StopScanCap, 2, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := tc.adm
			a.Tenant = "acme"
			a.Span = TimeRange{at.Add(-time.Minute), at.Add(time.Minute)}
			n := 0
			c, stop, e := Scan(context.Background(), &fakeReader{msgs: []messaging.Message{message(t, 2, "a"), message(t, 3, "b"), message(t, 4, "a")}}, a, func(messaging.Message, *resolvedevent.ResolvedEvent, bool) { n++ })
			if e != nil || stop != tc.stop || n != tc.want || c.Scanned != n || c.FirstSeq != tc.first || c.LastSeq != tc.last {
				t.Fatalf("%+v %s n=%d err=%v", c, stop, n, e)
			}
		})
	}
}
func TestCorruptionIsTenantScoped(t *testing.T) {
	bad := messaging.Message{Subject: "dc.acme.resolved-events", Value: []byte("bad"), StreamSeq: 1}
	env := bad
	env.StreamSeq = 2
	env.Headers = map[string]string{eventenvelope.HeaderName: eventenvelope.HeaderValue}
	other := bad
	other.StreamSeq = 3
	other.Subject = "dc.other.resolved-events"
	c, _, e := Scan(context.Background(), &fakeReader{msgs: []messaging.Message{bad, env, other}}, Admission{Tenant: "acme"}, func(messaging.Message, *resolvedevent.ResolvedEvent, bool) { t.Fatal("corrupt event visited") })
	if e != nil || c.Corrupt != 2 || c.Read != 3 || c.FirstSeq != 1 || c.LastSeq != 3 {
		t.Fatalf("%+v %v", c, e)
	}
}
func TestCancellationAndDeadline(t *testing.T) {
	for _, e := range []error{context.Canceled, context.DeadlineExceeded} {
		c, stop, err := Scan(context.Background(), &fakeReader{err: e}, Admission{}, nil)
		if c.Read != 0 {
			t.Fatal(c)
		}
		if errors.Is(e, context.Canceled) && !errors.Is(err, e) {
			t.Fatal(err)
		}
		if errors.Is(e, context.DeadlineExceeded) && (err != nil || stop != StopDeadline) {
			t.Fatalf("%v %v", stop, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := Scan(ctx, &fakeReader{}, Admission{}, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// historySource records the append-time boundary the reader would enforce.
type historySource struct {
	start, first time.Time
	msgs         []messaging.Message
	warm         bool
	skew         uint64 // carried by the readings alone, not by the given definitions
}

func (s *historySource) NewReplayReaderFromTime(_ string, start time.Time) (messaging.ReplayReader, time.Time, error) {
	s.start = start
	return &fakeReader{msgs: s.msgs}, s.first, nil
}

func replayMean(t *testing.T, s *historySource, value string) (Counts, []string) {
	t.Helper()
	def := &resolvedevent.PWindowAverage{Key: "mean", Expression: `window.avg(temp, "15m")`, DataType: "DOUBLE",
		Inputs: []*resolvedevent.PWindowAverage_Input{{Key: "temp", DataType: "DOUBLE"}}}
	m := message(t, 2, "a")
	ev, err := resolvedevent.UnmarshalResolvedEvent(m.Value)
	if err != nil {
		t.Fatal(err)
	}
	ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Value = value
	carried := proto.Clone(def).(*resolvedevent.PWindowAverage)
	carried.FutureSkewSeconds = &s.skew
	ev.Averages = []*resolvedevent.PWindowAverage{carried}
	m.Value, err = resolvedevent.MarshalResolvedEvent(ev)
	if err != nil {
		t.Fatal(err)
	}
	m.AppendTime = at
	if s.warm {
		ev.OccurredTime = at.Add(-time.Minute)
		ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].OccurredTime = ev.OccurredTime
		early := m
		early.StreamSeq, early.AppendTime = 1, ev.OccurredTime
		early.Value, err = resolvedevent.MarshalResolvedEvent(ev)
		if err != nil {
			t.Fatal(err)
		}
		s.msgs = append(s.msgs, early)
	}
	s.msgs = append(s.msgs, m)
	h := History{Source: s, Definitions: []*resolvedevent.PWindowAverage{def}, Admission: Admission{Tenant: "acme", Span: TimeRange{at, at.Add(time.Hour)}}}
	var values []string
	counts, stop, err := h.Replay(context.Background(), func() { values = nil }, func(_ messaging.Message, event *resolvedevent.ResolvedEvent, _ bool) {
		for _, e := range event.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries {
			if e.Name == "mean" {
				values = append(values, e.Value)
			}
		}
	})
	if err != nil || stop != "" {
		t.Fatalf("unexpected stop %s, err %v", stop, err)
	}
	return counts, values
}

func TestHistoryAverageStart(t *testing.T) {
	s := &historySource{}
	replayMean(t, s, "100")
	if !s.start.Equal(at.Add(-20 * time.Minute)) {
		t.Fatalf("opened at %v, want 15 minutes plus 5 minutes of skew", s.start)
	}
}

// A wider bound arrives with the readings: the scan starts again from its history.
func TestHistoryUsesTheSkewTheReadingsCarry(t *testing.T) {
	s := &historySource{skew: 1800}
	_, values := replayMean(t, s, "100")
	if !s.start.Equal(at.Add(-45*time.Minute)) || len(values) != 1 {
		t.Fatalf("opened at %v with %v, want 15 minutes plus 30 minutes of skew", s.start, values)
	}
}

func TestHistoryLeadInSkipsPlan(t *testing.T) {
	counts, _ := replayMean(t, &historySource{warm: true}, "40")
	if counts.Scanned != 1 || counts.Read != 2 {
		t.Fatalf("rule saw lead-in: %+v", counts)
	}
}

func TestHistoryApplyBeforePlan(t *testing.T) {
	_, values := replayMean(t, &historySource{}, "110")
	if len(values) != 1 {
		t.Fatalf("Plan received %v, want one average", values)
	}
}

func TestHistorySeparateRuns(t *testing.T) {
	replayMean(t, &historySource{}, "190")
	_, values := replayMean(t, &historySource{}, "30")
	if len(values) != 1 || values[0] != "30" {
		t.Fatalf("second run received %v, want only its own 30", values)
	}
}

func TestHistoryNoPartialAverage(t *testing.T) {
	counts, values := replayMean(t, &historySource{first: at.Add(-time.Minute)}, "110")
	if counts.AverageGap == "" || len(values) != 0 {
		t.Fatalf("short history: %q, averages %v", counts.AverageGap, values)
	}
}
