// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package solution

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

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
