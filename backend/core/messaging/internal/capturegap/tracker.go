// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package capturegap

import "time"

// Snapshot brackets a capture read with the account's MQTT sequence before and after.
type Snapshot struct {
	At                                time.Time
	CaptureGeneration, MQTTGeneration time.Time
	CaptureLeader                     string
	CaptureSeq, MQTTBefore, MQTTAfter uint64
}

// Tracker retains the latest usable baseline and any intervening leaderless observation.
type Tracker struct {
	previous   Snapshot
	leaderless Snapshot
}

// Observe estimates the gap using the advance in the broker's account-wide $MQTT_msgs
// sequence less the capture LastSeq advance. StreamInfo exposes LastSeq even when the
// MQTT store has no interested consumers and keeps no messages. Only comparable reads
// around an observed capture election contribute to the estimate.
//
// The two MQTT reads bracket each capture read. The inner MQTT delta ensures sampling
// skew alone cannot inflate the same-window sequence deficit. It can reduce it by at
// most the sum of the MQTT advances within the two brackets. For a matched and settled
// QoS 1 telemetry cohort, that is also the bound on the estimate's error. For the
// cohort defined by MQTT store allocations in that window, the outer delta
// (next.MQTTAfter - prev.MQTTBefore) bounds both the estimate and the actual deficit,
// even with mixed traffic. Compared with device-observed acknowledgements, the
// tighter bracket-width bound needs one more count per unmatched message (e.g.
// other MQTT subjects, QoS 0 or foreign capture writes, missing PUBACKs and writes
// crossing either boundary). The broker does not expose those unmatched counts.
func (t *Tracker) Observe(next Snapshot, maxInterval time.Duration) (gap uint64, comparable bool) {
	prev := t.previous
	last := prev
	if !t.leaderless.At.IsZero() {
		last = t.leaderless
	}
	if !next.At.After(last.At) {
		*t = Tracker{}
		return 0, false
	}
	valid := !prev.At.IsZero() && next.At.Sub(prev.At) <= maxInterval &&
		next.CaptureGeneration.Equal(prev.CaptureGeneration) &&
		next.MQTTGeneration.Equal(prev.MQTTGeneration) &&
		next.CaptureSeq >= prev.CaptureSeq &&
		next.MQTTBefore >= last.MQTTAfter
	if next.CaptureLeader == "" {
		// A leaderless reply can come from a follower. Use only the fact it
		// saw no leader, and only while the last leader's baseline is usable.
		if valid {
			t.leaderless = next
		} else {
			*t = Tracker{}
		}
		return 0, false
	}
	changed := !t.leaderless.At.IsZero() || next.CaptureLeader != prev.CaptureLeader
	*t = Tracker{previous: next}
	if !valid || !changed {
		return 0, valid
	}
	mqttAdvance := next.MQTTBefore - prev.MQTTAfter
	captureAdvance := next.CaptureSeq - prev.CaptureSeq
	if mqttAdvance <= captureAdvance {
		return 0, true
	}
	return mqttAdvance - captureAdvance, true
}
