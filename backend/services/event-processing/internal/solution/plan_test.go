// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package solution

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// Return the actual stored objects, so edits through aliases count as writes.
type planStore struct {
	*PackageTarget
	reads int
	err   error
}

func (s *planStore) ReadTarget(ctx context.Context, tenant, profile string) (*PackageTarget, error) {
	s.reads++
	if tenant != "local" || profile != "fridge" {
		return nil, errors.New("private lookup detail")
	}
	return s.PackageTarget, s.err
}

func planInput() (context.Context, *planStore, PackageBindings) {
	ctx := auth.WithClaims(core.WithTenant(context.Background(), "local"), &auth.Claims{
		Tenant: "local", Username: "pat", TokenType: auth.TokenTypeAccess, Authorities: []string{string(auth.DeviceRead)},
	})
	m := &TargetMetric{Tenant: "local", ProfileID: 42, Measured: true,
		Metric: Metric{Key: "room_c", DataType: "DOUBLE", Unit: "°C"}}
	s := &planStore{PackageTarget: &PackageTarget{
		Tenant: "local", Profile: "fridge", ProfileID: 42, Version: 3, Protected: true, Clean: true,
		RaiseAlarm: true, Metrics: []*TargetMetric{m}, TakenTokens: map[string]bool{"taken": true},
	}}
	return ctx, s, PackageBindings{Profile: "fridge", Metrics: map[string]string{"temp": "room_c"},
		Tokens: map[string]string{"warm": "local-rule"}}
}

func TestPackagePlanReadOnly(t *testing.T) {
	for _, change := range []string{"valid", "wrong unit", "unsupported"} {
		ctx, s, b := planInput()
		switch change {
		case "wrong unit":
			s.Metrics[0].Unit = "K"
		case "unsupported":
			s.RaiseAlarm = false
		}
		_, before, _ := planInput()
		before.Metrics[0].Unit, before.RaiseAlarm = s.Metrics[0].Unit, s.RaiseAlarm
		p, err := PlanPackage(ctx, s, packageFile, b, time.Second)
		require.NoError(t, err)
		require.Equal(t, before.PackageTarget, s.PackageTarget)
		require.Equal(t, 1, s.reads)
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
	s.Metrics[0].Unit = "°F"
	p, err := PlanPackage(ctx, s, packageFile, b, time.Second)
	require.NoError(t, err)
	require.Contains(t, p[0].Refusals, "The measurement unit does not match.")
	require.Nil(t, p[0].Create)
}

func TestPackagePlanUnsupportedAction(t *testing.T) {
	ctx, s, b := planInput()
	s.RaiseAlarm = false
	p, err := PlanPackage(ctx, s, packageFile, b, time.Second)
	require.NoError(t, err)
	require.Contains(t, p[0].Refusals, "This profile cannot raise alarms.")
	require.Nil(t, p[0].Create)
}

func TestPackagePlanSameTokenOtherTenant(t *testing.T) {
	ctx, s, b := planInput()
	s.Tenant, s.Metrics[0].Tenant = "other", "other"
	p, err := PlanPackage(ctx, s, packageFile, b, time.Second)
	require.ErrorContains(t, err, "profile")
	require.Empty(t, p)
	require.Equal(t, 1, s.reads)
}

func TestPackagePlanAllReasons(t *testing.T) {
	ctx, s, b := planInput()
	s.Clean, s.Protected, s.RaiseAlarm = false, false, false
	s.Metrics[0].Measured = false
	s.Metrics[0].DataType, s.Metrics[0].Unit = "INT", "K"
	b.Tokens["warm"] = "taken"
	p, err := PlanPackage(ctx, s, packageFile, b, time.Second)
	require.NoError(t, err)
	require.Len(t, p[0].Refusals, 7)
	require.Nil(t, p[0].Create)
}

func TestPackagePlanMissingAndAmbiguous(t *testing.T) {
	ctx, s, b := planInput()
	p, err := PlanPackage(ctx, s, packageFile, PackageBindings{}, time.Second)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"profile", "measurement", "rule token"}, p[0].Missing)
	require.Zero(t, s.reads)
	for _, metrics := range [][]*TargetMetric{nil, {s.Metrics[0], s.Metrics[0]}} {
		s.Metrics = metrics
		p, err = PlanPackage(ctx, s, packageFile, b, time.Second)
		require.NoError(t, err)
		require.NotEmpty(t, p[0].Refusals)
		require.Nil(t, p[0].Create)
	}
}

func TestPackagePlanConflicts(t *testing.T) {
	ctx, s, b := planInput()
	r := &TargetRule{Tenant: "local", Token: "existing", ProfileID: 42, Enabled: true, ProfileWide: true}
	r.Definition = []byte(strings.Replace(packageRule, "temp", "room_c", 1))
	s.Rules = []*TargetRule{r}
	for _, same := range []bool{true, false} {
		p, err := PlanPackage(ctx, s, packageFile, b, time.Second)
		require.NoError(t, err)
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
	p, err := PlanPackage(ctx, s, file, b, time.Second)
	require.NoError(t, err)
	require.Len(t, p, 2)
	require.NotNil(t, p[0].Create)
	require.Nil(t, p[1].Create)
	require.Equal(t, []string{"rule token"}, p[1].Missing)
	b.Tokens["cold"] = "local-rule"
	p, err = PlanPackage(ctx, s, file, b, time.Second)
	require.NoError(t, err)
	for _, item := range p {
		require.Nil(t, item.Create)
		require.NotEmpty(t, item.Refusals)
	}
}

func TestPackagePlanEarlyLimits(t *testing.T) {
	ctx, s, b := planInput()
	for _, file := range []string{strings.Repeat("x", maxRecipeBytes+1),
		strings.Replace(packageFile, `"alarms":[`, `"alarms":[`+strings.Repeat(`{"secret":1},`, 8), 1),
		strings.Replace(packageFile, `"metrics":[`, `"metrics":[`+strings.Repeat(`{"secret":1},`, 8), 1),
		strings.Replace(packageFile, `"severity"`, `"command":"private","severity"`, 1)} {
		p, err := PlanPackage(ctx, s, file, b, time.Second)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "private")
		if strings.Contains(file, "secret") {
			require.ErrorContains(t, err, "eight")
		}
		require.Empty(t, p)
	}
	require.Zero(t, s.reads)
}

func TestPackagePlanAuthorityBeforeRead(t *testing.T) {
	for _, change := range []func(*auth.Claims){
		func(c *auth.Claims) { c.Tenant = "other" },
		func(c *auth.Claims) { c.Authorities = nil },
		func(c *auth.Claims) { c.Username = auth.ServiceAccountSubjectPrefix + "unit" },
		func(c *auth.Claims) { c.ScopeAnchors = []string{"customer:one"} },
		func(c *auth.Claims) { c.TokenType = auth.TokenTypeService },
	} {
		ctx, s, b := planInput()
		c, _ := auth.ClaimsFromContext(ctx)
		change(c)
		p, err := PlanPackage(ctx, s, packageFile, b, time.Second)
		require.Error(t, err)
		require.Empty(t, p)
		require.Zero(t, s.reads)
	}
}

func TestPackagePlanUnavailable(t *testing.T) {
	ctx, s, b := planInput()
	s.err = errors.New("private lookup detail")
	p, err := PlanPackage(ctx, s, packageFile, b, time.Second)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "private")
	require.Empty(t, p)
	s.err = nil
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	p, err = PlanPackage(stopped, s, packageFile, b, time.Second)
	require.NoError(t, err)
	require.NotEmpty(t, p[0].Refusals)
	require.Nil(t, p[0].Create)
}
