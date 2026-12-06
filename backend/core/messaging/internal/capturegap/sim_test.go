// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package capturegap

import (
	"math"
	"time"
)

// world is a deterministic model of one fail-open capture leader change. The
// broker allocates MQTT store sequences at a constant rate. The capture stream
// applies the same messages after a leader-dependent lag, and loses every
// message the broker stored while capture had no leader.
type world struct {
	epoch   time.Time
	rate    float64 // MQTT store allocations per second
	stepAt  time.Duration
	blank   time.Duration // capture has no leader for [stepAt, stepAt+blank)
	advise  time.Duration // advisory receipt after the new leader is elected
	oldLag  time.Duration
	newLag  func(sinceElection time.Duration) time.Duration
	read    time.Duration // duration of each of the three StreamInfo reads
	jitter  func(at time.Duration) time.Duration
	oldName string
	newName string
	// missed drops the election advisory, as a broker disconnect does: the
	// sampler learns only that its advisory subscription was interrupted.
	missed bool
	// later and laterFor model a second stretch, starting later after the
	// election, in which the new leader keeps its leadership and answers reads
	// but stores nothing the broker sends it.
	later, laterFor time.Duration
}

func (w world) elected() time.Duration { return w.stepAt + w.blank }

func (w world) mqtt(at time.Duration) uint64 { return uint64(math.Floor(w.rate * at.Seconds())) }

// lost is the number of MQTT allocations at or before at that capture never stores.
func (w world) lost(at time.Duration) uint64 {
	var lost uint64
	if at > w.stepAt {
		lost = w.mqtt(min(at, w.elected())) - w.mqtt(w.stepAt)
	}
	if start := w.elected() + w.later; w.laterFor > 0 && at > start {
		lost += w.mqtt(min(at, start+w.laterFor)) - w.mqtt(start)
	}
	return lost
}

func (w world) truth() uint64 { return w.lost(w.elected() + w.later + w.laterFor) }

func (w world) lag(at time.Duration) time.Duration {
	lag := w.oldLag
	if at >= w.elected() {
		lag = w.newLag(at - w.elected())
	}
	if w.jitter != nil {
		lag += w.jitter(at)
	}
	return max(lag, 0)
}

func (w world) capture(at time.Duration) uint64 {
	applied := at - w.lag(at)
	return w.mqtt(applied) - w.lost(applied)
}

func (w world) leader(at time.Duration) string {
	switch {
	case at < w.stepAt:
		return w.oldName
	case at < w.elected():
		return ""
	default:
		return w.newName
	}
}

func (w world) snapshot(started time.Duration) Snapshot {
	capturedAt := started + 2*w.read
	return Snapshot{
		Started: w.epoch.Add(started), At: w.epoch.Add(started + 3*w.read),
		CaptureGeneration: w.epoch, MQTTGeneration: w.epoch,
		CaptureLeader: w.leader(capturedAt), MQTTLeader: "mqtt",
		CaptureSeq: w.capture(capturedAt), MQTTBefore: w.mqtt(started + w.read),
		MQTTAfter: w.mqtt(capturedAt + w.read), MQTTLastAt: w.epoch.Add(capturedAt + w.read),
	}
}

// run drives a tracker as the sampler does: one bracket per second, three
// 250 ms polls after an election, from phase until the incident ends.
func (w world) run(t *Tracker, phase, until time.Duration) {
	advised, interrupted := false, false
	burst := 0
	for at := phase; at < until; {
		if !advised && at >= w.elected()+w.advise {
			advised = true
			received := w.epoch.Add(w.elected() + w.advise)
			if !w.missed && t.Election("election", w.newName, w.epoch.Add(w.elected()), received) {
				burst = 3
			}
		}
		pending := t.Incident != nil || t.Refining != nil
		read := w.snapshot(at)
		if w.missed && advised && !interrupted {
			// The sampler sees its connection's reconnect count move.
			interrupted = true
			t.Interrupted(read.Started)
		}
		t.Observe(read)
		if t.Incident != nil && burst == 0 && !pending {
			burst = 3
		}
		if pending && t.Incident == nil && t.Refining == nil {
			return
		}
		delay := time.Second
		if burst > 0 {
			burst--
			delay = 250 * time.Millisecond
		}
		at += 3*w.read + delay
	}
}

func constantLag(lag time.Duration) func(time.Duration) time.Duration {
	return func(time.Duration) time.Duration { return lag }
}
