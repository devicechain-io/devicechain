// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package mqttload

import (
	"math"
	"testing"
	"time"
)

func TestBurstSchedule(t *testing.T) {
	start := time.Unix(100, 0)
	spec := DriveSpec{Rate: 4, Duration: 12 * time.Second, MetricKey: "speed",
		Burst: Burst{Size: 3, Interval: 40 * time.Millisecond, Fraction: .5}}
	if err := spec.Validate(4); err != nil {
		t.Fatal(err)
	}
	wants := [][]time.Duration{
		{0, 20 * time.Millisecond, 40 * time.Millisecond, 3 * time.Second},
		{1500 * time.Millisecond, 1520 * time.Millisecond, 1540 * time.Millisecond, 4500 * time.Millisecond},
		{0, time.Second, 2 * time.Second, 3 * time.Second},
		{500 * time.Millisecond, 1500 * time.Millisecond, 2500 * time.Millisecond, 3500 * time.Millisecond},
	}
	for idx, want := range wants {
		s := spec.schedule(start, idx, len(wants))
		for i, offset := range want {
			if got := s.next().Sub(start); got != offset {
				t.Fatalf("device %d tick %d: got %s, want %s", idx, i, got, offset)
			}
			s.advance()
		}
	}
}

func TestBurstScheduleSkipsExpiredCycles(t *testing.T) {
	start := time.Unix(100, 0)
	spec := DriveSpec{Rate: 1, Burst: Burst{Size: 3, Interval: 40 * time.Millisecond, Fraction: 1}}
	s := spec.schedule(start, 0, 1)
	s.advance() // The first member of the initial burst already went out.
	now := start.Add(6050 * time.Millisecond)
	if got := s.skipExpired(now); got != 5 {
		t.Fatalf("skipped %d events, want 5 unoffered members of expired cycles", got)
	}
	if want := start.Add(6 * time.Second); !s.next().Equal(want) {
		t.Fatalf("next tick %s, want %s", s.next(), want)
	}
}

func TestPlannedBurstsIncludeSkippedCyclesAndExcludeTruncatedOnes(t *testing.T) {
	start := time.Unix(100, 0)
	spec := DriveSpec{Rate: 1, Burst: Burst{Size: 3, Interval: 40 * time.Millisecond, Fraction: 0.5}}
	schedule := spec.schedule(start, 0, 2)
	for _, tt := range []struct {
		duration time.Duration
		want     int64
	}{
		{40 * time.Millisecond, 0},
		{40*time.Millisecond + time.Nanosecond, 1},
		{6*time.Second + 40*time.Millisecond, 1},
		{12*time.Second + 40*time.Millisecond + time.Nanosecond, 3},
	} {
		if got := schedule.plannedBursts(start.Add(tt.duration)); got != tt.want {
			t.Errorf("%s window: %d planned bursts, want %d", tt.duration, got, tt.want)
		}
	}
	if got := spec.schedule(start, 1, 2).plannedBursts(start.Add(time.Minute)); got != 0 {
		t.Fatalf("steady device planned %d bursts", got)
	}
}

func TestBurstValidation(t *testing.T) {
	spec := DriveSpec{Rate: 4, Duration: 12 * time.Second, MetricKey: "speed"}
	for _, burst := range []Burst{
		{Size: 1, Fraction: 1},
		{Size: 3, Fraction: math.NaN()},
		{Size: 3, Fraction: 1.1},
		{Size: 3, Fraction: 0},
		{Size: 3, Fraction: .01},
		{Size: 3, Fraction: 1, Interval: -time.Millisecond},
		{Size: 3, Fraction: 1, Interval: 3 * time.Second},
	} {
		spec.Burst = burst
		if err := spec.Validate(4); err == nil {
			t.Errorf("accepted invalid burst %+v", burst)
		}
	}
}

func TestBurstTimestampsUseStorePrecisionAndNeverRepeat(t *testing.T) {
	wall := time.Unix(100, 123456789)
	var last time.Time
	for i, now := range []time.Time{wall, wall, wall.Add(-time.Second)} {
		got := nextEventTime(now, last)
		want := wall.Truncate(time.Microsecond).Add(time.Duration(i) * time.Microsecond)
		if !got.Equal(want) || got.Nanosecond()%1000 != 0 {
			t.Fatalf("event %d: got %s, want %s", i, got, want)
		}
		last = got
	}
}
