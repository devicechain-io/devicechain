// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcome

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
)

const thermostat = `{
	"groupToken":"room","groupVersion":1,"deviceToken":"stat","profileVersion":"room@1",
	"measurement":"temp","unit":"°C","scale":10,"plausibleMin":-400,"plausibleMax":600,
	"settingMeasurement":{"name":"actual","unit":"°C","scale":1},
	"minProgress":2,"responseDeadlineSeconds":900,
	"configKey":"heat","settingUnit":"°C","settingType":"LONG","direction":"DIRECT",
	"low":200,"high":220,"minSetting":15,"maxSetting":25,"step":2,
	"maxAgeSeconds":300,"minIntervalSeconds":1800,"settleSeconds":60,
	"maxPosts":4,"maxMovement":8}`

var approved = Profile{"room@1", "temp", "°C", 10, -400, 600, "heat", "°C", "LONG", "DIRECT", SettingMeasurement{"actual", "°C", 1}}

func mustParse(t *testing.T, doc string) Spec {
	t.Helper()
	s, err := Parse([]byte(doc), approved)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStrictDocument(t *testing.T) {
	s := mustParse(t, thermostat)
	for _, edit := range [][2]string{
		{`"low"`, `"Low"`}, {`"low"`, `"low":1,"low"`}, {`"low":200,`, ""}, {"200", "null"},
		{"200", "2e2"}, {"200", "200.0"}, {"200", "9223372036854775808"}, {"200", "221"},
		{"stat", "bad token"}, {"room@1", "room@2"}, {"LONG", "DOUBLE"}, {"DIRECT", "AUTO"},
		{"actual", "other"}, {`"name"`, `"Name"`}, {`"name"`, `"extra":0,"name"`},
		{`"minProgress":2`, `"minProgress":0`}, {`"minProgress":2,`, ""},
		{"900", "60"}, {"900", "9223372036854775807"},
		{`"step":2`, `"step":0`}, {`"step":2`, `"step":11`}, {`"minSetting":15`, `"minSetting":26`},
		{"300", "301"}, {"300", "0"}, {"1800", "1799"}, {"1800", "9223372036854775807"},
		{`"maxPosts":4`, `"maxPosts":5`}, {`"maxPosts":4`, `"maxPosts":0`},
		{`"maxMovement":8`, `"maxMovement":9`}, {`"maxMovement":8`, `"maxMovement":1`},
		{"{", `{"extra":1,`}, {"{", strings.Repeat(" ", intent.MaxSpecBytes) + "{"},
		{`"maxMovement":8}`, `"maxMovement":8}{}`}, {"°C", `\ud800`},
	} {
		doc := strings.Replace(thermostat, edit[0], edit[1], 1)
		if _, err := Parse([]byte(doc), approved); err == nil || doc == thermostat {
			t.Errorf("accepted or ineffective edit %q -> %q", edit[0], edit[1])
		}
	}
	if s.Digest() == mustParse(t, strings.Replace(thermostat, "220", "221", 1)).Digest() {
		t.Fatal("digest omitted upper edge")
	}
}

func TestProfileVersion(t *testing.T) {
	for _, ref := range []string{"room", "@1", "bad token@1", "room@", "room@0", "room@01", "room@+1", "room@1@2", "room@2147483648"} {
		p := approved
		p.ProfileVersion = ref
		if _, err := Parse([]byte(strings.Replace(thermostat, "room@1", ref, 1)), p); err == nil {
			t.Errorf("accepted %q", ref)
		}
	}
}

func TestSettingMeasurementDigest(t *testing.T) {
	base := mustParse(t, thermostat).Digest()
	p := approved
	p.SettingMeasurement.Name = "feedback"
	s, err := Parse([]byte(strings.Replace(thermostat, "actual", "feedback", 1)), p)
	if err != nil || s.Digest() == base {
		t.Fatalf("changed setting measurement must change digest: %v", err)
	}
	for _, edit := range [][2]string{{`"minProgress":2`, `"minProgress":3`}, {"900", "901"}} {
		if mustParse(t, strings.Replace(thermostat, edit[0], edit[1], 1)).Digest() == base {
			t.Errorf("digest omitted %s", edit[0])
		}
	}
}

func TestSettingDeclaration(t *testing.T) {
	for _, m := range []SettingMeasurement{{"temp", "°C", 1}, {"bad name", "°C", 1}, {"actual", "K", 1}, {"actual", "°C", 0}} {
		p := approved
		p.SettingMeasurement = m
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		doc := strings.Replace(thermostat, `{"name":"actual","unit":"°C","scale":1}`, string(raw), 1)
		if _, err := Parse([]byte(doc), p); err == nil {
			t.Errorf("accepted %+v", m)
		}
	}
}

var now = time.Unix(200000, 0).UTC()

func pair(a, b int64) []Reading {
	return []Reading{
		{"a", now.Add(-time.Minute), now.Add(-time.Minute), "°C", a},
		{"b", now, now, "°C", b},
	}
}

func evidence(readings []Reading, current int64) Evidence {
	return Evidence{now.Add(-time.Hour), readings, Reading{"setting", now, now, "°C", current}}
}

func check(t *testing.T, s Spec, current int64, readings []Reading, posts []Post, want Decision) {
	t.Helper()
	for range 2 {
		e := evidence(readings, current)
		if got := Evaluate(s, current, e, posts, now); got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
}

func TestDirection(t *testing.T) {
	s := mustParse(t, thermostat)
	check(t, s, 20, pair(199, 198), nil, Decision{Step, 22, ""})
	check(t, s, 20, pair(221, 222), nil, Decision{Step, 18, ""})
	p := approved
	p.Direction = "INVERSE"
	inverse, err := Parse([]byte(strings.Replace(thermostat, "DIRECT", p.Direction, 1)), p)
	if err != nil {
		t.Fatal(err)
	}
	check(t, inverse, 20, pair(199, 198), nil, Decision{Step, 18, ""})
}

func TestBandAndBounds(t *testing.T) {
	s := mustParse(t, thermostat)
	for _, tc := range []struct {
		a, b, current int64
		want          Decision
	}{
		{199, 200, 20, Decision{Hold, 0, ""}},
		{221, 220, 20, Decision{Hold, 0, ""}},
		{200, 199, 20, Decision{Wait, 0, "STREAK"}},
		{220, 221, 20, Decision{Wait, 0, "STREAK"}},
		{199, 221, 20, Decision{Refuse, 0, "OVERSHOOT"}},
		{199, 199, 23, Decision{Step, 25, ""}},
		{221, 221, 17, Decision{Step, 15, ""}},
		{199, 199, 24, Decision{Refuse, 0, "BOUND"}},
		{221, 221, 16, Decision{Refuse, 0, "BOUND"}},
	} {
		check(t, s, tc.current, pair(tc.a, tc.b), nil, tc.want)
	}
}

func TestDistinctReadings(t *testing.T) {
	s := mustParse(t, thermostat)
	r := pair(199, 199)
	check(t, s, 20, r[:1], nil, Decision{Wait, 0, "STREAK"})
	r[1].ID = r[0].ID
	check(t, s, 20, r, nil, Decision{Refuse, 0, "ORDER"})
	r[1] = r[0]
	check(t, s, 20, r, nil, Decision{Refuse, 0, "ORDER"})
}

func TestEqualReceiptTimes(t *testing.T) {
	r := pair(199, 199)
	r[0].Received = r[1].Received
	check(t, mustParse(t, thermostat), 20, r, nil, Decision{Refuse, 0, "ORDER"})
}

func TestActualSetting(t *testing.T) {
	s := mustParse(t, thermostat)
	for _, actual := range []Reading{
		{}, {"s", now.Add(-1), now, "°C", 20}, {"s", now, now.Add(1), "°C", 20},
		{"s", now, now, "K", 20}, {"s", now, now, "°C", 19},
		{"s", now.Add(-6 * time.Minute), now, "°C", 20},
	} {
		e := evidence(pair(199, 199), 20)
		e.Actual = actual
		if got := Evaluate(s, 20, e, nil, now); got != (Decision{Refuse, 0, "SETTING"}) {
			t.Errorf("actual %+v: got %+v", actual, got)
		}
	}
}

func TestActualReceiptBehind(t *testing.T) {
	e := evidence(pair(199, 199), 20)
	e.Readings[1].At = now.Add(-1)
	e.Actual.At, e.Actual.Received = now.Add(-1), now.Add(-1)
	if got := Evaluate(mustParse(t, thermostat), 20, e, nil, now); got != (Decision{Refuse, 0, "SETTING"}) {
		t.Fatal(got)
	}
}

func TestScaledSetting(t *testing.T) {
	p := approved
	p.SettingMeasurement.Scale = 10
	s, err := Parse([]byte(strings.Replace(thermostat, `"scale":1}`, `"scale":10}`, 1)), p)
	if err != nil {
		t.Fatal(err)
	}
	for value, want := range map[int64]Action{200: Step, 201: Refuse, 20: Refuse} {
		if got := Evaluate(s, 20, evidence(pair(199, 199), value), nil, now); got.Action != want {
			t.Errorf("%d: got %+v", value, got)
		}
	}
}

func TestBaselineAndPending(t *testing.T) {
	s := mustParse(t, thermostat)
	e := evidence(pair(199, 199), 20)
	e.BaselineAppliedAt = time.Time{}
	if got := Evaluate(s, 20, e, nil, now); got.Action != Refuse {
		t.Fatal(got)
	}
	e.BaselineAppliedAt = now.Add(-2 * time.Minute)
	if got := Evaluate(s, 20, e, nil, now); got != (Decision{Wait, 0, "SETTLE"}) {
		t.Fatal(got)
	}
	posts := []Post{{At: now.Add(-time.Minute), From: 18, To: 20}}
	e.Actual.Value = 18
	if got := Evaluate(s, 20, e, posts, now); got != (Decision{Wait, 0, "APPLIED"}) {
		t.Fatal(got)
	}
	e.Actual.Value = 17
	if got := Evaluate(s, 20, e, posts, now); got != (Decision{Refuse, 0, "SETTING"}) {
		t.Fatal(got)
	}
}

func TestFeedbackExactScale(t *testing.T) {
	for _, raw := range []string{"", "NaN", "1/2", "0.001", "92233720368547758.08", "1e1000000"} {
		if FeedbackValue(raw, 100) != nil {
			t.Errorf("accepted %q", raw)
		}
	}
	if v := FeedbackValue("-1.25e0", 100); v == nil || *v != -125 {
		t.Fatal("lost negative decimal")
	}
	if v := FeedbackValue("90071992547.40993", 100000); v == nil || *v != 9007199254740993 {
		t.Fatal("lost precision above 2^53")
	}
	if v := FeedbackValue("0", 100000); v == nil || *v != 0 || FeedbackValue("1.000001", 100000) != nil {
		t.Fatal("zero or inexact fraction")
	}
}

func TestRefuseReversal(t *testing.T) {
	s := mustParse(t, thermostat)
	at := now.Add(-time.Hour)
	for _, from := range []int64{18, 22} {
		value := int64(221)
		if from > 20 {
			value = 199
		}
		check(t, s, 20, pair(value, value), []Post{{at, at, from, 20}}, Decision{Refuse, 0, "REVERSAL"})
	}
}

func TestReadingAge(t *testing.T) {
	s := mustParse(t, thermostat)
	for _, age := range []time.Duration{5*time.Minute - 1, 5 * time.Minute, 5*time.Minute + 1} {
		r := pair(199, 199)
		r[0].At = now.Add(-age)
		want := Decision{Step, 22, ""}
		if age > 5*time.Minute {
			want = Decision{Refuse, 0, "STALE"}
		}
		check(t, s, 20, r, nil, want)
	}
}

func TestFeedback(t *testing.T) {
	s := mustParse(t, thermostat)
	for _, tc := range []struct {
		edit   func(*Reading)
		reason string
	}{
		{func(r *Reading) { r.At = now.Add(1) }, "TIME"},
		{func(r *Reading) { r.Received = now.Add(1) }, "TIME"},
		{func(r *Reading) { r.At = now.Add(-time.Minute) }, "ORDER"},
		{func(r *Reading) { r.ID = "" }, "EVIDENCE"},
		{func(r *Reading) { r.Unit = "K" }, "UNIT"},
		{func(r *Reading) { r.Value = -401 }, "IMPLAUSIBLE"},
	} {
		r := pair(199, 199)
		tc.edit(&r[1])
		check(t, s, 20, r, nil, Decision{Refuse, 0, tc.reason})
	}
}

func TestRollingLimits(t *testing.T) {
	s := mustParse(t, thermostat)
	post := func(age time.Duration, from, to int64) Post {
		at := now.Add(-age)
		return Post{at, at, from, to}
	}
	step := Decision{Step, 22, ""}
	hour := time.Hour
	for _, tc := range []struct {
		history []Post
		want    Decision
	}{
		{[]Post{post(hour/2-1, 18, 20)}, Decision{Wait, 0, "INTERVAL"}},
		{[]Post{post(hour/2, 18, 20)}, step},
		{[]Post{post(24*hour, 15, 16), post(3*hour, 16, 17), post(2*hour, 17, 18), post(hour, 18, 20)}, step},
		{[]Post{post(24*hour-1, 15, 16), post(3*hour, 16, 17), post(2*hour, 17, 18), post(hour, 18, 20)}, Decision{Refuse, 0, "POSTS"}},
		{[]Post{post(2*hour, 18, 16), post(hour, 16, 20)}, step},
		{[]Post{post(2*hour, 19, 16), post(hour, 16, 20)}, Decision{Refuse, 0, "MOVEMENT"}},
		{[]Post{post(24*hour, 19, 16), post(hour, 16, 20)}, step},
		{[]Post{post(hour, math.MinInt64, 20)}, Decision{Refuse, 0, "MOVEMENT"}},
	} {
		check(t, s, 20, pair(199, 199), tc.history, tc.want)
	}
}

func TestAfterPost(t *testing.T) {
	s := mustParse(t, thermostat)
	at := now.Add(-time.Hour)
	for _, tc := range []struct {
		applied time.Time
		want    Decision
	}{
		{time.Time{}, Decision{Refuse, 0, "UNANSWERED"}},
		{now.Add(-2*time.Minute + 1), Decision{Wait, 0, "SETTLE"}},
		{now.Add(-2 * time.Minute), Decision{Wait, 0, "SETTLE"}},
		{now.Add(-2*time.Minute - 1), Decision{Step, 22, ""}},
	} {
		check(t, s, 20, pair(199, 199), []Post{{at, tc.applied, 18, 20}}, tc.want)
	}
}

func TestExactLong(t *testing.T) {
	doc := strings.Replace(thermostat, "minSetting\":15", "minSetting\":-9223372036854775808", 1)
	s := mustParse(t, strings.Replace(doc, "maxSetting\":25", "maxSetting\":9223372036854775807", 1))
	check(t, s, math.MaxInt64-1, pair(199, 199), nil, Decision{Refuse, 0, "BOUND"})
	check(t, s, math.MinInt64+1, pair(221, 221), nil, Decision{Refuse, 0, "BOUND"})
	d := Evaluate(s, 9007199254740991, evidence(pair(199, 199), 9007199254740991), nil, now)
	v, err := d.Intended()
	want, _ := intent.ValueDigest(intent.ValueTypeLong, "9007199254740993")
	if err != nil || v.ValueDigest != want || d.Next != 9007199254740993 {
		t.Fatalf("got %+v %+v %v", d, v, err)
	}
}
