// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package calcfield

import (
	"fmt"
	"testing"
	"time"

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
