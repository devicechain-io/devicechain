// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"errors"
	"testing"
	"time"
)

func TestCompileCrossing(t *testing.T) {
	SetCrossings(true)
	t.Cleanup(func() { SetCrossings(false) })
	rule := func(edit func(*Rule)) Rule {
		r := Rule{ID: "acme/p@1/lap", Name: "Lap", Type: TypeCrossing, Gate: "start", Direction: DirectionForward, Gap: Duration(300 * time.Millisecond)}
		edit(&r)
		return r
	}
	cr, err := Compile(rule(func(*Rule) {}), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if cr.Gate != "start" || cr.Core.Gap != 300*time.Millisecond || !cr.RequiresPosition {
		t.Fatalf("compiled %+v", cr)
	}
	if _, err := Compile(rule(func(r *Rule) { r.Direction = "" }), DefaultLimits()); err != nil {
		t.Fatalf("no direction means any: %v", err)
	}
	for field, edit := range map[string]func(*Rule){
		"gate":      func(r *Rule) { r.Gate = "" },
		"gap":       func(r *Rule) { r.Gap = Duration(-time.Second) },
		"direction": func(r *Rule) { r.Direction = "sideways" },
		"when":      func(r *Rule) { r.When = Condition{CEL: "true"} },
		"window":    func(r *Rule) { r.Window = Duration(time.Second) },
	} {
		var invalid *ValidationError
		if _, err := Compile(rule(edit), DefaultLimits()); !errors.As(err, &invalid) || invalid.Field != field {
			t.Errorf("%s: got %v", field, err)
		}
	}
	if _, err := Compile(rule(func(r *Rule) { r.Gap = Duration(11 * time.Second) }), DefaultLimits()); err == nil {
		t.Error("a gap over ten seconds compiled")
	}
	for field, edit := range map[string]func(*Rule){
		"gate":      func(r *Rule) { r.Gate = "start" },
		"direction": func(r *Rule) { r.Direction = DirectionForward },
	} {
		r := Rule{ID: "acme/p@1/hot", Name: "Hot", Type: TypeThreshold, When: Condition{CEL: `m["t"] > 1.0`}}
		edit(&r)
		var invalid *ValidationError
		if _, err := Compile(r, DefaultLimits()); !errors.As(err, &invalid) || invalid.Field != field {
			t.Errorf("%s on a threshold: got %v", field, err)
		}
	}
}

// Leaving the gap out means 300 ms; a gap of zero is a mistake, not the same thing.
func TestCrossingGapLeftOutOrZero(t *testing.T) {
	SetCrossings(true)
	t.Cleanup(func() { SetCrossings(false) })
	compile := func(gap string) (*CompiledRule, error) {
		r, err := Decode([]byte(`{"name":"Lap","type":"crossing","gate":"start"` + gap + `}`))
		if err != nil {
			t.Fatal(err)
		}
		r.ID = "acme/p@1/lap"
		return Compile(r, DefaultLimits())
	}
	if cr, err := compile(""); err != nil || cr.Core.Gap != 300*time.Millisecond {
		t.Fatalf("no gap: (%+v, %v)", cr, err)
	}
	for _, gap := range []string{`,"gap":"0s"`, `,"gap":"-1s"`} {
		var invalid *ValidationError
		if _, err := compile(gap); !errors.As(err, &invalid) || invalid.Field != "gap" {
			t.Errorf("%s: got %v", gap, err)
		}
	}
}

// While 3D areas are off nothing in the process compiles a crossing rule, so one that reached the
// runtime without the publish check does not run.
func TestCrossingsAreOffByDefault(t *testing.T) {
	r := Rule{ID: "acme/p@1/lap", Name: "Lap", Type: TypeCrossing, Gate: "start"}
	var invalid *ValidationError
	if _, err := Compile(r, DefaultLimits()); !errors.As(err, &invalid) || invalid.Field != "type" {
		t.Fatalf("got %v", err)
	}
}
