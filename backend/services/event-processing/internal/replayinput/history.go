// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replayinput

import (
	"context"
	"slices"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/averages"
	"github.com/devicechain-io/dc-microservice/calcfield"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
)

// History warms only the calculated metrics. The visit callback still sees
// exactly the requested occurred-time span, including the review's own lead-in.
type History struct {
	Admission
	Source      Opener
	Suffix      string
	Definitions []*resolvedevent.PWindowAverage
	Prepare     func(*resolvedevent.ResolvedEvent, bool) *resolvedevent.ResolvedEvent
}

const rewind Stop = "REWIND"

// Replay starts at the requested time unless the profile declares a window.
// Published formulas travel on readings, so finding a longer one restarts
// from its required history, charging both passes to the same read budget.
// reset discards the provisional result and engine before replaying again.
func (h History) Replay(ctx context.Context, reset func(), visit func(messaging.Message, *resolvedevent.ResolvedEvent, bool)) (Counts, Stop, error) {
	remaining := h.MaxRead
	if remaining <= 0 {
		remaining = DefaultMaxRead
	}
	budget := remaining
	var length time.Duration
	known := map[string]map[string]calcfield.WindowAverage{}
	for {
		reset()
		set := averages.New(averages.DefaultLimits, true)
		for _, def := range h.Definitions {
			length = max(length, set.ReplayWindow(def).Length)
		}
		start := h.Span.Start
		if length > 0 {
			start = averages.ReplayStart(start, length)
		}
		reader, first, err := h.Source.NewReplayReaderFromTime(h.Suffix, start)
		if err != nil {
			return Counts{}, "", err
		}
		note := ""
		if length > 0 {
			seed := start
			if first.After(start) {
				seed = first
				note = "window average lead-in has aged out; incomplete averages are omitted"
			}
			// The first reading can arrive long after the start of intact history.
			set.Apply(h.Tenant, &resolvedevent.ResolvedEvent{}, seed)
		}
		adm := h.Admission
		adm.MaxRead = remaining
		adm.prepare = func(msg messaging.Message, ev *resolvedevent.ResolvedEvent, shown bool) (*resolvedevent.ResolvedEvent, Stop) {
			if !shown && length == 0 {
				return ev, ""
			}
			if h.Prepare != nil {
				ev = h.Prepare(ev, shown)
			}
			if len(ev.Averages) > 0 {
				defs := known[ev.ProfileVersionToken]
				if defs == nil {
					defs = map[string]calcfield.WindowAverage{}
					known[ev.ProfileVersionToken] = defs
				}
				for _, def := range ev.Averages {
					w := set.ReplayWindow(def)
					defs[def.Key] = w
					length = max(length, w.Length)
				}
				if length > 0 && averages.ReplayStart(h.Span.Start, length).Before(start) {
					return nil, rewind
				}
			}
			if length > 0 {
				if missingInput(ev, known[ev.ProfileVersionToken]) {
					note = "window average definitions are missing for some readings; incomplete averages are omitted"
					set = averages.New(averages.DefaultLimits, true)
				}
				set.Apply(h.Tenant, ev, msg.AppendTime)
			}
			return ev, ""
		}
		counts, stop, err := Scan(ctx, reader, adm, visit)
		reader.Close()
		remaining -= counts.Read
		if stop == rewind && remaining > 0 && err == nil {
			continue
		}
		counts.Read = budget - remaining
		if stop == rewind {
			reset()
			counts.Scanned = 0
			stop = StopReadCap
		}
		if length > 0 && counts.Scanned == 0 && stop != "" {
			note = "the replay stopped during the window average lead-in; averages are unavailable"
		}
		counts.FirstTime, counts.AverageGap = first, note
		return counts, stop, err
	}
}

// An older resolver may have sent the input without its frozen formula.
// A message with only unrelated metrics legitimately has no definition.
func missingInput(ev *resolvedevent.ResolvedEvent, defs map[string]calcfield.WindowAverage) bool {
	payload, ok := ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
	if !ok {
		return false
	}
	for key, w := range defs {
		if slices.ContainsFunc(ev.Averages, func(d *resolvedevent.PWindowAverage) bool { return d.Key == key }) {
			continue
		}
		for _, sample := range payload.Entries {
			for _, m := range sample.Entries {
				if m.Name == w.Metric {
					return true
				}
			}
		}
	}
	return false
}
