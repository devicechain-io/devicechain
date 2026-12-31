// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package averages computes calculated metrics that average over a time window, as
// window.avg(temp, "15m") does, from the resolved stream.
//
// Every reading carries the formulas it needs (ResolvedEvent.Averages), so nothing is looked up.
// The state is a pure function of the stream: Apply decides everything from the order of the
// messages and from their event and append times, never from the wall clock or the order of a map.
// The same messages applied live, or again after a snapshot, give the same averages and the same
// snapshot bytes.
//
// An average is exact or absent. Whatever takes a reading away (a limit, a snapshot that could
// not be used) holds the average back until that reading would have left the window anyway.
package averages

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/calcfield"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/proto"
)

// Limits bound what the windows hold. At a limit, a window that is already full keeps
// averaging (each reading replaces an expired one), a window that would have to grow loses its
// oldest reading, and a device without a window gets none.
type Limits struct {
	TenantReadings, PartitionReadings int
	// A window costs a few hundred bytes before its first reading, so the number of them is
	// bounded too: one reading each would otherwise buy as many windows as readings.
	TenantWindows, PartitionWindows int
}

// DefaultLimits is 4 MiB of readings for a tenant and 16 MiB for a partition. A partition at
// both of its limits saves about 30 MiB, the rest being the windows themselves.
var DefaultLimits = Limits{
	TenantReadings: 262_144, PartitionReadings: 1_048_576,
	TenantWindows: 32_768, PartitionWindows: 131_072,
}

const (
	sweepEvery  = time.Minute
	maxLength   = 24 * time.Hour // the longest window calcfield compiles
	maxCompiled = 1024
	// futureSkew is how far ahead of its arrival a reading may be dated (device-management's
	// maxEventFutureSkewSeconds). A larger setting comes with the readings.
	futureSkew = 5 * time.Minute
)

// seriesKey names one averaged series. The unit of measure and the physical unit are part of it,
// so a changed unit or a replaced device starts a new average instead of mixing two.
type seriesKey struct {
	Device      string
	Incarnation uint64
	Generation  uint64 // 1 + the unit generation, 0 when it is unknown
	Metric      string
	Unit        string // "=" + the unit of measure, "" when the metric has none
	Length      time.Duration
}

type window struct {
	*calcfield.AverageWindow
	// incomplete is the time up to which readings of this series may be missing. An average that
	// reaches back to it is held back.
	incomplete time.Time
}

// tenant holds one tenant's windows and what its usage view shows.
type tenant struct {
	windows    map[seriesKey]*window
	readings   int
	incomplete time.Time // the newest reading refused for lack of room
	counts     Counts
}

// Counts are readings that gave no average, since the tenant's windows were first used.
type Counts struct {
	Late      uint64 // older than the newest reading, inside the window: counts in later averages
	TooOld    uint64 // a full window old or more on arrival
	OverLimit uint64 // readings lost to a limit of one window or of the tenant
	NoRoom    uint64 // readings of a device that got no window
}

// Set is every window of one partition. It is owned by one goroutine.
type Set struct {
	limits   Limits
	tenants  map[string]*tenant
	readings int
	windows  int
	clock    time.Time // the newest append time applied
	swept    time.Time // the append time of the last sweep
	// lost asks the next message to set lostAt, the append time up to which readings of any series
	// may be missing. They may be dated up to skew later.
	lost   bool
	lostAt time.Time
	skew   time.Duration

	cache map[string]*compiled // nil for a definition that does not compile
}

// New is an empty set. lost says that earlier windows existed and are gone, so averages are held
// back until a full window has passed.
func New(limits Limits, lost bool) *Set {
	return &Set{limits: limits, tenants: map[string]*tenant{}, lost: lost, skew: futureSkew, cache: map[string]*compiled{}}
}

// Lose says that messages before the next one are gone, and their readings with them.
func (s *Set) Lose() { s.lost = true }

// Apply feeds one resolved event, appended to the stream at appended, and returns the values it
// gives, one entry per instant, oldest first. It also adds them to the event beside the readings
// they came from, so a rule reads an average like any other metric.
//
// The caller applies each message once and in stream order.
func (s *Set) Apply(tenantID string, ev *resolvedevent.ResolvedEvent, appended time.Time) []resolvedevent.ResolvedMeasurementsEntry {
	if len(ev.Averages) == 0 && s.windows == 0 && len(s.tenants) == 0 && !s.lost {
		return nil
	}
	s.advance(appended)
	payload, ok := ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
	if !ok || len(ev.Averages) == 0 {
		return nil
	}
	formulas := make([]*compiled, len(ev.Averages))
	for i, def := range ev.Averages {
		formulas[i] = s.formula(def)
		s.skew = max(s.skew, FutureSkew(def))
	}
	var out []resolvedevent.ResolvedMeasurementsEntry
	for _, instant := range byInstant(payload) {
		values := s.applyInstant(tenantID, ev, formulas, payload, instant)
		if len(values) > 0 {
			out = append(out, resolvedevent.ResolvedMeasurementsEntry{
				Entries: values, OccurredTime: payload.Entries[instant[0]].OccurredTime})
		}
	}
	return out
}

// byInstant groups the samples of a message by their time, oldest first and in message order
// within one instant. The members are indexes into the payload.
func byInstant(p *resolvedevent.ResolvedMeasurementsPayload) [][]int {
	order := make([]int, len(p.Entries))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return p.Entries[a].OccurredTime.Compare(p.Entries[b].OccurredTime)
	})
	var out [][]int
	for i := range order {
		if i > 0 && p.Entries[order[i]].OccurredTime.Equal(p.Entries[order[i-1]].OccurredTime) {
			out[len(out)-1] = append(out[len(out)-1], order[i])
			continue
		}
		out = append(out, []int{order[i]})
	}
	return out
}

type mean struct {
	key  seriesKey
	ok   bool
	mean float64
}

func (s *Set) applyInstant(tenantID string, ev *resolvedevent.ResolvedEvent, formulas []*compiled,
	payload *resolvedevent.ResolvedMeasurementsPayload, instant []int) []resolvedevent.ResolvedMeasurementEntry {
	at := payload.Entries[instant[0]].OccurredTime
	var means []mean // of this instant, so that formulas sharing a window add the reading once
	var out []resolvedevent.ResolvedMeasurementEntry
	for i, f := range formulas {
		if f == nil {
			continue
		}
		avg, _ := f.Window()
		def := ev.Averages[i]
		sample := f.env.Sample()
		// The sample that carries the averaged metric also gets the average.
		holder := fill(sample, def.Inputs, payload, instant, avg.Metric)
		value, usable := f.WindowValue(sample)
		if !usable {
			sample.Release()
			continue
		}
		key := keyOf(ev, def, avg)
		shared := slices.IndexFunc(means, func(m mean) bool { return m.key == key })
		if shared < 0 {
			shared = len(means)
			m, ok := s.add(tenantID, key, at, value)
			means = append(means, mean{key, ok, m})
		}
		if means[shared].ok {
			if r := f.EvalMean(sample, means[shared].mean); r.OK() {
				entry := derived(def, r.Value)
				out = append(out, entry)
				// Clip: the decoder may have cut the samples of a message from one array.
				payload.Entries[holder].Entries = append(slices.Clip(payload.Entries[holder].Entries), entry)
			}
		}
		sample.Release()
	}
	return out
}

// fill sets the formula's inputs from the samples of one instant, the first value of a name
// winning as it does when stored readings are averaged. It returns the sample that carries metric.
func fill(s *calcfield.Sample, inputs []*resolvedevent.PWindowAverage_Input,
	payload *resolvedevent.ResolvedMeasurementsPayload, instant []int, metric string) (holder int) {
	for _, in := range inputs {
	search:
		for _, i := range instant {
			for _, e := range payload.Entries[i].Entries {
				if e.Name == in.Key {
					_, _ = s.Set(e.Name, e.Value) // a value that does not parse is recorded on the sample
					if in.Key == metric {
						holder = i
					}
					break search
				}
			}
		}
	}
	return holder
}

func keyOf(ev *resolvedevent.ResolvedEvent, def *resolvedevent.PWindowAverage, avg calcfield.WindowAverage) seriesKey {
	k := seriesKey{Device: ev.SourceDeviceToken, Incarnation: ev.DeviceIncarnation, Metric: avg.Metric, Length: avg.Length}
	if ev.UnitGeneration != nil {
		k.Generation = *ev.UnitGeneration + 1
	}
	if def.MetricUnit != nil {
		k.Unit = "=" + *def.MetricUnit
	}
	return k
}

func derived(def *resolvedevent.PWindowAverage, value string) resolvedevent.ResolvedMeasurementEntry {
	classifier, dataType := def.Classifier, def.DataType
	e := resolvedevent.ResolvedMeasurementEntry{Name: def.Key, Value: value, Classifier: &classifier, DataType: &dataType, Derived: true}
	if def.Unit != nil {
		unit := *def.Unit
		e.Unit = &unit
	}
	return e
}

// add puts one reading into its window and returns the average, if there is one to show.
func (s *Set) add(tenantID string, key seriesKey, at time.Time, value float64) (float64, bool) {
	t := s.tenants[tenantID]
	if t == nil {
		t = &tenant{windows: map[seriesKey]*window{}}
		s.tenants[tenantID] = t
	}
	w := t.windows[key]
	full := t.readings >= s.limits.TenantReadings || s.readings >= s.limits.PartitionReadings
	if w == nil {
		if full || len(t.windows) >= s.limits.TenantWindows || s.windows >= s.limits.PartitionWindows {
			t.counts.NoRoom++
			t.incomplete = latest(t.incomplete, s.clock, at)
			return 0, false
		}
		w = &window{AverageWindow: calcfield.NewAverageWindow(key.Length), incomplete: t.incomplete}
		t.windows[key] = w
		s.windows++
	}
	before, had := w.Counters(), w.Len()
	mean, emit := w.AddWithin(at, value, full)
	after, grown := w.Counters(), w.Len()-had
	t.readings += grown
	s.readings += grown
	t.counts.Late += after.Late - before.Late
	t.counts.TooOld += after.TooOld - before.TooOld
	t.counts.OverLimit += after.OverLimit - before.OverLimit
	if !emit {
		return 0, false
	}
	// An upload of old readings fills the window but does not act: its averages are history that
	// a rule would take for the present.
	if !at.After(s.clock.Add(-key.Length)) {
		t.counts.TooOld++
		return 0, false
	}
	missing := latest(w.incomplete, s.lostAt.Add(s.skew))
	return mean, !missing.After(at.Add(-key.Length))
}

func latest(ts ...time.Time) time.Time {
	return slices.MaxFunc(ts, time.Time.Compare)
}

// advance moves the append clock and, at most once a minute of it, drops the windows that can no
// longer matter. An average is shown only for a reading newer than clock-Length, and covers
// readings newer than clock-2*Length: a window whose newest reading is older changes nothing, so
// dropping it cannot be seen in any average.
func (s *Set) advance(appended time.Time) {
	s.clock = latest(s.clock, appended.UTC())
	if s.lost {
		s.lost, s.lostAt = false, s.clock
	}
	if s.clock.Sub(s.swept) < sweepEvery {
		return
	}
	s.swept = s.clock
	for id, t := range s.tenants {
		for key, w := range t.windows {
			if !w.Newest().After(s.clock.Add(-2 * key.Length)) {
				s.drop(t, key, w)
			}
		}
		if len(t.windows) == 0 && !t.incomplete.After(s.clock.Add(-2*maxLength)) {
			delete(s.tenants, id)
		}
	}
}

func (s *Set) drop(t *tenant, key seriesKey, w *window) {
	delete(t.windows, key)
	t.readings -= w.Len()
	s.readings -= w.Len()
	s.windows--
}

// RemoveTenant forgets a tenant and reports whether it was known, with windows or without.
func (s *Set) RemoveTenant(id string) bool {
	t := s.tenants[id]
	if t == nil {
		return false
	}
	for key, w := range t.windows {
		s.drop(t, key, w)
	}
	delete(s.tenants, id)
	return true
}

// Usage is what one tenant holds.
type Usage struct {
	Readings, Windows int
	Counts
}

// Usage reports what a tenant holds and what gave it no average.
func (s *Set) Usage(id string) Usage {
	t := s.tenants[id]
	if t == nil {
		return Usage{}
	}
	return Usage{Readings: t.readings, Windows: len(t.windows), Counts: t.counts}
}

// TenantUsage is a value copy safe to hand to another goroutine.
type TenantUsage struct {
	Tenant string
	Usage
}

// AllUsage lists tenants by name, including those refused their first window.
func (s *Set) AllUsage() []TenantUsage {
	rows := make([]TenantUsage, 0, len(s.tenants))
	for _, id := range slices.Sorted(maps.Keys(s.tenants)) {
		rows = append(rows, TenantUsage{id, s.Usage(id)})
	}
	return rows
}

// formula compiles a definition once. The cache is only a cache: clearing it changes no average.
func (s *Set) formula(def *resolvedevent.PWindowAverage) *compiled {
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(def)
	if err != nil {
		return nil
	}
	if f, ok := s.cache[string(raw)]; ok {
		return f
	}
	if len(s.cache) >= maxCompiled {
		clear(s.cache)
	}
	f, err := compile(def)
	if err != nil {
		log.Warn().Err(err).Str("metric", def.Key).Msg("A published average cannot be computed by this release; its values are left out.")
	}
	s.cache[string(raw)] = f
	return f
}

type compiled struct {
	*calcfield.Formula
	env *calcfield.Env
}

// compile refuses a definition this release cannot compute. Its publish was checked by the same
// compiler, so a refusal gives no value rather than stopping the stream.
func compile(def *resolvedevent.PWindowAverage) (*compiled, error) {
	inputs := make([]calcfield.Input, 0, len(def.Inputs))
	for _, in := range def.Inputs {
		t, ok := calcfield.ParseType(in.DataType)
		if !ok {
			return nil, fmt.Errorf("input %q has data type %q", in.Key, in.DataType)
		}
		inputs = append(inputs, calcfield.Input{Key: in.Key, Type: t})
	}
	t, ok := calcfield.ParseType(def.DataType)
	if !ok {
		return nil, fmt.Errorf("data type %q cannot be calculated", def.DataType)
	}
	env, err := calcfield.NewEnv(inputs)
	if err != nil {
		return nil, err
	}
	f, err := env.Compile(calcfield.Definition{Key: def.Key, Expression: def.Expression, Type: t, Min: def.Min, Max: def.Max})
	if err != nil {
		return nil, err
	}
	if _, ok := f.Window(); !ok {
		return nil, errors.New("the formula has no time window")
	}
	return &compiled{f, env}, nil
}

// ReplayWindow uses the live compiler and cache to size a history scan.
func (s *Set) ReplayWindow(def *resolvedevent.PWindowAverage) calcfield.WindowAverage {
	if f := s.formula(def); f != nil {
		w, _ := f.Window()
		return w
	}
	return calcfield.WindowAverage{}
}

// FutureSkew is how far ahead of its arrival a reading with this average may be dated.
func FutureSkew(def *resolvedevent.PWindowAverage) time.Duration {
	return max(futureSkew, time.Duration(def.GetFutureSkewSeconds())*time.Second)
}
