// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package averages

import (
	"fmt"
	"math/rand/v2"
	goruntime "runtime"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
)

var ten = time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

func minute(m int) time.Time { return ten.Add(time.Duration(m) * time.Minute) }

func average(key, expression string) *resolvedevent.PWindowAverage {
	return &resolvedevent.PWindowAverage{Key: key, Expression: expression, DataType: "DOUBLE", Classifier: 7,
		Unit: new("C"), MetricUnit: new("C"), Inputs: []*resolvedevent.PWindowAverage_Input{{Key: "temp", DataType: "DOUBLE"}}}
}

func sample(at time.Time, readings ...string) resolvedevent.ResolvedMeasurementsEntry {
	e := resolvedevent.ResolvedMeasurementsEntry{OccurredTime: at}
	for i := 0; i < len(readings); i += 2 {
		e.Entries = append(e.Entries, resolvedevent.ResolvedMeasurementEntry{Name: readings[i], Value: readings[i+1]})
	}
	return e
}

func event(device string, samples ...resolvedevent.ResolvedMeasurementsEntry) *resolvedevent.ResolvedEvent {
	return &resolvedevent.ResolvedEvent{SourceDeviceToken: device, DeviceIncarnation: 1,
		Averages: []*resolvedevent.PWindowAverage{average("mean", `window.avg(temp, "15m")`)},
		Payload:  &resolvedevent.ResolvedMeasurementsPayload{Entries: samples}}
}

// one feeds one temperature and gives the average, or "" for none.
func one(s *Set, tenant, device string, at, appended time.Time, value string) string {
	out := s.Apply(tenant, event(device, sample(at, "temp", value)), appended)
	if len(out) == 0 {
		return ""
	}
	return out[0].Entries[0].Value
}

// The worked example of the design: a gap for the battery message, a gap for the late reading,
// which then counts in the next averages.
func TestWorkedExample(t *testing.T) {
	s := New(DefaultLimits, false)
	for _, r := range []struct {
		at, appended int
		name, value  string
		want         string
	}{
		{0, 0, "temp", "20", "20"},
		{5, 5, "temp", "40", "30"},
		{7, 7, "battery", "3.1", ""},
		{3, 8, "temp", "0", ""},
		{10, 10, "temp", "20", "20"},
		{15, 15, "temp", "30", "22.5"},
	} {
		ev := event("d", sample(minute(r.at), r.name, r.value))
		out := s.Apply("acme", ev, minute(r.appended))
		entries := ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries
		if r.want == "" {
			require.Empty(t, out, "%+v", r)
			require.Len(t, entries, 1)
			continue
		}
		require.Len(t, out, 1, "%+v", r)
		require.Equal(t, minute(r.at), out[0].OccurredTime)
		got := out[0].Entries[0]
		require.Equal(t, r.want, got.Value, "%+v", r)
		require.True(t, got.Derived)
		require.Equal(t, []any{"mean", uint64(7), "C", "DOUBLE"}, []any{got.Name, *got.Classifier, *got.Unit, *got.DataType})
		require.Equal(t, got, entries[1], "a rule reads the average beside its reading")
	}
	require.Equal(t, Usage{Readings: 4, Windows: 1, Counts: Counts{Late: 1}}, s.Usage("acme"))
}

func TestAMessageIsReadOldestFirstAndByInstant(t *testing.T) {
	s := New(DefaultLimits, false)
	ev := event("d", sample(minute(2), "temp", "30"), sample(minute(0), "temp", "10"),
		sample(minute(1), "offset", "5"), sample(minute(1), "temp", "20"))
	shifted := average("shifted", `window.avg(temp, "15m") + offset`)
	shifted.Inputs = append(shifted.Inputs, &resolvedevent.PWindowAverage_Input{Key: "offset", DataType: "DOUBLE"})
	ev.Averages = append(ev.Averages, shifted)
	out := s.Apply("acme", ev, minute(2))
	require.Len(t, out, 3)
	require.Equal(t, "10", out[0].Entries[0].Value)
	require.Len(t, out[1].Entries, 2, "the two samples of one instant are one sample")
	require.Equal(t, "15", out[1].Entries[0].Value)
	require.Equal(t, "20", out[1].Entries[1].Value, "two formulas on one window add the reading once")
	require.Equal(t, "20", out[2].Entries[0].Value)
	require.Equal(t, 3, s.Usage("acme").Readings)
}

// Samples cut from one array keep their own readings when an average is added.
func TestAddingAnAverageLeavesTheNextSampleAlone(t *testing.T) {
	arena := []resolvedevent.ResolvedMeasurementEntry{{Name: "temp", Value: "10"}, {Name: "temp", Value: "20"}}
	ev := event("d")
	p := ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
	p.Entries = []resolvedevent.ResolvedMeasurementsEntry{{OccurredTime: minute(0), Entries: arena[:1]}, {OccurredTime: minute(1), Entries: arena[1:]}}
	out := New(DefaultLimits, false).Apply("acme", ev, minute(1))
	require.Equal(t, "15", out[1].Entries[0].Value)
	require.Equal(t, "20", p.Entries[1].Entries[0].Value)
}

func TestASeriesIsOneDeviceOneUnitOneMeasure(t *testing.T) {
	first := func(change func(*resolvedevent.ResolvedEvent)) string {
		s := New(DefaultLimits, false)
		one(s, "acme", "d", minute(0), minute(0), "10")
		ev := event("d", sample(minute(1), "temp", "30"))
		change(ev)
		return s.Apply("acme", ev, minute(1))[0].Entries[0].Value
	}
	require.Equal(t, "20", first(func(*resolvedevent.ResolvedEvent) {}), "control: the same series")
	for name, change := range map[string]func(*resolvedevent.ResolvedEvent){
		"unit of measure": func(e *resolvedevent.ResolvedEvent) { e.Averages[0].MetricUnit = new("F") },
		"no unit":         func(e *resolvedevent.ResolvedEvent) { e.Averages[0].MetricUnit = nil },
		"device":          func(e *resolvedevent.ResolvedEvent) { e.SourceDeviceToken = "e" },
		"recreated":       func(e *resolvedevent.ResolvedEvent) { e.DeviceIncarnation = 2 },
		"physical unit":   func(e *resolvedevent.ResolvedEvent) { e.UnitGeneration = new(uint64(0)) },
		"length":          func(e *resolvedevent.ResolvedEvent) { e.Averages[0].Expression = `window.avg(temp, "16m")` },
	} {
		require.Equal(t, "30", first(change), name)
	}
}

// A device that uploads hours of buffered readings fills its window from them, and only the
// readings of the last window length act.
func TestAnOldUploadFillsTheWindowWithoutActing(t *testing.T) {
	s := New(DefaultLimits, false)
	var samples []resolvedevent.ResolvedMeasurementsEntry
	for m := 0; m <= 40; m += 10 {
		samples = append(samples, sample(minute(m), "temp", fmt.Sprint(m)))
	}
	out := s.Apply("acme", event("d", samples...), minute(40))
	require.Len(t, out, 2)
	require.Equal(t, minute(30), out[0].OccurredTime)
	require.Equal(t, "25", out[0].Entries[0].Value, "the reading at 20 minutes counts though it did not act")
	require.EqualValues(t, 3, s.Usage("acme").TooOld)
}

func TestLimits(t *testing.T) {
	limits := Limits{TenantReadings: 3, PartitionReadings: 5, TenantWindows: 2, PartitionWindows: 3}
	t.Run("a full tenant", func(t *testing.T) {
		s := New(limits, false)
		for m, want := range []string{"0", "0.5", "1"} {
			require.Equal(t, want, one(s, "acme", "a", minute(m), minute(m), fmt.Sprint(m)))
		}
		require.Empty(t, one(s, "acme", "b", minute(3), minute(3), "9"), "a new device gets none")
		require.Equal(t, "9", one(s, "other", "b", minute(3), minute(3), "9"), "another tenant's room is its own")
		require.Empty(t, one(s, "acme", "a", minute(4), minute(4), "4"), "a window that would grow has a gap, not a wrong value")
		require.Equal(t, Usage{Readings: 3, Windows: 1, Counts: Counts{OverLimit: 1, NoRoom: 1}}, s.Usage("acme"))
		// The lost reading was at minute 0. Once it has expired the window is whole again.
		require.Equal(t, "6", one(s, "acme", "a", minute(16), minute(16), "12"), "(2+4+12)/3")
		require.Empty(t, one(s, "acme", "b", minute(17), minute(17), "5"), "its readings before the refusal are missing")
		require.Empty(t, one(s, "acme", "b", minute(18), minute(18), "7"))
	})
	t.Run("a refused device waits a whole window", func(t *testing.T) {
		s := New(Limits{TenantReadings: 9, PartitionReadings: 9, TenantWindows: 1, PartitionWindows: 9}, false)
		one(s, "acme", "a", minute(0), minute(0), "1")
		require.Empty(t, one(s, "acme", "b", minute(29), minute(29), "2"), "a holds the one window")
		require.Empty(t, one(s, "acme", "b", minute(32), minute(32), "3"), "a is gone, and the refused reading still counts")
		require.Equal(t, "4", one(s, "acme", "b", minute(44), minute(44), "5"))
	})
	t.Run("a full partition", func(t *testing.T) {
		s := New(limits, false)
		for i, tenant := range []string{"a", "b", "c"} {
			require.NotEmpty(t, one(s, tenant, "d", minute(i), minute(i), "1"))
		}
		require.Empty(t, one(s, "e", "d", minute(3), minute(3), "1"))
		require.EqualValues(t, 1, s.Usage("e").NoRoom)
		require.True(t, s.RemoveTenant("a"))
		require.True(t, s.RemoveTenant("e"), "known by its refusal only")
		require.False(t, s.RemoveTenant("e"))
		require.Equal(t, Usage{}, s.Usage("a"))
		require.NotEmpty(t, one(s, "f", "d", minute(4), minute(4), "1"), "the removed tenant's room is free")
	})
}

// A refused reading can be missed for as long as a late reading may still ask for it: a reading
// one window old whose own window reaches one more back.
func TestARefusalIsRememberedForTwoWindows(t *testing.T) {
	s := New(Limits{TenantReadings: 9, PartitionReadings: 9, TenantWindows: 9, PartitionWindows: 1}, false)
	day := func(device string, at, appended int, value string) string {
		ev := event(device, sample(minute(at), "temp", value))
		ev.Averages[0].Expression = `window.avg(temp, "24h")`
		out := s.Apply("acme", ev, minute(appended))
		if len(out) == 0 {
			return ""
		}
		return out[0].Entries[0].Value
	}
	require.NotEmpty(t, one(s, "other", "a", minute(0), minute(0), "1"))
	require.Empty(t, day("d", 0, 0, "0"), "the partition is full")
	require.Empty(t, day("d", 24*60-1, 24*60, "40"), "the refused 0 belongs in this mean")
}

// Windows whose devices went silent are dropped as the stream moves on.
func TestIdleWindowsAreDropped(t *testing.T) {
	s := New(DefaultLimits, false)
	one(s, "acme", "a", minute(0), minute(0), "1")
	quiet := event("x")
	quiet.Averages = nil
	s.Apply("acme", quiet, minute(29))
	require.Equal(t, 1, s.Usage("acme").Windows)
	s.Apply("acme", quiet, minute(31))
	require.Equal(t, Usage{}, s.Usage("acme"))
	require.Zero(t, s.readings+s.windows)
}

// Windows that were lost hold their averages back until none of the lost readings could count.
func TestLostWindowsHoldBack(t *testing.T) {
	s := New(DefaultLimits, true)
	require.Empty(t, one(s, "acme", "d", minute(0), minute(0), "10"))
	require.Empty(t, one(s, "acme", "d", minute(19), minute(19), "20"), "a lost reading may be dated 5 minutes ahead")
	require.Equal(t, "25", one(s, "acme", "d", minute(20), minute(20), "30"))
	// Messages are lost again, and the readings now tell of a wider setting.
	s.Lose()
	wide := func(m int) []resolvedevent.ResolvedMeasurementsEntry {
		ev := event("d", sample(minute(m), "temp", "30"))
		ev.Averages[0].FutureSkewSeconds = new(uint64(600))
		return s.Apply("acme", ev, minute(m))
	}
	require.Empty(t, wide(21), "the window was whole, but is not now")
	require.Empty(t, wide(45))
	require.Len(t, wide(46), 1)
}

func TestADefinitionThatDoesNotCompileGivesNothing(t *testing.T) {
	ev := event("d", sample(minute(0), "temp", "10"))
	ev.Averages = append(ev.Averages, average("bad", "nonsense("), average("plain", "temp + 1.0"))
	out := New(DefaultLimits, false).Apply("acme", ev, minute(0))
	require.Len(t, out[0].Entries, 1, "the good one still answers")
}

// traffic is a stream with everything that decides differently: several tenants at small limits,
// late and old readings, batches, silent devices, clock steps.
func traffic(n int) (tenants []string, events []func() *resolvedevent.ResolvedEvent, appended []time.Time) {
	r := rand.New(rand.NewPCG(1, 2))
	now := ten
	for range n {
		now = now.Add(time.Duration(r.IntN(120)) * time.Second)
		if r.IntN(200) == 0 {
			now = now.Add(time.Hour)
		}
		device := fmt.Sprint("d", r.IntN(12))
		var samples []resolvedevent.ResolvedMeasurementsEntry
		for range 1 + r.IntN(3) {
			samples = append(samples, sample(now.Add(-time.Duration(r.IntN(1800))*time.Second), "temp", fmt.Sprint(r.IntN(50))))
		}
		tenants = append(tenants, fmt.Sprint("t", r.IntN(3)))
		appended = append(appended, now)
		events = append(events, func() *resolvedevent.ResolvedEvent {
			e := event(device)
			var own []resolvedevent.ResolvedMeasurementsEntry
			for _, s := range samples {
				own = append(own, sample(s.OccurredTime, "temp", s.Entries[0].Value))
			}
			e.Payload = &resolvedevent.ResolvedMeasurementsPayload{Entries: own}
			e.Averages = append(e.Averages, average("hour", `window.avg(temp, "1h")`))
			return e
		})
	}
	return
}

// The same stream applied live, and again from a snapshot taken anywhere in it, gives the same
// averages and the same snapshot.
func TestReplayFromAnySnapshotIsIdentical(t *testing.T) {
	limits := Limits{TenantReadings: 60, PartitionReadings: 150, TenantWindows: 14, PartitionWindows: 36}
	const n = 1500
	tenants, events, appended := traffic(n)
	live := New(limits, false)
	outputs, snaps := make([]string, n), make([][]byte, n)
	shown := 0
	for i := range n {
		out := live.Apply(tenants[i], events[i](), appended[i])
		shown += len(out)
		outputs[i] = describe(out)
		b, err := live.Snapshot(uint64(i))
		require.NoError(t, err)
		snaps[i] = b
	}
	total := Counts{}
	for _, id := range []string{"t0", "t1", "t2"} {
		u := live.Usage(id)
		total.Late += u.Late
		total.TooOld += u.TooOld
		total.OverLimit += u.OverLimit
		total.NoRoom += u.NoRoom
	}
	require.NotZero(t, shown)
	require.True(t, total.Late > 0 && total.TooOld > 0 && total.OverLimit > 0 && total.NoRoom > 0, "the traffic missed a case: %+v", total)
	for from := 0; from < n-1; from += 61 {
		again, err := Restore(limits, snaps[from], uint64(from))
		require.NoError(t, err)
		for i := from + 1; i < n; i++ {
			require.Equal(t, outputs[i], describe(again.Apply(tenants[i], events[i](), appended[i])), "from %d, message %d", from, i)
		}
		b, err := again.Snapshot(n - 1)
		require.NoError(t, err)
		require.Equal(t, snaps[n-1], b, "from %d", from)
	}
}

// An average is exact or absent: whatever the limits took away, each one shown is the mean of
// every reading that had arrived for its window.
func TestEveryAverageShownIsExact(t *testing.T) {
	const n = 6000
	tenants, events, appended := traffic(n)
	s := New(Limits{TenantReadings: 60, PartitionReadings: 150, TenantWindows: 14, PartitionWindows: 36}, false)
	arrived := map[string]map[time.Time]map[string]float64{} // by device, instant and value
	checked := 0
	for i := range n {
		ev := events[i]()
		shown := map[string]string{}
		for _, e := range s.Apply(tenants[i], ev, appended[i]) {
			for _, v := range e.Entries {
				shown[e.OccurredTime.String()+v.Name] = v.Value
			}
		}
		device := tenants[i] + ev.SourceDeviceToken
		if arrived[device] == nil {
			arrived[device] = map[time.Time]map[string]float64{}
		}
		for _, instant := range byInstant(ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload)) {
			e := ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[instant[0]]
			value, err := strconv.ParseFloat(e.Entries[0].Value, 64)
			require.NoError(t, err)
			if arrived[device][e.OccurredTime] == nil {
				arrived[device][e.OccurredTime] = map[string]float64{}
			}
			arrived[device][e.OccurredTime][e.Entries[0].Value] = value
			for name, length := range map[string]time.Duration{"mean": 15 * time.Minute, "hour": time.Hour} {
				got, ok := shown[e.OccurredTime.String()+name]
				if !ok {
					continue
				}
				sum, count := 0.0, 0.0
				for at, values := range arrived[device] {
					if at.After(e.OccurredTime.Add(-length)) && !at.After(e.OccurredTime) {
						for _, v := range values {
							sum, count = sum+v, count+1
						}
					}
				}
				mean, err := strconv.ParseFloat(got, 64)
				require.NoError(t, err)
				require.InDelta(t, sum/count, mean, 1e-9, "message %d, %s at %s", i, name, e.OccurredTime)
				checked++
			}
		}
	}
	require.Greater(t, checked, 500)
}

func describe(out []resolvedevent.ResolvedMeasurementsEntry) (s string) {
	for _, e := range out {
		for _, v := range e.Entries {
			s += fmt.Sprintln(e.OccurredTime, v.Name, v.Value)
		}
	}
	return s
}

func TestRestoreRefusesWhatItCannotTrust(t *testing.T) {
	s := New(DefaultLimits, false)
	one(s, "acme", "d", minute(0), minute(0), "1")
	good, err := s.Snapshot(9)
	require.NoError(t, err)
	_, err = Restore(DefaultLimits, good, 9)
	require.NoError(t, err)
	_, err = Restore(DefaultLimits, good, 10)
	require.ErrorIs(t, err, ErrPosition)
	for n := range good {
		_, err = Restore(DefaultLimits, good[:n], 9)
		require.Error(t, err, "cut at %d", n)
	}
	_, err = Restore(DefaultLimits, append(good, 0), 9)
	require.Error(t, err)
}

// BenchmarkFullPartition reports what a partition at its limits costs: heap for each window,
// bytes and time for each checkpoint, and the time of one message.
func BenchmarkFullPartition(b *testing.B) {
	for _, c := range []struct{ windows, readings int }{{131_072, 1}, {131_072, 8}, {10_000, 100}, {1024, 1024}} {
		b.Run(fmt.Sprintf("%dx%d", c.windows, c.readings), func(b *testing.B) {
			var before, after goruntime.MemStats
			goruntime.GC()
			goruntime.ReadMemStats(&before)
			s := New(Limits{TenantReadings: 1 << 21, PartitionReadings: 1 << 21, TenantWindows: 1 << 21, PartitionWindows: 1 << 21}, false)
			for r := range c.readings {
				at := ten.Add(time.Duration(r) * 800 * time.Millisecond)
				for w := range c.windows {
					one(s, "acme", fmt.Sprint("device-", w), at, at, "21.375")
				}
			}
			goruntime.GC()
			goruntime.ReadMemStats(&after)
			require.Equal(b, Usage{Readings: c.windows * c.readings, Windows: c.windows}, s.Usage("acme"))
			b.Logf("heap: %d bytes for each window", (after.HeapAlloc-before.HeapAlloc)/uint64(c.windows))
			b.Run("snapshot", func(b *testing.B) {
				for b.Loop() {
					data, err := s.Snapshot(1)
					require.NoError(b, err)
					b.ReportMetric(float64(len(data))/(1<<20), "MiB")
				}
			})
			b.Run("message", func(b *testing.B) {
				at, i := ten.Add(14*time.Minute), 0
				for b.Loop() {
					i++
					one(s, "acme", fmt.Sprint("device-", i%c.windows), at.Add(time.Duration(i)), at, "21.375")
				}
			})
		})
	}
}
