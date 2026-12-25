// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"bytes"
	"container/list"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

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

// windowKey names one device. The incarnation keeps a device created again under a deleted one's
// token apart from it.
type windowKey struct {
	tenant, device string
	incarnation    uint64
}

type deviceWindows struct {
	key  windowKey
	rule string // the version's entry: a device that moves to another version starts again
	seen int64  // broker time of the last reading, in ns
	kept []byte // calcfield.Windows.Append
	size int    // reserved for it, whatever kept takes now
}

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
func (s *WindowStore) Apply(tenant string, ev *resolvedevent.ResolvedEvent, appended time.Time) *ComputedOutput {
	if s == nil {
		return nil
	}
	sr := s.reg.windowedFor(tenant, ev.ProfileVersionToken)
	if sr == nil {
		return nil
	}
	p, ok := ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
	if !ok || !slices.ContainsFunc(p.Entries, sr.Windowed.reads) {
		return nil
	}
	w := sr.Windowed
	d := s.device(windowKey{tenant, ev.SourceDeviceToken, ev.DeviceIncarnation}, sr, appended)
	if d == nil {
		for range w.metas {
			s.record(WindowOverLimit)
		}
		return nil
	}
	state := s.decode(w, d.kept)
	samples := make([]resolvedevent.ResolvedMeasurementsEntry, len(p.Entries))
	var computed []resolvedevent.ResolvedMeasurementsEntry
	for i, sample := range p.Entries {
		samples[i] = sample
		if !w.reads(sample) {
			continue
		}
		if w.windows.Add(state, sample.OccurredTime, func(metric string) (string, bool) {
			for j := range sample.Entries {
				if sample.Entries[j].Name == metric {
					return sample.Entries[j].Value, true
				}
			}
			return "", false
		}) {
			s.late()
		}
		values := w.values(sample.Entries, w.windows.Values(state, sample.OccurredTime), s.record)
		if len(values) > 0 {
			samples[i].Entries = append(slices.Clip(sample.Entries), values...)
			computed = append(computed, resolvedevent.ResolvedMeasurementsEntry{Entries: values, OccurredTime: sample.OccurredTime})
		}
	}
	d.kept = w.windows.Append(d.kept[:0], state)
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

// device finds the device's windows, or makes room for them. It is nil when there is none. A
// device already held always keeps its place.
func (s *WindowStore) device(key windowKey, sr *ScopedRule, appended time.Time) *deviceWindows {
	now := appended.UnixNano()
	if appended.IsZero() {
		now = 0
	}
	if last := s.order.Back(); last != nil {
		now = max(now, last.Value.(*deviceWindows).seen)
	}
	for e := s.order.Front(); e != nil && e.Value.(*deviceWindows).seen < now-int64(windowIdle); e = s.order.Front() {
		s.remove(e)
	}
	if e := s.devices[key]; e != nil {
		d := e.Value.(*deviceWindows)
		if d.rule == sr.id() {
			d.seen = now
			s.order.MoveToBack(e)
			return d
		}
		s.remove(e)
	}
	d := &deviceWindows{key: key, rule: sr.id(), seen: now, size: reserved(key, sr)}
	if s.size+d.size > WindowBytesPerPartition || s.byTenant[key.tenant]+d.size > s.tenantLimit {
		return nil
	}
	s.insert(d)
	return d
}

// reserved is the most a device can add to the snapshot: its entry in base64, with the name of its
// version, which others may share.
func reserved(key windowKey, sr *ScopedRule) int {
	const numbers = 6 * binary.MaxVarintLen64
	return (sr.Windowed.windows.MaxSize() + len(sr.id()) + len(key.tenant) + len(key.device) + numbers) * 4 / 3
}

func (s *WindowStore) insert(d *deviceWindows) {
	s.devices[d.key] = s.order.PushBack(d)
	s.size += d.size
	s.byTenant[d.key.tenant] += d.size
}

func (s *WindowStore) remove(e *list.Element) {
	d := s.order.Remove(e).(*deviceWindows)
	delete(s.devices, d.key)
	s.size -= d.size
	if s.byTenant[d.key.tenant] -= d.size; s.byTenant[d.key.tenant] == 0 {
		delete(s.byTenant, d.key.tenant)
	}
}

// decode reads a device's windows into memory the store keeps for it, valid until the next call.
func (s *WindowStore) decode(w *Windowed, kept []byte) []calcfield.WindowState {
	n := len(w.windows.New())
	for len(s.scratch) < n {
		s.scratch = append(s.scratch, nil)
	}
	state := s.scratch[:n]
	if len(kept) == 0 {
		for i := range state {
			state[i] = state[i][:0]
		}
	} else if err := w.windows.Decode(kept, state); err != nil {
		panic(err) // written by Append, or checked by Restore, for these same functions
	}
	return state
}

// RemoveMatching drops the windows kept for every matching entry id.
func (s *WindowStore) RemoveMatching(match func(rule string) bool) int {
	return s.removeWhere(func(d *deviceWindows) bool { return match(d.rule) })
}

// DropSeries is Engine.DropSeries for the windows. No alarm is raised here, so only a predicate
// that drops everything of a device drops anything.
func (s *WindowStore) DropSeries(device string, stale func(rule string, raisedAt time.Time, raised bool) bool) int {
	return s.removeWhere(func(d *deviceWindows) bool { return d.key.device == device && stale(d.rule, time.Time{}, false) })
}

func (s *WindowStore) removeWhere(match func(*deviceWindows) bool) int {
	if s == nil {
		return 0
	}
	n := 0
	for e := s.order.Front(); e != nil; {
		next := e.Next()
		if match(e.Value.(*deviceWindows)) {
			s.remove(e)
			n++
		}
		e = next
	}
	return n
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
	Version int      `json:"v"`
	Rules   []string `json:"rules"`
	// Devices is every device in the order they were last heard from. Strings and kept windows
	// are preceded by their length, and a version is its place in Rules.
	Devices []byte `json:"devices"`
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
	snap := windowSnapshot{Version: windowSnapshotVersion}
	at := map[string]int{}
	field := func(b []byte) {
		snap.Devices = binary.AppendUvarint(snap.Devices, uint64(len(b)))
		snap.Devices = append(snap.Devices, b...)
	}
	for e := s.order.Front(); e != nil; e = e.Next() {
		d := e.Value.(*deviceWindows)
		i, ok := at[d.rule]
		if !ok {
			i = len(snap.Rules)
			at[d.rule] = i
			snap.Rules = append(snap.Rules, d.rule)
		}
		snap.Devices = binary.AppendUvarint(snap.Devices, uint64(i))
		field([]byte(d.key.device))
		snap.Devices = binary.AppendUvarint(snap.Devices, d.key.incarnation)
		snap.Devices = binary.AppendVarint(snap.Devices, d.seen)
		field(d.kept)
	}
	section, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(engine)+len(section)+len(windowSection)+4)
	out = append(out, engine[:len(engine)-1]...)
	if len(engine) > 2 {
		out = append(out, ',')
	}
	out = append(out, `"`+windowSection+`":`...)
	out = append(out, section...)
	return append(out, '}'), nil
}

// Restore loads the windows from a snapshot AppendSnapshot wrote. Those of an entry that is gone or
// now reads other windows are left out, as they are when the entry changes on a running engine.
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
	r := bytes.NewReader(outer.Windows.Devices)
	var bad error
	number := func() uint64 {
		n, err := binary.ReadUvarint(r)
		bad = errors.Join(bad, err)
		return n
	}
	field := func() []byte {
		n := number()
		if n > uint64(r.Len()) {
			bad = errors.Join(bad, calcfield.ErrWindowState)
			return nil
		}
		b := make([]byte, n)
		_, _ = r.Read(b)
		return b
	}
	for r.Len() > 0 {
		rule := number()
		d := &deviceWindows{key: windowKey{device: string(field()), incarnation: number()}}
		var err error
		d.seen, err = binary.ReadVarint(r)
		d.kept = field()
		if bad = errors.Join(bad, err); bad != nil {
			return bad
		}
		if rule >= uint64(len(outer.Windows.Rules)) {
			return calcfield.ErrWindowState
		}
		d.rule = outer.Windows.Rules[rule]
		sr, ok := s.reg.Lookup(d.rule)
		if !ok || sr.Windowed == nil || sr.Windowed.windows.Decode(d.kept, sr.Windowed.windows.New()) != nil {
			continue
		}
		d.key.tenant = sr.Tenant
		d.size = reserved(d.key, sr)
		s.insert(d)
	}
	return nil
}
