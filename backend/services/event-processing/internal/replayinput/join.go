// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replayinput

import (
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
)

// joinWait is how far behind a reading, in stream time, its computed values are looked for. They
// are stored within one checkpoint of the reading's windows becoming final, seconds behind it.
// Values an outage delayed for longer are not joined, and a replay does not see them.
const joinWait = 2 * time.Minute

// joiner puts the values an event marked Computed carries back on the reading they were computed
// from, which is how live detection evaluates them (runtime.Stage). It hands readings on in the
// order they were stored, each after joinWait of the stream has been read past it.
type joiner struct {
	visit   func(messaging.Message, *resolvedevent.ResolvedEvent, bool)
	queue   []queued
	samples map[joinKey]*resolvedevent.ResolvedMeasurementsEntry
}

type queued struct {
	msg       messaging.Message
	ev        *resolvedevent.ResolvedEvent
	enveloped bool
}

type joinKey struct {
	device      string
	incarnation uint64
	at          int64
}

func keyOf(ev *resolvedevent.ResolvedEvent, sample *resolvedevent.ResolvedMeasurementsEntry) joinKey {
	return joinKey{ev.SourceDeviceToken, ev.DeviceIncarnation, sample.OccurredTime.UnixNano()}
}

func (j *joiner) add(v queued) {
	for len(j.queue) > 0 && v.msg.AppendTime.Sub(j.queue[0].msg.AppendTime) > joinWait {
		j.pop()
	}
	j.queue = append(j.queue, v)
	if p, ok := v.ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload); ok {
		for i := range p.Entries {
			// Two samples of one instant are one reading; its values go on the first.
			if key := keyOf(v.ev, &p.Entries[i]); j.samples[key] == nil {
				j.samples[key] = &p.Entries[i]
			}
		}
	}
}

func (j *joiner) join(computed *resolvedevent.ResolvedEvent) {
	p, ok := computed.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
	if !ok {
		return
	}
	for i := range p.Entries {
		sample := j.samples[keyOf(computed, &p.Entries[i])]
		if sample == nil {
			continue
		}
		for _, m := range p.Entries[i].Entries {
			if !slices.ContainsFunc(sample.Entries, func(e resolvedevent.ResolvedMeasurementEntry) bool { return e.Name == m.Name }) {
				sample.Entries = append(sample.Entries, m)
			}
		}
	}
}

func (j *joiner) pop() {
	v := j.queue[0]
	j.queue[0] = queued{}
	j.queue = j.queue[1:]
	if p, ok := v.ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload); ok {
		for i := range p.Entries {
			if key := keyOf(v.ev, &p.Entries[i]); j.samples[key] == &p.Entries[i] {
				delete(j.samples, key)
			}
		}
	}
	j.visit(v.msg, v.ev, v.enveloped)
}

func (j *joiner) flush() {
	for len(j.queue) > 0 {
		j.pop()
	}
}
