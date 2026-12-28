// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package solution

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/stretchr/testify/require"
)

const packageRule = `{"name":"Warm","type":"duration","severity":"major","hold":"30s",` +
	`"when":{"metric":"temp","op":"gt","threshold":5},` +
	`"actions":[{"type":"raiseAlarm","raiseAlarm":{"alarmKey":"warm"}}]}`

const packageFile = `{"version":1,"label":"Cold room","revision":2,` +
	`"metrics":[{"key":"temp","dataType":"DOUBLE","unit":"°C"}],` +
	`"alarms":[{"key":"warm","metric":"temp","op":"gt","threshold":5,"forSeconds":30,"severity":"major"}]}`

func packageSource() (SourceRule, SourceMetric) {
	return SourceRule{Enabled: true, Definition: []byte(packageRule)}, SourceMetric{Key: "temp", DataType: "DOUBLE", Unit: "°C"}
}

func TestPackageDuration(t *testing.T) {
	r, m := packageSource()
	text, err := ExportPackage("Cold room", 2, []SourceRule{r}, []SourceMetric{m})
	require.NoError(t, err)
	c, err := CompilePackage(text)
	require.NoError(t, err)
	require.Equal(t, 30*time.Second, c.rules[0].Hold.D())
	require.Equal(t, 2, c.Revision)
	require.Equal(t, "Cold room", c.Recipe.Name)
	require.JSONEq(t, strings.Replace(packageRule, "Warm", "warm", 1), string(c.Bundle.Rules[0].Definition))
	checks, err := c.RunChecks(context.Background(), "target", time.Second)
	require.NoError(t, err)
	require.Len(t, checks, 4)
	for _, check := range checks {
		require.True(t, check.Passed)
	}
	require.Equal(t, ExpectWaits, checks[1].Expect)
	require.Equal(t, 29, checks[1].Seconds)
}

func TestPackageSeverity(t *testing.T) {
	r, m := packageSource()
	r.Definition = []byte(strings.Replace(packageRule, "major", "critical", 1))
	text, err := ExportPackage("Cold room", 2, []SourceRule{r}, []SourceMetric{m})
	require.NoError(t, err)
	c, err := CompilePackage(text)
	require.NoError(t, err)
	require.Equal(t, rules.Severity("critical"), c.rules[0].Severity)
}

func TestPackageSingleAction(t *testing.T) {
	r, m := packageSource()
	r.Definition = []byte(strings.Replace(packageRule, `]}`, `,{"type":"sendCommand","sendCommand":{"command":"stop"}}]}`, 1))
	text, err := ExportPackage("Cold room", 2, []SourceRule{r}, []SourceMetric{m})
	require.ErrorContains(t, err, "one")
	require.Empty(t, text)
}

func TestPackageNoSourceToken(t *testing.T) {
	r, m := packageSource()
	r.Definition = []byte(strings.Replace(packageRule, `"name"`, `"id":"private-id","description":"private-note","name"`, 1))
	r.Definition = []byte(strings.Replace(string(r.Definition), "Warm", "private-name", 1))
	text, err := ExportPackage("Cold room", 2, []SourceRule{r}, []SourceMetric{m})
	require.NoError(t, err)
	require.JSONEq(t, packageFile, text)
}

func TestPackageUnknownField(t *testing.T) {
	_, err := CompilePackage(strings.Replace(packageFile, `"severity"`, `"script":"x","severity"`, 1))
	require.Error(t, err)
}

func TestPackageStrict(t *testing.T) {
	for _, change := range [][2]string{
		{`"version":1`, `"version":2`}, {`"label"`, `"Label"`}, {`"revision":2`, `"revision":0`},
		{`"gt"`, `"gt","op":"lt"`}, {`"threshold":5`, `"threshold":null`},
		{`"unit":"°C"`, `"expression":"x"`}, {`"forSeconds":30`, `"forSeconds":86401`},
		{`"forSeconds":30,`, ""}, {`"forSeconds":30`, `"forSeconds":null`},
		{`"major"`, `"unknown"`}, {`"temp"`, `"missing"`}, {`"label"`, `"token":"x","label"`},
	} {
		_, err := CompilePackage(strings.Replace(packageFile, change[0], change[1], 1))
		require.Error(t, err, change)
	}
	for _, suffix := range []string{"{}", strings.Repeat(" ", 32769-len(packageFile))} {
		_, err := CompilePackage(packageFile + suffix)
		require.Error(t, err)
	}
	_, err := CompilePackage(packageFile + strings.Repeat(" ", 32768-len(packageFile)))
	require.NoError(t, err)
}

func TestPackageRefusesLoss(t *testing.T) {
	for _, change := range [][2]string{
		{"30s", "30500ms"}, {"duration", "threshold"}, {"major", "other"},
		{`"hold"`, `"unknown":1,"hold"`}, {`"hold"`, `"count":2,"hold"`},
		{`"threshold":5`, `"thresholdAttr":"limit"`}, {`"metric":"temp"`, `"cel":"true"`},
		{`"alarmKey":"warm"`, `"alarmKeyTemplate":"series"`}, {`"warm"`, `""`},
		{`"type":"raiseAlarm"`, `"guard":"true","type":"raiseAlarm"`},
	} {
		r, m := packageSource()
		r.Definition = []byte(strings.Replace(packageRule, change[0], change[1], 1))
		text, err := ExportPackage("Cold room", 2, []SourceRule{r}, []SourceMetric{m})
		require.Error(t, err, change)
		require.Empty(t, text)
	}
	for _, edit := range []func(*SourceRule, *SourceMetric){
		func(r *SourceRule, m *SourceMetric) { r.Enabled = false },
		func(r *SourceRule, m *SourceMetric) { r.GroupScoped = true },
		func(r *SourceRule, m *SourceMetric) { m.Calculated = true },
		func(r *SourceRule, m *SourceMetric) { m.Key = "other" },
	} {
		r, m := packageSource()
		edit(&r, &m)
		_, err := ExportPackage("Cold room", 2, []SourceRule{r}, []SourceMetric{m})
		require.Error(t, err)
	}
}

func TestPackageComparison(t *testing.T) {
	r, m := packageSource()
	r.Definition = []byte(strings.Replace(packageRule, "30s", "30.5s", 1))
	text, err := ExportPackage("Cold room", 1, []SourceRule{r}, []SourceMetric{m})
	require.ErrorContains(t, err, "would change")
	require.Empty(t, text)
}

func TestPackageSharedReading(t *testing.T) {
	r, m := packageSource()
	other, _ := packageSource()
	other.Definition = []byte(strings.NewReplacer("warm", "cold", "gt", "lt").Replace(packageRule))
	text, err := ExportPackage("Cold room", 1, []SourceRule{r, other}, []SourceMetric{m})
	require.NoError(t, err)
	c, err := CompilePackage(text)
	require.NoError(t, err)
	require.Len(t, c.Recipe.Metrics, 1)
	require.Len(t, c.rules, 2)
	require.Equal(t, "cold", c.rules[1].Actions[0].RaiseAlarm.AlarmKey)
}

func TestPackageLimits(t *testing.T) {
	var selected []SourceRule
	var metrics []SourceMetric
	for i := range 9 {
		r, m := packageSource()
		m.Key = fmt.Sprintf("temp%d", i)
		r.Definition = []byte(strings.NewReplacer("temp", m.Key, "warm", fmt.Sprintf("warm%d", i),
			"duration", "threshold", `"hold":"30s",`, "").Replace(packageRule))
		selected = append(selected, r)
		metrics = append(metrics, m)
	}
	text, err := ExportPackage("Cold room", 2, selected[:8], metrics)
	require.NoError(t, err)
	c, err := CompilePackage(text)
	require.NoError(t, err)
	require.Len(t, c.rules, 8)
	require.Len(t, c.Recipe.Metrics, 8)
	require.Equal(t, rules.TypeThreshold, c.rules[0].Type)
	for field, extra := range map[string]string{
		"metrics": `{"key":"spare","dataType":"DOUBLE","unit":""}`,
		"alarms":  `{"key":"spare","metric":"temp0","op":"gt","threshold":1,"severity":"major","forSeconds":0}`,
	} {
		start := `"` + field + `":[`
		_, err := CompilePackage(strings.Replace(text, start, start+extra+",", 1))
		require.Error(t, err)
	}
	for _, selection := range [][]SourceRule{nil, selected, {selected[0], selected[0]}} {
		_, err := ExportPackage("Cold room", 2, selection, metrics)
		require.Error(t, err)
	}
	_, err = ExportPackage("Cold room", 2, selected[:1], append(metrics, metrics[0]))
	require.Error(t, err)
}
