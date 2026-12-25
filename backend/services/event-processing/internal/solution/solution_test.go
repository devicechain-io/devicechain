// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package solution

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/solutionwire"
	"github.com/stretchr/testify/require"
)

func recipe(metric, alarm string) string {
	return fmt.Sprintf(`{"version":1,"token":"s","name":"S","metrics":[%s],"alarms":[%s],"dashboard":"overview"}`, metric, alarm)
}

func metricJSON(key, dataType, unit string) string {
	return fmt.Sprintf(`{"key":%q,"name":%q,"dataType":%q,"unit":%q}`, key, key, dataType, unit)
}

func alarmJSON(key, metric, op string, threshold float64, seconds int) string {
	return fmt.Sprintf(`{"key":%q,"name":%q,"metric":%q,"op":%q,"threshold":%v,"forSeconds":%d,"severity":"major"}`,
		key, key, metric, op, threshold, seconds)
}

// The design's request fixtures: the value on each side of the limit, judged by the engine.
func TestChecksOnBothSidesOfTheLimit(t *testing.T) {
	for _, tc := range []struct {
		name, metric, alarm string
		quiet, raises       float64
	}{
		{"cold room", metricJSON("temperature", "DOUBLE", "°C"), alarmJSON("warm", "temperature", "gt", 5, 0), 5, 5.1},
		{"freezer", metricJSON("temperature", "DOUBLE", "°C"), alarmJSON("warm", "temperature", "ge", -9.9, 0), -10, -9.9},
		{"pump", metricJSON("pressure", "DOUBLE", "bar"), alarmJSON("high", "pressure", "gt", 8, 30), 8, 8.1},
		{"tank", metricJSON("level", "INT", "%"), alarmJSON("low", "level", "lt", 20, 0), 20, 19},
		{"motor", metricJSON("vibration", "DOUBLE", "mm/s"), alarmJSON("shaking", "vibration", "gt", 4, 0), 4, 4.1},
		{"leak", metricJSON("leak", "BOOLEAN", ""), alarmJSON("leak", "leak", "eq", 1, 0), 0, 1},
		{"zero", metricJSON("flow", "DOUBLE", "l/s"), alarmJSON("stopped", "flow", "le", 0, 0), 0.1, 0},
		{"tiny", metricJSON("leakage", "DOUBLE", "mA"), alarmJSON("high", "leakage", "gt", 0.002, 0), 0.002, 0.0022},
		{"huge", metricJSON("count", "DOUBLE", ""), alarmJSON("high", "count", "gt", 1e11, 0), 1e11, 1.0001e11},
	} {
		for _, lateness := range []time.Duration{0, 5 * time.Second} {
			t.Run(fmt.Sprintf("%s/%s", tc.name, lateness), func(t *testing.T) {
				c, diags := Compile(recipe(tc.metric, tc.alarm))
				require.Empty(t, diags)
				checks, err := c.RunChecks(context.Background(), "acme", lateness)
				require.NoError(t, err)
				values := map[string]float64{}
				for _, ch := range checks {
					require.True(t, ch.Passed, "%+v", ch)
					values[ch.Expect] = ch.Value
				}
				require.Equal(t, tc.quiet, values[ExpectQuiet])
				require.Equal(t, tc.raises, values[ExpectRaises])
				_, waits := values[ExpectWaits]
				require.Equal(t, strings.Contains(tc.alarm, `"forSeconds":30`), waits)
			})
		}
	}
}

// The Console's templates, as its own test writes them: each compiles and passes its checks.
func TestConsoleTemplatesCompile(t *testing.T) {
	data, err := os.ReadFile("testdata/templates.json")
	require.NoError(t, err)
	var recipes []json.RawMessage
	require.NoError(t, json.Unmarshal(data, &recipes))
	require.Len(t, recipes, 3)
	for _, r := range recipes {
		c, diags := Compile(string(r))
		require.Empty(t, diags)
		checks, err := c.RunChecks(context.Background(), "acme", 5*time.Second)
		require.NoError(t, err)
		for _, ch := range checks {
			require.True(t, ch.Passed, "%+v", ch)
		}
	}
}

// The checks are worth nothing unless a wrong rule fails them.
func TestChecksFailForAWrongRule(t *testing.T) {
	for name, tc := range map[string]struct {
		limit   float64
		seconds int
		want    []string
	}{
		"limit too low":  {4, 30, []string{ExpectQuiet, ExpectClears}},
		"limit too high": {6, 30, []string{ExpectRaises, ExpectClears}},
		"too soon":       {5, 10, []string{ExpectWaits, ExpectRaises}},
		"too late":       {5, 40, []string{ExpectRaises, ExpectClears}},
	} {
		t.Run(name, func(t *testing.T) {
			c, diags := Compile(recipe(metricJSON("t", "DOUBLE", ""), alarmJSON("a", "t", "gt", 5, 30)))
			require.Empty(t, diags)
			wrong := c.Recipe.Alarms[0]
			wrong.Threshold, wrong.ForSeconds = &tc.limit, tc.seconds
			c.rules[0] = wrong.rule()
			checks, err := c.RunChecks(context.Background(), "acme", time.Second)
			require.NoError(t, err)
			failed := []string{}
			for _, ch := range checks {
				if !ch.Passed {
					failed = append(failed, ch.Expect)
				}
			}
			require.ElementsMatch(t, tc.want, failed)
		})
	}
}

func TestCompileBuildsWhatDeviceManagementReads(t *testing.T) {
	c, diags := Compile(recipe(metricJSON("t", "DOUBLE", "°C"), alarmJSON("a", "t", "gt", 5, 30)))
	require.Empty(t, diags)
	text, err := json.Marshal(c.Bundle)
	require.NoError(t, err)
	b, err := solutionwire.Decode(string(text))
	require.NoError(t, err)
	require.Equal(t, "s-t", b.Metrics[0].Token)
	require.JSONEq(t, `{"name":"a","type":"duration","severity":"major","hold":"30s","when":{"metric":"t","op":"gt","threshold":5},`+
		`"actions":[{"type":"raiseAlarm","raiseAlarm":{"alarmKey":"a"}}]}`, string(b.Rules[0].Definition))
}

// Ingestion refuses a magnitude of 1e12 or more, so an alarm only such a value passes can never raise.
func TestCompileRefusesALimitNoReadingPasses(t *testing.T) {
	for _, tc := range []struct {
		dataType, op string
		limit        float64
		ok           bool
	}{
		{"INT", "gt", 999999999999, false}, {"INT", "ge", 999999999999, true}, {"INT", "gt", 999999999998, true},
		{"INT", "lt", -999999999999, false}, {"INT", "le", -999999999999, true},
		{"DOUBLE", "gt", 1e12, false}, {"DOUBLE", "ge", 1e12, false}, {"DOUBLE", "gt", 1e11, true},
		{"DOUBLE", "gt", 999999999999, true}, {"DOUBLE", "lt", -999999999999, true}, {"DOUBLE", "le", 999999999999, true},
		{"DOUBLE", "gt", math.Nextafter(1e12, 0), false},
	} {
		_, diags := Compile(recipe(metricJSON("t", tc.dataType, ""), alarmJSON("a", "t", tc.op, tc.limit, 0)))
		if tc.ok {
			require.Empty(t, diags, "%+v", tc)
		} else {
			require.Equal(t, []Diagnostic{{"alarms[0].threshold", CodeOutOfRange}}, diags, "%+v", tc)
		}
	}
}

func TestCompileRefuses(t *testing.T) {
	m, a := metricJSON("t", "DOUBLE", ""), alarmJSON("a", "t", "gt", 5, 0)
	good := recipe(m, a)
	swap := func(old, new string) string {
		require.Contains(t, good, old)
		return strings.Replace(good, old, new, 1)
	}
	for name, tc := range map[string]struct {
		text string
		want Diagnostic
	}{
		"not json":       {"make me a fridge", Diagnostic{"", CodeInvalidDocument}},
		"unknown field":  {swap(`"token":"s"`, `"token":"s","commands":["reboot"]`), Diagnostic{"", CodeInvalidDocument}},
		"rule action":    {swap(`"severity":"major"`, `"severity":"major","action":"sendCommand"`), Diagnostic{"", CodeInvalidDocument}},
		"version":        {swap(`"version":1`, `"version":2`), Diagnostic{"", CodeInvalidDocument}},
		"trailing":       {good + "{}", Diagnostic{"", CodeInvalidDocument}},
		"bad token":      {swap(`"token":"s"`, `"token":"a b"`), Diagnostic{"token", CodeInvalidKey}},
		"address":        {swap(`"name":"S"`, `"name":"see https://x.example"`), Diagnostic{"name", CodeNotPlainText}},
		"markup":         {swap(`"name":"S"`, `"name":"<b>S</b>"`), Diagnostic{"name", CodeNotPlainText}},
		"no metrics":     {recipe("", ""), Diagnostic{"metrics", CodeRequired}},
		"many metrics":   {recipe(strings.Repeat(m+",", 8)+m, ""), Diagnostic{"metrics", CodeTooMany}},
		"same metric":    {recipe(m+","+m, ""), Diagnostic{"metrics[1].key", CodeDuplicate}},
		"unknown metric": {swap(`"metric":"t"`, `"metric":"u"`), Diagnostic{"alarms[0].metric", CodeUnknownMetric}},
		"no limit":       {swap(`"threshold":5,`, ``), Diagnostic{"alarms[0].threshold", CodeRequired}},
		"text type":      {swap(`"DOUBLE"`, `"STRING"`), Diagnostic{"metrics[0].dataType", CodeUnknownValue}},
		"long hold":      {swap(`"forSeconds":0`, `"forSeconds":86401`), Diagnostic{"alarms[0].forSeconds", CodeOutOfRange}},
		"layout":         {swap(`"overview"`, `"custom"`), Diagnostic{"dashboard", CodeUnknownValue}},
		"yes/no above": {recipe(metricJSON("t", "BOOLEAN", ""), a),
			Diagnostic{"alarms[0].op", CodeWrongComparison}},
	} {
		t.Run(name, func(t *testing.T) {
			c, diags := Compile(tc.text)
			require.Nil(t, c)
			require.Contains(t, diags, tc.want)
		})
	}
}
