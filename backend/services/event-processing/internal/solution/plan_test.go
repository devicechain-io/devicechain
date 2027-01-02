// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package solution

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/solutionwire"
	"github.com/stretchr/testify/require"
)

type PackageBindings = solutionwire.PackageBindings
type TargetMetric = solutionwire.TargetMetric
type TargetRule = solutionwire.TargetRule

func planInput() (context.Context, *solutionwire.PackageTarget, PackageBindings) {
	ctx := core.WithTenant(context.Background(), "local")
	m := &TargetMetric{Tenant: "local", ProfileID: 42, Measured: true,
		Metric: Metric{Key: "room_c", DataType: "DOUBLE", Unit: "°C"}}
	s := &solutionwire.PackageTarget{
		Tenant: "local", Profile: "fridge", ProfileID: 42, Version: 3, Protected: true, Clean: true,
		RaiseAlarm: true, Metrics: []*TargetMetric{m}, TakenTokens: map[string]bool{"taken": true},
	}
	return ctx, s, PackageBindings{Profile: "fridge", Metrics: map[string]string{"temp": "room_c"},
		Tokens: map[string]string{"warm": "local-rule"}}
}

func planSnapshot(ctx context.Context, s *solutionwire.PackageTarget, file string, b PackageBindings) ([]solutionwire.RulePlan, solutionwire.Refusal) {
	out := PlanPackage(ctx, solutionwire.PlanRequest{Target: s, PackageJSON: file, Bindings: b}, time.Second)
	return out.Alarms, out.Refusal
}

func TestPackagePlanReadOnly(t *testing.T) {
	for _, change := range []string{"valid", "wrong unit", "unsupported"} {
		ctx, s, b := planInput()
		switch change {
		case "wrong unit":
			s.Metrics[0].Metric.Unit = "K"
		case "unsupported":
			s.RaiseAlarm = false
		}
		_, before, _ := planInput()
		before.Metrics[0].Metric.Unit, before.RaiseAlarm = s.Metrics[0].Metric.Unit, s.RaiseAlarm
		p, err := planSnapshot(ctx, s, packageFile, b)
		require.Empty(t, err)
		require.Equal(t, before, s)
		require.Len(t, p, 1)
		if change != "valid" {
			require.Nil(t, p[0].Create)
			continue
		}
		require.Empty(t, p[0].Refusals)
		require.NotNil(t, p[0].Create)
		require.Equal(t, "local-rule", p[0].Create.Token)
		require.JSONEq(t, strings.NewReplacer("Warm", "warm", "temp", "room_c").Replace(packageRule), string(p[0].Create.Definition))
		require.Len(t, p[0].Checks, 4)
		for _, c := range p[0].Checks {
			require.True(t, c.Passed)
		}
	}
}

func TestPackagePlanUnitMismatch(t *testing.T) {
	ctx, s, b := planInput()
	s.Metrics[0].Metric.Unit = "°F"
	p, err := planSnapshot(ctx, s, packageFile, b)
	require.Empty(t, err)
	require.Contains(t, p[0].Refusals, solutionwire.RuleRefusal("METRIC_UNIT_DIFFERS"))
	require.Nil(t, p[0].Create)
}

func TestPackagePlanUnsupportedAction(t *testing.T) {
	ctx, s, b := planInput()
	s.RaiseAlarm = false
	p, err := planSnapshot(ctx, s, packageFile, b)
	require.Empty(t, err)
	require.Contains(t, p[0].Refusals, solutionwire.RuleRefusal("ALARMS_NOT_ALLOWED"))
	require.Nil(t, p[0].Create)
}

func TestPackagePlanSameTokenOtherTenant(t *testing.T) {
	ctx, s, b := planInput()
	s.Tenant, s.Metrics[0].Tenant = "other", "other"
	p, err := planSnapshot(ctx, s, packageFile, b)
	require.EqualValues(t, "PROFILE_UNAVAILABLE", err)
	require.Empty(t, p)
}

func TestPackagePlanAllReasons(t *testing.T) {
	ctx, s, b := planInput()
	s.Clean, s.Protected, s.RaiseAlarm = false, false, false
	s.Metrics[0].Measured = false
	s.Metrics[0].Metric.DataType, s.Metrics[0].Metric.Unit = "INT", "K"
	b.Tokens["warm"] = "taken"
	p, err := planSnapshot(ctx, s, packageFile, b)
	require.Empty(t, err)
	require.Len(t, p[0].Refusals, 7)
	require.Nil(t, p[0].Create)
}

func TestPackagePlanMissingAndAmbiguous(t *testing.T) {
	ctx, s, b := planInput()
	p, err := planSnapshot(ctx, s, packageFile, PackageBindings{})
	require.Empty(t, err)
	require.ElementsMatch(t, []solutionwire.Missing{"PROFILE", "MEASUREMENT", "RULE_TOKEN"}, p[0].Missing)
	for _, metrics := range [][]*TargetMetric{nil, {s.Metrics[0], s.Metrics[0]}} {
		s.Metrics = metrics
		p, err = planSnapshot(ctx, s, packageFile, b)
		require.Empty(t, err)
		require.NotEmpty(t, p[0].Refusals)
		require.Nil(t, p[0].Create)
	}
}

// A rule with the same numbers on a measurement in another unit is not the alarm of the file.
func TestPackagePlanUnitMismatchIsNotPresent(t *testing.T) {
	ctx, s, b := planInput()
	r := &TargetRule{Tenant: "local", Token: "existing", ProfileID: 42, Enabled: true, ProfileWide: true}
	r.Definition = []byte(strings.Replace(packageRule, "temp", "room_c", 1))
	s.Rules = []*TargetRule{r}
	s.Metrics[0].Metric.Unit = "°F"
	p, err := planSnapshot(ctx, s, packageFile, b)
	require.Empty(t, err)
	require.False(t, p[0].Identical)
	require.Contains(t, p[0].Refusals, solutionwire.RuleRefusal("METRIC_UNIT_DIFFERS"))
	require.Contains(t, p[0].Refusals, solutionwire.RuleRefusal("ALARM_KEY_IN_USE"))
}

func TestPackagePlanConflicts(t *testing.T) {
	ctx, s, b := planInput()
	r := &TargetRule{Tenant: "local", Token: "existing", ProfileID: 42, Enabled: true, ProfileWide: true}
	r.Definition = []byte(strings.Replace(packageRule, "temp", "room_c", 1))
	s.Rules = []*TargetRule{r}
	for _, same := range []bool{true, false} {
		p, err := planSnapshot(ctx, s, packageFile, b)
		require.Empty(t, err)
		require.Nil(t, p[0].Create)
		require.Equal(t, same, p[0].Identical)
		require.NotEmpty(t, p[0].Refusals)
		r.Enabled = false
	}
}

func TestPackagePlanSeparateRules(t *testing.T) {
	ctx, s, b := planInput()
	second := strings.NewReplacer("warm", "cold", "gt", "lt").Replace(packageFile)
	file := strings.TrimSuffix(packageFile, "]}") + "," + strings.Split(second, `"alarms":[`)[1]
	p, err := planSnapshot(ctx, s, file, b)
	require.Empty(t, err)
	require.Len(t, p, 2)
	require.NotNil(t, p[0].Create)
	require.Nil(t, p[1].Create)
	require.Equal(t, []solutionwire.Missing{"RULE_TOKEN"}, p[1].Missing)
	b.Tokens["cold"] = "local-rule"
	p, err = planSnapshot(ctx, s, file, b)
	require.Empty(t, err)
	for _, item := range p {
		require.Nil(t, item.Create)
		require.NotEmpty(t, item.Refusals)
	}
}

func TestPackagePlanEarlyLimits(t *testing.T) {
	ctx, s, b := planInput()
	for _, file := range []string{strings.Repeat("x", solutionwire.MaxFileBytes+1),
		strings.Replace(packageFile, `"alarms":[`, `"alarms":[`+strings.Repeat(`{"secret":1},`, 8), 1),
		strings.Replace(packageFile, `"metrics":[`, `"metrics":[`+strings.Repeat(`{"secret":1},`, 8), 1),
		strings.Replace(packageFile, `"severity"`, `"command":"private","severity"`, 1)} {
		p, err := planSnapshot(ctx, s, file, b)
		require.NotEmpty(t, err)
		require.NotContains(t, string(err), "private")
		if strings.Contains(file, "secret") {
			require.EqualValues(t, "TOO_MANY", err)
		}
		require.Empty(t, p)
	}
}

func TestPackagePlanUnavailable(t *testing.T) {
	ctx, s, b := planInput()
	p, err := planSnapshot(ctx, nil, packageFile, b)
	require.EqualValues(t, "PROFILE_UNAVAILABLE", err)
	require.Empty(t, p)
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	p, err = planSnapshot(stopped, s, packageFile, b)
	require.Empty(t, err)
	require.NotEmpty(t, p[0].Refusals)
	require.Nil(t, p[0].Create)
}
