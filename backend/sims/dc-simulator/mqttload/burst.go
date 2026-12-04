// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package mqttload

import (
	"fmt"
	"math"
	"time"
)

// Burst groups Size events into Interval on a Fraction of the devices. The zero value
// uses steady pacing. A zero Interval schedules all members at the same instant.
type Burst struct {
	Size     int
	Interval time.Duration
	Fraction float64
}

func (b Burst) validate(devices int, base time.Duration) error {
	if b == (Burst{}) {
		return nil
	}
	if b.Size < 2 || time.Duration(b.Size) > time.Duration(math.MaxInt64)/base {
		return fmt.Errorf("burst size %d must be at least 2 and fit in a device's send cycle", b.Size)
	}
	if b.Interval < 0 || b.Interval >= time.Duration(b.Size)*base {
		return fmt.Errorf("burst interval %s must be nonnegative and shorter than the %s burst cycle", b.Interval, time.Duration(b.Size)*base)
	}
	if !(b.Fraction > 0 && b.Fraction <= 1) || b.deviceCount(devices) == 0 {
		return fmt.Errorf("burst fraction %v must be in (0, 1] and select at least one of %d devices", b.Fraction, devices)
	}
	return nil
}

func (b Burst) deviceCount(devices int) int {
	return int(math.Round(b.Fraction * float64(devices)))
}

type deviceSchedule struct {
	cycleStart time.Time
	period     time.Duration
	spacing    time.Duration
	size       int
	member     int
}

func (s DriveSpec) schedule(start time.Time, idx, devices int) deviceSchedule {
	base := s.perDeviceInterval(devices)
	bursty := s.Burst.deviceCount(devices)
	if idx < bursty {
		period := base * time.Duration(s.Burst.Size)
		offset := time.Duration(float64(period) * float64(idx) / float64(bursty))
		return deviceSchedule{cycleStart: start.Add(offset), period: period,
			spacing: s.Burst.Interval / time.Duration(s.Burst.Size-1), size: s.Burst.Size}
	}
	offset := time.Duration(float64(base) * float64(idx-bursty) / float64(devices-bursty))
	return deviceSchedule{cycleStart: start.Add(offset), period: base, size: 1}
}

func (s deviceSchedule) next() time.Time {
	return s.cycleStart.Add(time.Duration(s.member) * s.spacing)
}

// plannedBursts counts cycles whose last member is due before the publishing deadline.
// This includes cycles the sender skips entirely.
func (s deviceSchedule) plannedBursts(stopAt time.Time) int64 {
	if s.size < 2 {
		return 0
	}
	last := s.cycleStart.Add(time.Duration(s.size-1) * s.spacing)
	remaining := stopAt.Sub(last)
	if remaining <= 0 {
		return 0
	}
	return int64(1 + (remaining-1)/s.period)
}

func (s *deviceSchedule) advance() {
	s.member++
	if s.member == s.size {
		s.cycleStart = s.cycleStart.Add(s.period)
		s.member = 0
	}
}

// skipExpired discards unoffered events in past cycles when the sender falls behind.
func (s *deviceSchedule) skipExpired(now time.Time) int64 {
	cycles := now.Sub(s.cycleStart) / s.period
	if cycles <= 0 {
		return 0
	}
	s.cycleStart = s.cycleStart.Add(cycles * s.period)
	missed := int64(cycles)*int64(s.size) - int64(s.member)
	s.member = 0
	return missed
}

// Event identity uses microseconds in storage. Consecutive publishes from the same
// device can fall in one clock tick, even when their scheduled offsets differ.
func nextEventTime(now, last time.Time) time.Time {
	stamp := now.UTC().Truncate(time.Microsecond)
	if !stamp.After(last) {
		stamp = last.Add(time.Microsecond)
	}
	return stamp
}
