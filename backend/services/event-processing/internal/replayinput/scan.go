// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package replayinput shares the admission contract of recorded-input consumers.
package replayinput

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
)

const DefaultMaxScan = 500_000
const DefaultMaxRead = 5_000_000

type TimeRange struct{ Start, End time.Time }
type Opener interface {
	NewReplayReaderFromTime(string, time.Time) (messaging.ReplayReader, time.Time, error)
}
type Admission struct {
	Tenant           string
	AdmitVersion     func(string) bool
	Devices          map[string]bool
	Span             TimeRange
	UpperSeq         uint64
	MaxScan, MaxRead int
	AppliedGuard     bool
	// prepare also gets the readings of other versions, which are never shown: live averages include them.
	prepare func(msg messaging.Message, ev *resolvedevent.ResolvedEvent, admitted, shown bool) (*resolvedevent.ResolvedEvent, Stop)
}
type Counts struct {
	Read, Scanned, Corrupt, Disabled int
	FirstSeq, LastSeq                uint64
	FirstTime                        time.Time
	AverageGap                       string
}
type Stop string

const (
	StopReadCap    Stop = "READ_CAP"
	StopScanCap    Stop = "SCAN_CAP"
	StopDeadline   Stop = "DEADLINE"
	StopUpperBound Stop = "UPPER_BOUND"
)

// Scan leaves closing the reader to its caller. Sequence counts include filtered messages
// and the delivered message that trips a cap or the recorded upper bound.
func Scan(ctx context.Context, reader messaging.ReplayReader, adm Admission, visit func(messaging.Message, *resolvedevent.ResolvedEvent, bool)) (c Counts, stop Stop, err error) {
	maxRead, maxScan := adm.MaxRead, adm.MaxScan
	if maxRead <= 0 {
		maxRead = DefaultMaxRead
	}
	if maxScan <= 0 {
		maxScan = DefaultMaxScan
	}
	var guard *runtime.AppliedGuard
	if adm.AppliedGuard {
		guard = runtime.NewAppliedGuard(0, 0)
	}
	defer func() {
		if e := ctx.Err(); e != nil {
			if errors.Is(e, context.DeadlineExceeded) {
				if stop == "" {
					stop = StopDeadline
				}
			} else {
				err = e
			}
		}
	}()
	for {
		if e := ctx.Err(); e != nil {
			if errors.Is(e, context.DeadlineExceeded) {
				return c, StopDeadline, nil
			}
			return c, "", e
		}
		if adm.prepare != nil && c.Read == maxRead {
			return c, StopReadCap, nil
		}
		msg, e := reader.Read(ctx)
		if errors.Is(e, io.EOF) {
			return c, "", nil
		}
		if errors.Is(e, context.DeadlineExceeded) {
			return c, StopDeadline, nil
		}
		if e != nil {
			return c, "", e
		}
		if c.FirstSeq == 0 {
			c.FirstSeq = msg.StreamSeq
		}
		c.LastSeq = msg.StreamSeq
		if adm.UpperSeq > 0 && msg.StreamSeq > adm.UpperSeq {
			return c, StopUpperBound, nil
		}
		c.Read++
		if c.Read > maxRead {
			return c, StopReadCap, nil
		}
		tenant, ok := messaging.ParseTenantFromSubject(msg.Subject)
		if !ok || tenant != adm.Tenant {
			continue
		}
		values, enveloped := [][]byte{msg.Value}, msg.IsEnvelope()
		if enveloped {
			units, _, e := messaging.SplitEnvelope(msg, tenant, func(string) {}, nil)
			if e != nil {
				c.Corrupt++
				continue
			}
			values = make([][]byte, len(units))
			for i, u := range units {
				values[i] = u.Msg.Value
			}
		}
		for _, v := range values {
			ev, e := resolvedevent.UnmarshalResolvedEvent(v)
			if e != nil {
				c.Corrupt++
				continue
			}
			if adm.Devices != nil && !adm.Devices[ev.SourceDeviceToken] {
				continue
			}
			// As live: an event repeated after a publish, or after its device was disabled, was applied once.
			if guard != nil {
				if id, e := runtime.EventIdentity(adm.Tenant, ev); e == nil && !guard.Admit(msg.AppendTime, id) {
					continue
				}
			}
			if ev.SourceDeviceDisabled {
				c.Disabled++
				continue
			}
			admitted := adm.AdmitVersion == nil || adm.AdmitVersion(ev.ProfileVersionToken)
			if !admitted && adm.prepare == nil {
				continue
			}
			first, last := occurredSpan(ev)
			shown := admitted && !last.Before(adm.Span.Start) && !first.After(adm.Span.End)
			if shown && c.Scanned >= maxScan {
				return c, StopScanCap, nil
			}
			if adm.prepare != nil {
				ev, stop = adm.prepare(msg, ev, admitted, shown)
				if stop != "" {
					return c, stop, nil
				}
			}
			if !shown {
				continue
			}
			c.Scanned++
			visit(msg, ev, enveloped)
		}
	}
}
func occurredSpan(event *resolvedevent.ResolvedEvent) (time.Time, time.Time) {
	first, last := event.OccurredTime, event.OccurredTime
	observe := func(at time.Time) {
		if at.Before(first) {
			first = at
		}
		if at.After(last) {
			last = at
		}
	}
	switch payload := event.Payload.(type) {
	case *resolvedevent.ResolvedMeasurementsPayload:
		for _, entry := range payload.Entries {
			observe(entry.OccurredTime)
		}
	case *resolvedevent.ResolvedLocationsPayload:
		for _, entry := range payload.Entries {
			observe(entry.OccurredTime)
		}
	case *resolvedevent.ResolvedAlertsPayload:
		for _, entry := range payload.Entries {
			observe(entry.OccurredTime)
		}
	}
	return first, last
}
