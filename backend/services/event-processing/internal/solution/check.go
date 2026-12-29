// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package solution

import (
	"context"
	"math"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/evaluate"
	"github.com/devicechain-io/dc-microservice/calcfield"
	"github.com/devicechain-io/dc-microservice/solutionwire"
)

// What a check expects of an alarm.
const (
	ExpectQuiet  = "STAYS_QUIET" // the value just inside the limit never raises it
	ExpectWaits  = "WAITS"       // one second before the hold ends it has not raised
	ExpectRaises = "RAISES"      // the value just past the limit raises it once
	ExpectClears = "CLEARS"      // going back clears it
)

type Check = solutionwire.Check

// The checks' devices. Each is its own series, so the two values cannot affect each other.
const (
	quietDevice = "check-quiet"
	alarmDevice = "check-alarm"
)

// checkStart is an arbitrary fixed instant: the engine runs in event time, so no clock is read.
var checkStart = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// RunChecks feeds each rule the values on both sides of its limit through the detection engine
// `dcctl test` uses, with the live service's lateness, and reports what it did. Nothing is
// stored, sent or raised.
func (c *Compiled) RunChecks(ctx context.Context, tenant string, lateness time.Duration) ([]Check, error) {
	types := map[string]string{}
	for _, m := range c.Recipe.Metrics {
		types[m.Key] = m.DataType
	}
	checks := []Check{}
	for i, a := range c.Recipe.Alarms {
		quiet, alarm := sides(a, types[a.Metric])
		hold := a.hold()
		// Live decides a hold once its clock, held behind by the lateness, has passed the end of it,
		// so the value goes back only after that.
		back := hold + lateness + time.Second
		event := func(device string, at time.Duration, value float64) evaluate.Event {
			return evaluate.Event{Device: device, At: checkStart.Add(at), Metrics: []evaluate.Metric{{Name: a.Metric, Value: value}}}
		}
		// One rule and one reading at a time, so no other alarm can stand in for this one. Edges
		// carry the instant they happened, whatever the lateness, and that is what is judged.
		res, err := evaluate.Run(ctx, evaluate.Params{Tenant: tenant, ProfileVersion: "solution@draft",
			Rules: []evaluate.Rule{{Token: a.Key, Def: c.rules[i]}},
			Events: []evaluate.Event{event(quietDevice, 0, quiet), event(alarmDevice, 0, alarm),
				event(alarmDevice, back, quiet)},
			AdvanceTo: checkStart.Add(back + lateness), Lateness: lateness})
		if err != nil {
			return nil, err
		}
		var silent, waited, raised, cleared = true, true, 0, false
		for _, e := range res.Edges {
			at := e.At.Sub(checkStart)
			switch {
			case e.Series == quietDevice:
				silent = false
			case at < hold:
				waited = false
			case e.Raise:
				raised++
			default:
				cleared = at == back
			}
		}
		checks = append(checks, Check{AlarmKey: a.Key, Expect: ExpectQuiet, Value: quiet, Seconds: a.ForSeconds, Passed: silent})
		if a.ForSeconds > 0 {
			checks = append(checks, Check{AlarmKey: a.Key, Expect: ExpectWaits, Value: alarm, Seconds: a.ForSeconds - 1, Passed: waited})
		}
		checks = append(checks, Check{AlarmKey: a.Key, Expect: ExpectRaises, Value: alarm, Seconds: a.ForSeconds, Passed: waited && raised == 1},
			Check{AlarmKey: a.Key, Expect: ExpectClears, Value: quiet, Seconds: 0, Passed: cleared})
	}
	return checks, nil
}

// sides returns the closest useful value on each side of the alarm's limit: one that must stay
// quiet and one that must raise.
func sides(a Alarm, dataType string) (quiet, alarm float64) {
	limit := *a.Threshold
	if a.Op == "eq" {
		return 1 - limit, limit
	}
	step, tidy := 0.1, round
	switch size := math.Abs(limit); {
	case dataType == "INT":
		step, tidy = 1, func(v float64) float64 { return v } // Whole numbers have no noise, and every digit counts.
	case size >= 1e4:
		step = size / 1e4
	case size > 0 && size < 1:
		step = size / 10
	}
	beside := func(v float64) float64 {
		if v = tidy(v); dataType != "INT" && math.Abs(v) >= calcfield.StoredMagnitude {
			v = (limit + math.Copysign(calcfield.StoredMagnitude, v)) / 2 // Still a value a device can send.
		}
		return v
	}
	switch a.Op {
	case "gt":
		return limit, beside(limit + step)
	case "ge":
		return beside(limit - step), limit
	case "lt":
		return limit, beside(limit - step)
	default: // le
		return beside(limit + step), limit
	}
}

// round drops binary noise from a displayed value: 5 + 0.1, not 5.1000000000000005.
func round(v float64) float64 {
	if v == 0 {
		return 0
	}
	scale := math.Pow(10, 9-math.Ceil(math.Log10(math.Abs(v))))
	if r := math.Round(v*scale) / scale; !math.IsInf(r, 0) && !math.IsNaN(r) {
		return r
	}
	return v
}
