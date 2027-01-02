// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package effect

import (
	"bytes"
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

const draft = `{"metric":"watts","unit":"W","sensor":"SELF","change":{"direction":"UP","minimum":20},"baselineAgeSeconds":60,"intervalSeconds":10,"deadlineSeconds":120}`

func lamp() Definition {
	return Definition{
		Metric: "watts", Unit: "W", Sensor: Self, Change: &Change{"UP", 20},
		BaselineAgeSeconds: 60, IntervalSeconds: 10, DeadlineSeconds: 120,
	}
}

func TestProfileVersion(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    Metric
		want error
	}{
		{"measured", Metric{"DOUBLE", "W", false}, nil},
		{"integer", Metric{"INT", "W", false}, nil},
		{"calculated", Metric{"DOUBLE", "W", true}, ErrCalculated},
		{"boolean", Metric{"BOOLEAN", "W", false}, ErrType},
		{"string", Metric{"STRING", "W", false}, ErrType},
		{"unknown type", Metric{"", "W", false}, ErrType},
		{"unit changed", Metric{"DOUBLE", "kW", false}, ErrUnit},
		{"unit absent", Metric{"DOUBLE", "", false}, ErrUnit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := lamp().Validate(map[string]Metric{"watts": tc.m}, Command); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
	if err := lamp().Validate(map[string]Metric{"other": {"DOUBLE", "W", false}}, Command); err != ErrMetric {
		t.Fatalf("version dropped watts, got %v", err)
	}
}

func TestDefinition(t *testing.T) {
	profile := map[string]Metric{"watts": {"DOUBLE", "W", false}}
	two := []Neighbour{{"2", 0}, {"3", 1.5}}
	for _, tc := range []struct {
		name string
		edit func(*Definition)
		use  Use
		want error
	}{
		{"self", func(d *Definition) {}, Command, nil},
		{"sensor", func(d *Definition) { d.Sensor = "1" }, Command, nil},
		{"down", func(d *Definition) { d.Change = &Change{"DOWN", .5} }, Command, nil},
		{"band", func(d *Definition) { d.Change, d.Band = nil, &Band{-2, 0} }, Command, nil},
		{"two neighbours", func(d *Definition) { d.Neighbours = two }, Commissioning, nil},
		{"unknown use", func(d *Definition) {}, "", ErrUse},
		{"no unit", func(d *Definition) { d.Unit = "" }, Command, ErrUnit},
		{"both", func(d *Definition) { d.Band = &Band{0, 1} }, Command, ErrTarget},
		{"neither", func(d *Definition) { d.Change = nil }, Command, ErrTarget},
		{"direction", func(d *Definition) { d.Change.Direction = "SIDE" }, Command, ErrChange},
		{"zero", func(d *Definition) { d.Change.Minimum = 0 }, Command, ErrChange},
		{"negative", func(d *Definition) { d.Change.Minimum = -1 }, Command, ErrChange},
		{"empty band", func(d *Definition) { d.Change, d.Band = nil, &Band{0, 0} }, Command, ErrBand},
		{"reversed", func(d *Definition) { d.Change, d.Band = nil, &Band{1, 0} }, Command, ErrBand},
		{"minimum times", func(d *Definition) {
			d.BaselineAgeSeconds, d.IntervalSeconds, d.DeadlineSeconds = 1, 1, 2
		}, Command, nil},
		{"maximum times", func(d *Definition) {
			d.BaselineAgeSeconds, d.IntervalSeconds, d.DeadlineSeconds = 900, 450, 900
		}, Command, nil},
		{"old baseline", func(d *Definition) { d.BaselineAgeSeconds = 901 }, Command, ErrBaseline},
		{"zero baseline", func(d *Definition) { d.BaselineAgeSeconds = 0 }, Command, ErrBaseline},
		{"zero interval", func(d *Definition) { d.IntervalSeconds = 0 }, Command, ErrInterval},
		{"too slow", func(d *Definition) { d.IntervalSeconds = 61 }, Command, ErrInterval},
		{"overflow", func(d *Definition) { d.IntervalSeconds = math.MaxInt }, Command, ErrInterval},
		{"zero deadline", func(d *Definition) { d.DeadlineSeconds = 0 }, Command, ErrDeadline},
		{"past maximum", func(d *Definition) { d.DeadlineSeconds = 901 }, Command, ErrDeadline},
		{"no sensor", func(d *Definition) { d.Sensor = "" }, Command, ErrSensor},
		{"several", func(d *Definition) { d.Sensor = "1,2" }, Command, ErrSensor},
		{"zero ID", func(d *Definition) { d.Sensor = "0" }, Command, ErrSensor},
		{"alias", func(d *Definition) { d.Sensor = "01" }, Command, ErrSensor},
		{"command", func(d *Definition) { d.Neighbours = two[:1] }, Command, ErrNeighbours},
		{"three", func(d *Definition) { d.Neighbours = append(two, Neighbour{"4", 0}) }, Commissioning, ErrNeighbours},
		{"repeat", func(d *Definition) { d.Neighbours = []Neighbour{two[0], two[0]} }, Commissioning, ErrNeighbours},
		{"primary", func(d *Definition) { d.Sensor, d.Neighbours = "2", two }, Commissioning, ErrNeighbours},
		{"unbound", func(d *Definition) { d.Neighbours = []Neighbour{{Self, 1}} }, Commissioning, ErrNeighbours},
		{"negative limit", func(d *Definition) { d.Neighbours = []Neighbour{{"2", -1}} }, Commissioning, ErrNeighbours},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := lamp()
			tc.edit(&d)
			if got := d.Validate(profile, tc.use); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			if tc.want == nil {
				roundTrip(t, d)
			}
		})
	}
}

func roundTrip(t *testing.T, d Definition) {
	t.Helper()
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(raw)
	if err != nil || !reflect.DeepEqual(got, d) {
		t.Fatalf("decoded %+v, %v, want %+v", got, err, d)
	}
	if again, err := json.Marshal(got); err != nil || !bytes.Equal(again, raw) {
		t.Fatalf("encoding changed from %s to %s (%v)", raw, again, err)
	}
}

func TestNonFinite(t *testing.T) {
	for _, x := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		for _, edit := range []func(*Definition){
			func(d *Definition) { d.Change.Minimum = x },
			func(d *Definition) { d.Change, d.Band = nil, &Band{x, 1} },
			func(d *Definition) { d.Change, d.Band = nil, &Band{0, x} },
			func(d *Definition) { d.Neighbours = []Neighbour{{"2", x}} },
		} {
			d := lamp()
			edit(&d)
			if err := d.Validate(map[string]Metric{"watts": {"DOUBLE", "W", false}}, Commissioning); err == nil {
				t.Fatalf("accepted %v", x)
			}
		}
	}
}

func TestStrictJSON(t *testing.T) {
	full := draft + strings.Repeat(" ", 16384-len(draft))
	if got, err := Decode([]byte(full)); err != nil || !reflect.DeepEqual(got, lamp()) {
		t.Fatalf("at byte limit: %+v, %v", got, err)
	}
	if _, err := Decode([]byte(full + " ")); err != ErrSize {
		t.Fatalf("over byte limit: %v", err)
	}
	for _, tc := range []struct{ old, replacement string }{
		{`"metric"`, `"extra":0,"metric"`},
		{`"unit"`, `"Unit"`},
		{`"unit"`, `"unit":"W","un\u0069t"`},
		{`"unit":"W",`, ""},
		{`"SELF"`, `null`},
		{`"W"`, `"\ud800"`},
		{`"W"`, "\"\xff\""},
		{`"minimum"`, `"minimum":10,"minimum"`},
		{`"minimum"`, `"more":1,"minimum"`},
		{`"minimum":20`, `"minimum":1e400`},
		{`"minimum":20`, `"minimum":NaN`},
		{`"minimum":20`, `"minimum":Infinity`},
		{`"minimum":20`, `"minimum":"20"`},
		{`"change"`, `"band":{"high":1},"change"`},
		{`"change"`, `"neighbours":[{"sensor":"2","maxChange":0,"extra":1}],"change"`},
		{`"change"`, `"neighbours":[{"sensor":"2","sensor":"3","maxChange":1}],"change"`},
		{`"change"`, `"neighbours":[{"sensor":"2"}],"change"`},
		{`"change"`, `"neighbours":[null],"change"`},
		{`120}`, `120} {}`},
	} {
		raw := strings.Replace(draft, tc.old, tc.replacement, 1)
		if _, err := Decode([]byte(raw)); err != ErrJSON {
			t.Errorf("replacement %q: got %v, want %v", tc.replacement, err, ErrJSON)
		}
	}
}
