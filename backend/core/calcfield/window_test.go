// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package calcfield

import (
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/calcfield/windowuse"
	"github.com/stretchr/testify/require"
)

func TestWindowAverage(t *testing.T) {
	p, err := NewPlan(planMeasured, []Definition{
		def("mean", `window.avg(voltage, "1m") * 2.0`, Double),
		def("hourly", `window.avg(m["fan"], "24h")`, Double),
	})
	require.NoError(t, err)
	require.Empty(t, p.Problems())
	for _, want := range []struct {
		key    string
		window WindowAverage
	}{
		{"mean", WindowAverage{"voltage", time.Minute}},
		{"hourly", WindowAverage{"fan", 24 * time.Hour}},
	} {
		i, found := p.StepIndex(want.key)
		require.True(t, found)
		f := p.Step(i).Formula
		avg, ok := f.Window()
		require.True(t, ok)
		require.Equal(t, want.window, avg)
		require.Equal(t, []string{avg.Metric}, f.InputKeys())
	}
	s := fill(t, p, map[string]string{"voltage": "12", "fan": "1"})
	defer s.Release()
	require.Equal(t, SkipEvalError, p.Eval(s, 0).Skip)
}

func TestWindowUsesOnlyEmittedAverages(t *testing.T) {
	p, err := NewPlan(planMeasured, []Definition{
		def("diff", `voltage - window.avg(m["voltage"], "15m")`, Double),
	})
	require.NoError(t, err)
	require.Empty(t, p.Problems())
	f := p.Step(0).Formula
	w := NewAverageWindow(15 * time.Minute)
	for _, tc := range []struct {
		minute int
		raw    string
		want   string
	}{{0, "20", "0"}, {5, "40", "10"}, {3, "0", ""}, {10, "20", "0"}, {15, "30", "7.5"}} {
		s := fill(t, p, map[string]string{"voltage": tc.raw})
		got, emit := f.EvalWindow(s, time.Unix(int64(tc.minute)*60, 0), w)
		require.Equal(t, tc.want != "", emit)
		require.Equal(t, tc.want, got.Value)
		require.Equal(t, SkipEvalError, f.Eval(s).Skip)
		s.Release()
	}
}

func TestDistanceFromAverage(t *testing.T) {
	p, err := NewPlan([]Input{{Key: "temp", Type: Double}}, []Definition{
		def("temp_gap", `math.abs(temp - window.avg(temp, "15m"))`, Double),
	})
	require.NoError(t, err)
	require.Empty(t, p.Problems())
	f := p.Step(0).Formula
	w := NewAverageWindow(15 * time.Minute)
	for _, tc := range []struct {
		minute int
		temp   string
		gap    string
	}{
		{0, "20", "0"},
		{1, "20", "0"},
		{2, "32", "8"},
		{3, "20", "3"},
		{4, "8", "12"},
		{5, "20", "0"},
		{20, "100", "0"}, // the reading at the left edge has expired
		{21, "90", "5"},
	} {
		s := fill(t, p, map[string]string{"temp": tc.temp})
		got, emit := f.EvalWindow(s, time.Unix(int64(tc.minute)*60, 0), w)
		s.Release()
		require.True(t, emit, "minute %d", tc.minute)
		require.Equal(t, tc.gap, got.Value, "minute %d", tc.minute)
	}
}

func TestWindowIntegerInput(t *testing.T) {
	p, err := NewPlan(planMeasured, []Definition{
		def("mean", `window.avg(fan, "1m")`, Double),
	})
	require.NoError(t, err)
	require.Empty(t, p.Problems())
	f := p.Step(0).Formula
	w := NewAverageWindow(time.Minute)
	for _, raw := range []string{"1", "1.5", "2"} {
		s := fill(t, p, map[string]string{"fan": raw})
		r, emit := f.EvalWindow(s, time.Unix(0, 0), w)
		s.Release()
		require.Equal(t, raw != "1.5", emit)
		if raw == "2" {
			require.Equal(t, "1.5", r.Value)
		}
	}
}

func TestWindowRejectsInvalidReads(t *testing.T) {
	inputs := append(planMeasured, Input{Key: "enabled", Type: Boolean})
	for _, expr := range []string{
		`window.avg(window.avg(voltage, "1m"), "1h")`,
		`window.avg(unknown, "1m")`, `window.avg(enabled, "1m")`,
		`window.avg(voltage + current, "1m")`, `window.avg(voltage, "0m")`,
		`window.avg(voltage, "1441m")`, `window.avg(voltage, "90s")`,
		`window.avg(voltage, "1.5h")`, `window.avg(voltage, voltage)`,
		`window.avg(voltage, "1m") + window.avg(voltage, "1m")`,
		`window.avg(voltage, "1m") + window.avg(current, "1m")`,
		`window.avg(voltage, "1m") * device.scale`,
	} {
		p, err := NewPlan(inputs, []Definition{def("bad", expr, Double)})
		require.NoError(t, err)
		require.ErrorContains(t, p.Step(0).Err, `"bad"`, expr)
	}
}

func TestNestedWindowRejected(t *testing.T) {
	for _, expr := range []string{`window.avg(mean, "1m")`, `mean + 1.0`, `has(m.mean) ? voltage : 0.0`} {
		p, err := NewPlan(planMeasured, []Definition{
			def("mean", `window.avg(voltage, "5m")`, Double),
			def("again", expr, Double),
		})
		require.NoError(t, err)
		problems := p.Problems()
		require.Len(t, problems, 1, expr)
		require.ErrorContains(t, problems[0], `"again"`)
		require.ErrorContains(t, problems[0], `"mean"`)
	}
}

func TestWindowProfileLimit(t *testing.T) {
	var defs []Definition
	for i := 1; i <= 8; i++ {
		defs = append(defs, def(fmt.Sprintf("a%d", i), fmt.Sprintf(`window.avg(voltage, "%dh")`, i), Double))
	}
	t.Run("shared", func(t *testing.T) {
		p, err := NewPlan(planMeasured, append(defs, def("shared", `window.avg(m.voltage, "60m")`, Double)))
		require.NoError(t, err)
		require.Empty(t, p.Problems())
	})
	t.Run("ninth", func(t *testing.T) {
		p, err := NewPlan(planMeasured, append(defs, def("ninth", `window.avg(current, "1h")`, Double)))
		require.NoError(t, err)
		problems := p.Problems()
		require.Len(t, problems, 1)
		require.ErrorContains(t, problems[0], "ninth")
		require.ErrorContains(t, problems[0], "8")
	})
}

// windowuse reads text where the compiler reads a tree. Whatever compiles must get the same
// answer from both.
func TestWindowUseAgreesWithTheCompiler(t *testing.T) {
	inputs := append(planMeasured, Input{Key: `window.avg(x)`, Type: Double})
	for expr, want := range map[string]bool{
		`window.avg(voltage, "15m")`:                              true,
		`.window.avg(voltage, "15m")`:                             true,
		"has(m.fan) ? window . avg\n (m.voltage, '1h') : 0.0":     true,
		`voltage * 2.0`:                                           false,
		`double(m["window.avg(x)"]) + double(m['window.avg(x)'])`: false,
		"voltage // window.avg(voltage, \"15m\")":                 false,
	} {
		p, err := NewPlan(inputs, []Definition{def("k", expr, Double)})
		require.NoError(t, err)
		if f := p.Step(0).Formula; f != nil {
			_, compiled := f.Window()
			require.Equal(t, want, compiled, expr)
		} else {
			require.Fail(t, "the case must compile", "%s: %v", expr, p.Step(0).Err)
		}
		require.Equal(t, want, windowuse.In(expr), expr)
	}
	require.True(t, windowuse.In(`window.avg(not_declared_yet, "wrong")`), "a draft that does not compile yet")
	require.False(t, windowuse.In(`window * 2.0 + my_window.avg(x)`))
}

// The table in docs/docs/user-guide/calculated-metrics.md, "Averages over a time window".
func TestTheDocumentedWindowExample(t *testing.T) {
	w := NewAverageWindow(15 * time.Minute)
	for _, row := range [][3]float64{{0, 20, 20}, {5, 40, 30}, {10, 30, 30}, {15, 50, 40}} {
		checkAverage(t, w, int(row[0]), row[1], row[2], true)
	}
}
