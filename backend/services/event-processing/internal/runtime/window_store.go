// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"cmp"
	"container/list"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/calcfield"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/rs/zerolog/log"
)

// WindowBytesPerPartition is the most the windows of one partition may add to its snapshot. The
// snapshot is one database field, of at most 1 GiB, and is written at every checkpoint.
const WindowBytesPerPartition = 48 << 20

// DefaultWindowBytesPerTenant is a tenant's share of it when the operator sets none.
const DefaultWindowBytesPerTenant = 8 << 20

// windowIdle is how long after its last reading, in broker time, a device's windows are dropped.
const windowIdle = calcfield.MaxWindow

// WindowOverLimit is the outcome of a windowed metric for a device there was no room for.
const WindowOverLimit = "over_limit"

// WindowOutdated is the outcome for a reading from before the device's windows began: of an earlier
// unit, or of an older version of the profile.
const WindowOutdated = "outdated"

// rollbackAfter is how long a device must send nothing under a version before a reading under an
// older one starts its windows again. Until then that reading is taken for one still on its way
// when the newer version was published. After it, the profile was rolled back.
const rollbackAfter = 5 * time.Minute

// WindowStore computes calculated metrics with a time function as readings arrive, and keeps the
// windows they need.
//
// A reading's values are worked out from the readings that came before it in the stream, and added
// to it before any rule is planned. So every rule sees the reading once, on arrival, complete. What
// it holds is a function of the stream alone and is saved in the engine's snapshot, so a replay
// gives the same values. It belongs to the processor's loop. A nil store computes nothing.
type WindowStore struct {
	reg         *RuleRegistry
	tenantLimit int
	record      func(outcome string)
	late        func()

	devices  map[windowKey]*list.Element
	order    *list.List // of *deviceWindows, the one heard from longest ago first
	size     int
	byTenant map[string]int
	scratch  []calcfield.WindowState
}

// windowKey names one device. A device has one entry, whose incarnation, unit and version say whose
// readings it holds (against).
type windowKey struct{ tenant, device string }

// deviceWindows is one device's windows, as they are held and as they are saved.
type deviceWindows struct {
	Rule        string `json:"rule"`               // the version's entry
	Formulas    string `json:"formulas,omitempty"` // Windowed.digest; none while the version has no time function
	Device      string `json:"device"`
	Incarnation uint64 `json:"incarnation"`
	Unit        uint64 `json:"unit,omitempty"` // the physical unit's generation
	Seen        int64  `json:"seen"`           // broker time of the last reading, in ns
	Size        int    `json:"size"`           // reserved for it, whatever it takes now
	Kept        []byte `json:"kept"`           // calcfield.Windows.Append
	tenant      string
}

func (d *deviceWindows) key() windowKey { return windowKey{d.tenant, d.Device} }

// NewWindowStore builds an empty store. record counts each formula's outcome and late a reading
// that was too old for a window.
func NewWindowStore(reg *RuleRegistry, tenantLimit int, record func(outcome string), late func()) *WindowStore {
	if tenantLimit <= 0 {
		tenantLimit = DefaultWindowBytesPerTenant
	}
	return &WindowStore{reg: reg, tenantLimit: tenantLimit, record: record, late: late,
		devices: map[windowKey]*list.Element{}, order: list.New(), byTenant: map[string]int{}}
}

// ComputedOutput is one event to write to resolved-events.
type ComputedOutput struct {
	Rule, Tenant, DedupID string
	Payload               []byte
}

// Apply adds to each measurement sample of ev the values of its profile version's metrics with a
// time function. It returns those values as the event they are stored as, or nil when there are
// none. appended is the broker's time of the message.
//
// An event no formula reads still says which unit and version the device has now, so a device that
// has windows is looked up for it.
func (s *WindowStore) Apply(tenant string, ev *resolvedevent.ResolvedEvent, appended time.Time) *ComputedOutput {
	if s == nil {
		return nil
	}
	sr := s.reg.windowedFor(tenant, ev.ProfileVersionToken)
	if sr == nil && s.byTenant[tenant] == 0 {
		return nil
	}
	p, ok := ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
	if sr == nil || !ok || !slices.ContainsFunc(p.Entries, sr.Windowed.reads) {
		if s.devices[windowKey{tenant, ev.SourceDeviceToken}] != nil {
			s.device(tenant, ev, sr, appended)
		}
		return nil
	}
	w := sr.Windowed
	d, state, none := s.device(tenant, ev, sr, appended)
	if d == nil {
		for range w.metas {
			s.record(none)
		}
		return nil
	}
	samples := slices.Clone(p.Entries)
	var computed []resolvedevent.ResolvedMeasurementsEntry
	for _, r := range readingsOf(p.Entries) {
		sample, at := r.sample, r.sample.OccurredTime
		if !w.reads(sample) {
			continue
		}
		if w.windows.Add(state, at, func(metric string) (string, bool) {
			for j := range sample.Entries {
				if sample.Entries[j].Name == metric {
					return sample.Entries[j].Value, true
				}
			}
			return "", false
		}) {
			s.late()
		}
		if values := w.values(sample.Entries, w.windows.Values(state, at), s.record); len(values) > 0 {
			// On the reading's first entry, as the values calculated from one reading alone are.
			samples[r.first].Entries = append(slices.Clip(samples[r.first].Entries), values...)
			computed = append(computed, resolvedevent.ResolvedMeasurementsEntry{Entries: values, OccurredTime: at})
		}
	}
	d.Kept = w.windows.Append(d.Kept[:0], state)
	if len(computed) == 0 {
		return nil
	}
	out, err := computedOutput(sr, ev, computed)
	if err != nil {
		log.Error().Err(err).Str("rule", sr.id()).Msg("The values of calculated metrics with a time function could not be written as an event.")
	}
	ev.Payload = &resolvedevent.ResolvedMeasurementsPayload{Entries: samples}
	return out
}

// readingOf is one reading of a message: everything it carries for one instant, however the device
// split that into entries, with the first value of a metric it carries twice. first is the first of
// those entries.
type readingOf struct {
	first  int
	sample resolvedevent.ResolvedMeasurementsEntry
}

func readingsOf(entries []resolvedevent.ResolvedMeasurementsEntry) []readingOf {
	out := make([]readingOf, 0, len(entries))
	var at map[int64]int
	if len(entries) > 1 {
		at = make(map[int64]int, len(entries))
	}
	for i, e := range entries {
		if n, ok := at[e.OccurredTime.UnixNano()]; ok {
			all := slices.Clip(out[n].sample.Entries)
			for _, m := range e.Entries {
				if !slices.ContainsFunc(all, func(h resolvedevent.ResolvedMeasurementEntry) bool { return h.Name == m.Name }) {
					all = append(all, m)
				}
			}
			out[n].sample.Entries = all
			continue
		}
		if at != nil {
			at[e.OccurredTime.UnixNano()] = len(out)
		}
		out = append(out, readingOf{i, e})
	}
	return out
}

// LeadIn is the longest window the version's metrics read. A replay that starts that much earlier
// has them filled as they were.
func (s *WindowStore) LeadIn(tenant, version string) time.Duration {
	var longest time.Duration
	if sr := s.reg.windowedFor(tenant, version); sr != nil {
		for _, w := range calcfield.ProfileWindows(sr.Windowed.plan.Formulas()) {
			longest = max(longest, w.Length)
		}
	}
	return longest
}

// computedOutput is the event the values are stored as. It carries the reading's own times, and an
// identity made from the reading's, so a replay writes the same event and it is stored once.
func computedOutput(sr *ScopedRule, ev *resolvedevent.ResolvedEvent, computed []resolvedevent.ResolvedMeasurementsEntry) (*ComputedOutput, error) {
	source, err := EventIdentity(sr.Tenant, ev)
	if err != nil {
		return nil, err
	}
	id := fmt.Sprintf("calc:%d:%s", ev.DeviceIncarnation, hex.EncodeToString(source[:]))
	cp := *ev
	cp.EventType, cp.AltId, cp.Computed = eventtype.Measurement, &id, true
	cp.Payload = &resolvedevent.ResolvedMeasurementsPayload{Entries: computed}
	payload, err := resolvedevent.MarshalResolvedEvent(&cp)
	if err != nil {
		return nil, err
	}
	return &ComputedOutput{Rule: sr.id(), Tenant: sr.Tenant, DedupID: id, Payload: payload}, nil
}

// device finds the device's windows, or makes room for them, and reads them. Without them it says
// why. A device already held always keeps its place. sr is nil when the version has no time
// function: the entry then only remembers the unit and the version.
func (s *WindowStore) device(tenant string, ev *resolvedevent.ResolvedEvent, sr *ScopedRule, appended time.Time) (*deviceWindows, []calcfield.WindowState, string) {
	now := appended.UnixNano()
	if appended.IsZero() {
		now = 0
	}
	if last := s.order.Back(); last != nil {
		now = max(now, last.Value.(*deviceWindows).Seen)
	}
	for e := s.order.Front(); e != nil && e.Value.(*deviceWindows).Seen < now-int64(windowIdle); e = s.order.Front() {
		s.remove(e)
	}
	next := &deviceWindows{Rule: PublishedRuleID(tenant, ev.ProfileVersionToken, dmcontract.WindowedMetricsToken),
		Device: ev.SourceDeviceToken, Incarnation: ev.DeviceIncarnation, Seen: now, tenant: tenant}
	var w *Windowed
	if sr != nil {
		w, next.Formulas = sr.Windowed, sr.Windowed.digest
	}
	if ev.UnitGeneration != nil {
		next.Unit = *ev.UnitGeneration
	}
	e := s.devices[next.key()]
	if e != nil {
		d := e.Value.(*deviceWindows)
		if ev.UnitGeneration == nil && d.Incarnation == next.Incarnation {
			next.Unit = d.Unit // the reading does not say
		}
		switch d.against(next) {
		case -1:
			return nil, nil, WindowOutdated
		case 0:
			if state, err := s.decode(w, d.Kept); err == nil {
				d.Seen = now
				s.order.MoveToBack(e)
				return d, state, ""
			}
		}
		s.remove(e)
	}
	next.reserve(w)
	if s.size+next.Size > WindowBytesPerPartition || s.byTenant[tenant]+next.Size > s.tenantLimit {
		if e != nil { // no room for the newer version's windows: only remember that it is the newer one
			next.Formulas = ""
			next.reserve(nil)
			s.insert(next)
		}
		return nil, nil, WindowOverLimit
	}
	s.insert(next)
	state, _ := s.decode(w, nil)
	return next, state, ""
}

// against says whether a reading belongs to what is kept (0), begins it again (1), or comes from
// before it (-1), as one still on its way does when a unit is replaced or a version published.
func (d *deviceWindows) against(next *deviceWindows) int {
	if c := cmp.Or(cmp.Compare(next.Incarnation, d.Incarnation), cmp.Compare(next.Unit, d.Unit)); c != 0 {
		return c
	}
	if next.Rule == d.Rule {
		if next.Formulas != "" && next.Formulas != d.Formulas {
			return 1 // the profile was deleted and made again, and has reached the same version
		}
		return 0
	}
	profile, version := profileVersion(d.Rule)
	nextProfile, nextVersion := profileVersion(next.Rule)
	if profile == nextProfile && nextVersion < version && next.Seen-d.Seen <= int64(rollbackAfter) {
		return -1
	}
	return 1
}

// profileVersion splits the version out of an entry's id, "tenant/profile@7/key".
func profileVersion(rule string) (profile string, version int) {
	profile, rest, _ := strings.Cut(rule, "@")
	number, _, _ := strings.Cut(rest, tenantSep)
	version, _ = strconv.Atoi(number)
	return profile, version
}

// reserve sets the size: the most the device can add to the snapshot.
func (d *deviceWindows) reserve(w *Windowed) {
	largest := *d
	largest.Seen, largest.Size, largest.Kept = math.MinInt64, math.MaxInt32, []byte{}
	empty, _ := json.Marshal(largest)
	d.Size = len(empty) + len(",")
	if w != nil {
		d.Size += base64.StdEncoding.EncodedLen(w.windows.MaxSize())
	}
}

func (s *WindowStore) insert(d *deviceWindows) {
	s.devices[d.key()] = s.order.PushBack(d)
	s.size += d.Size
	s.byTenant[d.tenant] += d.Size
}

func (s *WindowStore) remove(e *list.Element) {
	d := s.order.Remove(e).(*deviceWindows)
	delete(s.devices, d.key())
	s.size -= d.Size
	if s.byTenant[d.tenant] -= d.Size; s.byTenant[d.tenant] == 0 {
		delete(s.byTenant, d.tenant)
	}
}

// decode reads a device's windows into memory the store keeps for it, valid until the next call.
func (s *WindowStore) decode(w *Windowed, kept []byte) ([]calcfield.WindowState, error) {
	if w == nil {
		return nil, nil
	}
	n := len(w.windows.New())
	for len(s.scratch) < n {
		s.scratch = append(s.scratch, nil)
	}
	state := s.scratch[:n]
	if len(kept) > 0 {
		return state, w.windows.Decode(kept, state)
	}
	for i := range state {
		state[i] = state[i][:0]
	}
	return state, nil
}

// RemoveMatching drops the windows kept for every matching entry id.
func (s *WindowStore) RemoveMatching(match func(rule string) bool) int {
	if s == nil {
		return 0
	}
	n := 0
	for e := s.order.Front(); e != nil; {
		next := e.Next()
		if match(e.Value.(*deviceWindows).Rule) {
			s.remove(e)
			n++
		}
		e = next
	}
	return n
}

// DropSeries is Engine.DropSeries for the windows. No alarm is raised here, so only a predicate
// that drops everything of a device drops anything.
func (s *WindowStore) DropSeries(tenant, device string, stale func(rule string, raisedAt time.Time, raised bool) bool) int {
	if s == nil {
		return 0
	}
	e := s.devices[windowKey{tenant, device}]
	if e == nil || !stale(e.Value.(*deviceWindows).Rule, time.Time{}, false) {
		return 0
	}
	s.remove(e)
	return 1
}

// Devices calls visit for every device whose windows are kept.
func (s *WindowStore) Devices(visit func(tenant, device string)) {
	if s == nil {
		return
	}
	for key := range s.devices {
		visit(key.tenant, key.device)
	}
}

// windowSection is the store's key in the engine's snapshot. A snapshot of an instance that uses
// no time function does not have it, and an engine that does not know it ignores it.
const windowSection = "windows"

type windowSnapshot struct {
	Version int              `json:"v"`
	Devices []*deviceWindows `json:"devices"` // in the order they were last heard from
}

const windowSnapshotVersion = 1

// AppendSnapshot adds the windows to the engine's snapshot. With none it returns engine itself.
func (s *WindowStore) AppendSnapshot(engine []byte) ([]byte, error) {
	if s == nil || s.order.Len() == 0 {
		return engine, nil
	}
	if len(engine) < 2 || engine[0] != '{' || engine[len(engine)-1] != '}' {
		return nil, errors.New("the engine's snapshot is not a JSON object")
	}
	snap := windowSnapshot{Version: windowSnapshotVersion, Devices: make([]*deviceWindows, 0, s.order.Len())}
	for e := s.order.Front(); e != nil; e = e.Next() {
		snap.Devices = append(snap.Devices, e.Value.(*deviceWindows))
	}
	section, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	comma := ","
	if len(engine) == 2 {
		comma = ""
	}
	return slices.Concat(engine[:len(engine)-1], []byte(comma+`"`+windowSection+`":`), section, []byte("}")), nil
}

// Restore loads the windows from a snapshot AppendSnapshot wrote. It drops none: this process may
// not have read the newest rules yet. Each entry is judged when its device's next reading arrives,
// and counts against the limits until then or until it is idle.
func (s *WindowStore) Restore(snapshot []byte) error {
	var outer struct {
		Windows *windowSnapshot `json:"windows"`
	}
	if err := json.Unmarshal(snapshot, &outer); err != nil || outer.Windows == nil {
		return err
	}
	if v := outer.Windows.Version; v != windowSnapshotVersion {
		return fmt.Errorf("windows of format %d in the snapshot, want %d", v, windowSnapshotVersion)
	}
	for _, d := range outer.Windows.Devices {
		var ok bool
		if d.tenant, ok = RuleTenant(d.Rule); ok {
			s.insert(d)
		}
	}
	return nil
}
