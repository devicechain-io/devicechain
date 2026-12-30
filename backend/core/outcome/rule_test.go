// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcome

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"strconv"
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

func TestSettingScaleBounds(t *testing.T) {
	for _, tc := range []struct {
		scale, low, high int64
		valid            bool
	}{
		{math.MaxInt64, 10, 20, false},
		{2, math.MinInt64/2 - 1, 0, false},
		{2, 0, math.MaxInt64/2 + 1, false},
		{2, math.MinInt64 / 2, math.MaxInt64 / 2, true},
	} {
		p := approved
		p.SettingMeasurement.Scale = tc.scale
		doc := strings.NewReplacer(
			`"scale":1}`, `"scale":`+strconv.FormatInt(tc.scale, 10)+"}",
			`"minSetting":15`, `"minSetting":`+strconv.FormatInt(tc.low, 10),
			`"maxSetting":25`, `"maxSetting":`+strconv.FormatInt(tc.high, 10),
		).Replace(thermostat)
		if _, err := Parse([]byte(doc), p); (err == nil) != tc.valid {
			t.Errorf("%+v: %v", tc, err)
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
	return Evidence{BaselineAppliedAt: now.Add(-time.Hour), Readings: readings, Actual: Reading{"setting", now, now, "°C", current}}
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
	check(t, s, 20, nil, nil, Decision{Wait, 0, "EVIDENCE"})
	check(t, s, 20, append(r, r[0]), nil, Decision{Refuse, 0, "EVIDENCE"})
	check(t, s, 20, r[:1], nil, Decision{Wait, 0, "STREAK"})
	check(t, s, 20, []Reading{r[1], r[0]}, nil, Decision{Wait, 0, "ORDER"})
	r[1].ID = r[0].ID
	check(t, s, 20, r, nil, Decision{Wait, 0, "ORDER"})
	r[1] = r[0]
	check(t, s, 20, r, nil, Decision{Wait, 0, "ORDER"})
}

func TestEqualReceiptTimes(t *testing.T) {
	r := pair(199, 199)
	r[0].Received = r[1].Received
	check(t, mustParse(t, thermostat), 20, r, nil, Decision{Wait, 0, "ORDER"})
}

func TestActualSetting(t *testing.T) {
	s := mustParse(t, thermostat)
	for _, tc := range []struct {
		actual Reading
		want   Decision
	}{
		{Reading{}, Decision{Wait, 0, "SETTING"}},
		{Reading{"", now, now, "°C", 20}, Decision{Refuse, 0, "SETTING"}},
		{Reading{"s", now.Add(-1), now, "°C", 20}, Decision{Wait, 0, "SETTING"}},
		{Reading{"s", now, now.Add(1), "°C", 20}, Decision{Wait, 0, "TIME"}},
		{Reading{"s", now.Add(1), now, "°C", 20}, Decision{Wait, 0, "TIME"}},
		{Reading{"s", now, now, "K", 20}, Decision{Refuse, 0, "SETTING"}},
		{Reading{"s", now, now, "°C", 19}, Decision{Refuse, 0, "SETTING"}},
		{Reading{"s", now.Add(-6 * time.Minute), now, "°C", 19}, Decision{Wait, 0, "SETTING"}},
	} {
		e := evidence(pair(199, 199), 20)
		e.Actual = tc.actual
		if got := Evaluate(s, 20, e, nil, now); got != tc.want {
			t.Errorf("actual %+v: got %+v, want %+v", tc.actual, got, tc.want)
		}
	}
}

func TestActualReceiptBehind(t *testing.T) {
	e := evidence(pair(199, 199), 20)
	e.Readings[1].At = now.Add(-1)
	e.Actual.At, e.Actual.Received = now.Add(-1), now.Add(-1)
	if got := Evaluate(mustParse(t, thermostat), 20, e, nil, now); got != (Decision{Wait, 0, "SETTING"}) {
		t.Fatal(got)
	}
}

func TestSettingSettlement(t *testing.T) {
	s := mustParse(t, thermostat)
	e := evidence(pair(199, 199), 20)
	e.BaselineAppliedAt = now.Add(-61 * time.Second)
	e.Actual.Value = 19
	for _, age := range []time.Duration{30 * time.Second, time.Second, time.Second - 1} {
		e.Actual.At = now.Add(-age)
		e.Actual.Received = e.Actual.At
		want := Decision{Wait, 0, "SETTLE"}
		if age < time.Second {
			// A settled disagreement wins even with a pre-settle outcome and a later sample.
			want = Decision{Refuse, 0, "SETTING"}
		}
		if got := Evaluate(s, 20, e, nil, now); got != want {
			t.Errorf("age %v: got %+v, want %+v", age, got, want)
		}
	}
}

func TestContradictionBeforeWait(t *testing.T) {
	s := mustParse(t, thermostat)
	e := evidence(pair(199, 601), 20)
	e.Readings[0].At = now.Add(-6 * time.Minute)
	if got := Evaluate(s, 20, e, nil, now); got != (Decision{Refuse, 0, "IMPLAUSIBLE"}) {
		t.Fatal(got)
	}
	e.Readings[1].Value, e.Readings[1].Unit = 199, "K"
	if got := Evaluate(s, 20, e, nil, now); got != (Decision{Refuse, 0, "UNIT"}) {
		t.Fatal(got)
	}
	e.Readings = nil
	e.Actual.Value = 19
	if got := Evaluate(s, 20, e, nil, now); got != (Decision{Refuse, 0, "SETTING"}) {
		t.Fatal(got)
	}
}

func TestInexactSettingRemembered(t *testing.T) {
	s := mustParse(t, thermostat)
	r := Response{Post: Post{now.Add(-time.Hour), now.Add(-time.Hour), 18, 20}}
	var f Frame
	if got := r.Observe(s, f.Evidence(time.Time{}), now); got != (Decision{Wait, 0, "SETTING"}) {
		t.Fatal(got)
	}
	f.Actual = Sample{Reading: Reading{ID: "edit", Unit: approved.SettingUnit, At: now, Received: now}, Raw: "20.5"}
	d := r.Observe(s, f.Evidence(time.Time{}), now)
	f.Actual = Sample{Reading: Reading{"restore", now, now, approved.SettingUnit, 20}, Raw: "20", Exact: true}
	r.Observe(s, f.Evidence(time.Time{}), now)
	if d != (Decision{Refuse, 0, "SETTING"}) || r.Conflict != "SETTING" {
		t.Fatalf("edit %+v, remembered %q", d, r.Conflict)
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
	for _, value := range []int64{18, 20} {
		e.Actual.Value = value
		if got := Evaluate(s, 20, e, posts, now); got != (Decision{Wait, 0, "APPLIED"}) {
			t.Errorf("pending %d: got %+v", value, got)
		}
	}
	e.Actual.Value = 17
	if got := Evaluate(s, 20, e, posts, now); got != (Decision{Refuse, 0, "SETTING"}) {
		t.Fatal(got)
	}
	posts[0].At = now.Add(-time.Hour)
	check(t, s, 20, nil, posts, Decision{Refuse, 0, "UNANSWERED"})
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

func TestUnmarkedWindowIsNotEvidence(t *testing.T) {
	var old Window
	for _, r := range pair(180, 190) {
		old.Readings = append(old.Readings, Sample{Reading: r, Exact: true})
	}
	old.Actual = Sample{Reading: evidence(nil, 20).Actual, Exact: true}
	wire, err := json.Marshal(old)
	var restored Window
	if err != nil || !Decode(string(wire), &restored) || len(restored.Evidence(now.Add(-time.Hour)).Readings) != 0 {
		t.Fatalf("unsafe legacy window: %s", wire)
	}
}

func TestIsolatedOvershoot(t *testing.T) {
	s := mustParse(t, thermostat)
	at := now.Add(-time.Hour)
	r := Response{Post: Post{at, at, 18, 20}, BeforeReading: 180, Rising: true}
	for _, value := range []int64{210, 230, 210, 180, 190} {
		e := evidence(pair(210, value), 20)
		e.Actual = Reading{} // setting feedback may arrive separately
		d := r.Observe(s, e, now)
		if value == 230 && d != (Decision{Refuse, 0, "REVERSAL"}) {
			t.Errorf("isolated 23 after heating: %+v", d)
		}
	}
	if r.Conflict != "REVERSAL" {
		t.Fatalf("lost overshoot: %+v", r)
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
			want = Decision{Wait, 0, "STALE"}
		}
		check(t, s, 20, r, nil, want)
	}
}

func TestFeedback(t *testing.T) {
	s := mustParse(t, thermostat)
	for _, tc := range []struct {
		edit   func(*Reading)
		action Action
		reason string
	}{
		{func(r *Reading) { r.At = now.Add(1) }, Wait, "TIME"},
		{func(r *Reading) { r.Received = now.Add(1) }, Wait, "TIME"},
		{func(r *Reading) { r.At = now.Add(-time.Minute) }, Wait, "ORDER"},
		{func(r *Reading) { r.ID = "" }, Refuse, "EVIDENCE"},
		{func(r *Reading) { r.Unit = "K" }, Refuse, "UNIT"},
		{func(r *Reading) { r.Value = -401 }, Refuse, "IMPLAUSIBLE"},
	} {
		r := pair(199, 199)
		tc.edit(&r[1])
		check(t, s, 20, r, nil, Decision{tc.action, 0, tc.reason})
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
		{now.Add(time.Second), Decision{Wait, 0, "TIME"}},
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

func TestStepRequiresCompleteEvidence(t *testing.T) {
	s := mustParse(t, thermostat)
	rng := rand.New(rand.NewPCG(7, 31))
	steps := 0
	for i := range 6000 {
		current := int64(14 + rng.IntN(13))
		side := int64(199 + 22*rng.IntN(2))
		e := evidence(pair(side, side), current)
		posts := make([]Post, rng.IntN(6))
		to := current
		for j := len(posts) - 1; j >= 0; j-- {
			at := now.Add(-time.Duration(len(posts)-j) * time.Hour)
			from := to + int64(rng.IntN(9)-4)
			posts[j] = Post{at, at, from, to}
			to = from
		}
		if len(posts) != 0 {
			p := &posts[len(posts)-1]
			switch rng.IntN(10) {
			case 0:
				p.AppliedAt = time.Time{}
			case 1:
				p.At = now.Add(-15 * time.Minute)
				p.AppliedAt = p.At
			case 2:
				p.To++
			case 3:
				p.AppliedAt = p.At.Add(-1)
			case 4:
				posts[0].At = p.At
			}
		}
		r := []*Reading{&e.Readings[0], &e.Readings[1], &e.Actual}[rng.IntN(3)]
		switch rng.IntN(16) {
		case 0:
			e.Readings = e.Readings[:rng.IntN(2)]
		case 1:
			e.Readings = append(e.Readings, *r)
		case 2:
			r.ID = ""
		case 3:
			e.Readings[1].ID = "a"
		case 4:
			r.Unit = "K"
		case 5:
			r.At = now.Add(time.Duration(rng.IntN(500)-450) * time.Second)
		case 6:
			r.Received = now.Add(time.Duration(rng.IntN(120)-90) * time.Second)
		case 7:
			r.Value = int64(rng.IntN(1200) - 500)
		case 8:
			e.Readings[0].Received = now
		case 9:
			e.BaselineAppliedAt = now.Add(-time.Minute)
		}

		got := Evaluate(s, current, e, posts, now)
		if got.Action != Step {
			continue
		}
		steps++
		// Check the thermostat's contract directly, independent of the evaluator.
		ok := current >= 15 && current <= 25 && got.Next >= 15 && got.Next <= 25
		applied := e.BaselineAppliedAt
		count, movement := 1, int64(2)
		for j, p := range posts {
			ok = ok && !p.At.IsZero() && now.Sub(p.At) >= 30*time.Minute && (j == 0 || p.At.After(posts[j-1].At))
			if now.Sub(p.At) < 24*time.Hour {
				count++
				movement += max(p.To-p.From, p.From-p.To)
			}
		}
		if len(posts) > 0 {
			p := posts[len(posts)-1]
			applied = p.AppliedAt
			ok = ok && p.To == current && (p.To-p.From)*(got.Next-current) > 0 &&
				!applied.Before(p.At) && applied.Sub(p.At) < time.Hour
		}
		if len(e.Readings) != 2 {
			t.Fatalf("case %d: step with %d readings", i, len(e.Readings))
		}
		a, b, setting := e.Readings[0], e.Readings[1], e.Actual
		for _, sample := range []Reading{a, b, setting} {
			ok = ok && sample.ID != "" && sample.Unit == "°C" && sample.At.Sub(applied) > time.Minute &&
				now.Sub(sample.At) <= 5*time.Minute && !sample.Received.Before(sample.At) && !sample.Received.After(now)
		}
		ok = ok && count <= 4 && movement <= 8 && !applied.IsZero() &&
			a.ID != b.ID && a.At.Before(b.At) && a.Received.Before(b.Received) &&
			setting.Value == current && !b.At.After(setting.At) && !b.Received.After(setting.Received) &&
			min(a.Value, b.Value) >= -400 && max(a.Value, b.Value) <= 600 &&
			((max(a.Value, b.Value) < 200 && got.Next == current+2) ||
				(min(a.Value, b.Value) > 220 && got.Next == current-2))
		if !ok {
			t.Fatalf("case %d: unsafe %+v for %d, %+v, %+v", i, got, current, e, posts)
		}
	}
	if steps == 0 {
		t.Fatal("no steps exercised")
	}
}

func TestResponseProgress(t *testing.T) {
	s := mustParse(t, thermostat)
	for _, tc := range []struct {
		value int64
		age   time.Duration
		want  bool
	}{{178, 2 * time.Minute, false}, {181, 2 * time.Minute, false}, {182, time.Minute, false}, {182, 2 * time.Minute, true}} {
		r := Response{Post: Post{now.Add(-time.Hour), now.Add(-tc.age), 18, 20}, BeforeReading: 180, Rising: true}
		r.Observe(s, evidence(pair(tc.value, tc.value), 20), now)
		if r.Progress != tc.want {
			t.Errorf("value %d at %s: progress %t", tc.value, tc.age, r.Progress)
		}
	}
}
