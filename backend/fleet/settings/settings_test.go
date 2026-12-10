// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"reflect"
	"testing"
	"time"
)

func TestDefaultsWithNothingStored(t *testing.T) {
	e := Resolve(nil, nil)
	for _, s := range Specs() {
		if e.Get(s.Key) != s.Default {
			t.Fatalf("%s = %s, want the default %s", s.Key, e.Get(s.Key), s.Default)
		}
	}
	if len(e.Clamped) != 0 || len(e.Ignored) != 0 {
		t.Fatalf("nothing stored, yet clamped %v ignored %v", e.Clamped, e.Ignored)
	}
}

// The compiled bounds are the ones the approval rules rely on; moving one is deliberate.
func TestPinnedBounds(t *testing.T) {
	want := []Spec{
		{ApprovalExpiry, 30 * time.Minute, time.Minute, 30 * time.Minute, true},
		{ApprovalWaitMax, 24 * time.Hour, time.Hour, 24 * time.Hour, false},
		{StepUpMaxAge, 5 * time.Minute, 30 * time.Second, 5 * time.Minute, true},
	}
	if got := Specs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("bounds moved:\n got %+v\nwant %+v", got, want)
	}
}

func TestSystemValues(t *testing.T) {
	cases := []struct {
		raw    string
		want   time.Duration
		reason Reason // "" means obeyed
	}{
		{"10m", 10 * time.Minute, ""},
		{"1m", time.Minute, ""},                     // at the floor
		{"30m", 30 * time.Minute, ""},               // at the ceiling
		{"59s", time.Minute, ReasonBelowFloor},      // just below the floor
		{"0s", time.Minute, ReasonBelowFloor},       // zero is not "no limit"
		{"-5m", 30 * time.Minute, ReasonUnreadable}, // negative is not a stored form
		{"1h", 30 * time.Minute, ReasonAboveCeiling},
		{"9223372036854775808ns9223372036854775808ns", 30 * time.Minute, ReasonUnreadable}, // wraps in ParseDuration
		{"90.0000000001s", 30 * time.Minute, ReasonUnreadable},                             // a fraction ParseDuration rounds away
		{"999999999h", 30 * time.Minute, ReasonAboveCeiling},                               // the largest stored form does not overflow
		{"1000000000h", 30 * time.Minute, ReasonUnreadable},
		{"5m30s", 30 * time.Minute, ReasonUnreadable},
		{"05m", 30 * time.Minute, ReasonUnreadable},
		{" 5m", 30 * time.Minute, ReasonUnreadable},
		{"31m", 30 * time.Minute, ReasonAboveCeiling}, // just above the ceiling
		{"720h", 30 * time.Minute, ReasonAboveCeiling},
		{"soon", 30 * time.Minute, ReasonUnreadable},
		{"", 30 * time.Minute, ReasonUnreadable},
		{"90.5s", 30 * time.Minute, ReasonUnreadable}, // not whole seconds
	}
	for _, c := range cases {
		t.Run(c.raw, func(t *testing.T) {
			e := Resolve(map[string]string{string(ApprovalExpiry): c.raw}, nil)
			if got := e.Get(ApprovalExpiry); got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
			if c.reason == "" {
				if len(e.Clamped) != 0 {
					t.Fatalf("an in-bounds value was clamped: %v", e.Clamped)
				}
				return
			}
			want := []Clamp{{ApprovalExpiry, SourceSystem, c.raw, c.want, c.reason}}
			if !reflect.DeepEqual(e.Clamped, want) {
				t.Fatalf("clamped %+v, want %+v", e.Clamped, want)
			}
		})
	}
}

// A project may tighten a value and never loosen it, and only for keys it may set.
func TestProjectValuesOnlyTighten(t *testing.T) {
	system := map[string]string{string(ApprovalExpiry): "20m"}
	cases := []struct {
		name    string
		project map[string]string
		key     Key
		want    time.Duration
		clamp   *Clamp
	}{
		{"tighter", map[string]string{"approvalExpiry": "10m"}, ApprovalExpiry, 10 * time.Minute, nil},
		{"equal", map[string]string{"approvalExpiry": "20m"}, ApprovalExpiry, 20 * time.Minute, nil},
		{"looser than the system value", map[string]string{"approvalExpiry": "25m"}, ApprovalExpiry, 20 * time.Minute,
			&Clamp{ApprovalExpiry, SourceProject, "25m", 20 * time.Minute, ReasonLooser}},
		{"below the floor", map[string]string{"approvalExpiry": "1s"}, ApprovalExpiry, time.Minute,
			&Clamp{ApprovalExpiry, SourceProject, "1s", time.Minute, ReasonBelowFloor}},
		{"unreadable", map[string]string{"approvalExpiry": "x"}, ApprovalExpiry, 20 * time.Minute,
			&Clamp{ApprovalExpiry, SourceProject, "x", 20 * time.Minute, ReasonUnreadable}},
		{"not project-settable", map[string]string{"approvalWaitMax": "2h"}, ApprovalWaitMax, 24 * time.Hour,
			&Clamp{ApprovalWaitMax, SourceProject, "2h", 24 * time.Hour, ReasonNotProjectSettable}},
		{"step-up tighter", map[string]string{"stepUpMaxAge": "1m"}, StepUpMaxAge, time.Minute, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := Resolve(system, c.project)
			if got := e.Get(c.key); got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
			var want []Clamp
			if c.clamp != nil {
				want = []Clamp{*c.clamp}
			}
			if !reflect.DeepEqual(e.Clamped, want) {
				t.Fatalf("clamped %+v, want %+v", e.Clamped, want)
			}
		})
	}
}

// A system value clamped to its ceiling still bounds the project value.
func TestProjectBoundedByTheClampedSystemValue(t *testing.T) {
	e := Resolve(map[string]string{"stepUpMaxAge": "1h"}, map[string]string{"stepUpMaxAge": "10m"})
	if got := e.Get(StepUpMaxAge); got != 5*time.Minute {
		t.Fatalf("got %s, want the ceiling", got)
	}
	if len(e.Clamped) != 2 {
		t.Fatalf("want both the system and the project value counted, got %+v", e.Clamped)
	}
}

// A key this build does not know is ignored and listed, so a seed may run ahead of its reader.
func TestUnknownKeysAreIgnored(t *testing.T) {
	e := Resolve(map[string]string{"grantWindow": "1h", "approvalExpiry": "10m"}, map[string]string{"zeta": "1s"})
	if !reflect.DeepEqual(e.Ignored, []string{"grantWindow", "zeta"}) {
		t.Fatalf("ignored %v", e.Ignored)
	}
	if e.Get(ApprovalExpiry) != 10*time.Minute {
		t.Fatal("a known key beside an unknown one must still apply")
	}
}

func TestGetUnknownKeyPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("Get of an unknown key answered instead of failing")
		}
	}()
	Resolve(nil, nil).Get("grantWindow")
}

func TestRecord(t *testing.T) {
	got := Resolve(map[string]string{"approvalExpiry": "10m"}, map[string]string{"stepUpMaxAge": "90s"}).Record()
	want := map[string]int64{"approvalExpiry": 600, "stepUpMaxAge": 90, "approvalWaitMax": 86400}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("record %v, want %v", got, want)
	}
}

func TestCheckSpecs(t *testing.T) {
	bad := map[string][]Spec{
		"floor above default":   {{Key: "a", Default: time.Minute, Floor: 2 * time.Minute, Ceiling: time.Hour}},
		"default above ceiling": {{Key: "a", Default: 2 * time.Hour, Floor: time.Minute, Ceiling: time.Hour}},
		"zero floor":            {{Key: "a", Default: time.Minute, Floor: 0, Ceiling: time.Hour}},
		"repeated key": {{Key: "a", Default: time.Minute, Floor: time.Minute, Ceiling: time.Hour},
			{Key: "a", Default: time.Minute, Floor: time.Minute, Ceiling: time.Hour}},
		"empty key": {{Default: time.Minute, Floor: time.Minute, Ceiling: time.Hour}},
	}
	for name, ss := range bad {
		if checkSpecs(ss) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := checkSpecs(specs); err != nil {
		t.Fatal(err)
	}
}
