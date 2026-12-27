// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The server reads the canary group's published version, so an unpublished draft of the group cannot
// send other devices first, and freezes it when the rollout is created.
func TestACanaryGroupIsResolvedWhenTheRolloutIsCreated(t *testing.T) {
	e := newRolloutEnv(t, 4)
	ctx := tenantCtx("acme")
	e.groups.set("acme", "lab", "dev-2", "dev-3")
	e.groups.set("acme", "elsewhere", "dev-2", "dev-far")
	e.groups.set("acme", "empty")
	group := func(name string) *string { return &name }
	create := func(token string, canaries ...RolloutCohort) (*UpdateRolloutView, error) {
		return e.api.CreateRollout(ctx, RolloutCreateRequest{Token: token, ArtifactToken: "fw-2", GroupToken: "fleet", MaxInFlight: 4,
			Cohorts: append(canaries, RolloutCohort{Name: "rest", Percentage: 100})})
	}
	_, err := create("r1", RolloutCohort{Name: "lab", GroupToken: group("lab"), ManualPromotion: true})
	require.NoError(t, err)
	e.groups.set("acme", "lab", "dev-0")
	plan, err := e.rollout(t, "r1").Rollout.Cohorts()
	require.NoError(t, err)
	require.Equal(t, []string{"dev-2", "dev-3"}, plan[0].DeviceTokens)
	require.True(t, plan[0].ManualPromotion)

	for name, tc := range map[string]struct {
		cohorts []RolloutCohort
		says    string
	}{
		"a device outside the fleet": {[]RolloutCohort{{Name: "c", GroupToken: group("elsewhere")}}, "dev-far"},
		"an empty group":             {[]RolloutCohort{{Name: "c", GroupToken: group("empty")}}, "no devices"},
		"two selectors":              {[]RolloutCohort{{Name: "c", GroupToken: group("lab"), Percentage: 5}}, "a group, devices or a percentage"},
		"a device in two groups":     {[]RolloutCohort{{Name: "c", GroupToken: group("lab")}, {Name: "d", GroupToken: group("lab")}}, "unique"},
		"no such name":               {[]RolloutCohort{{Name: "c", GroupToken: group("")}}, "groupToken"},
	} {
		_, err := create("bad", tc.cohorts...)
		var refusal *RefusalError
		require.ErrorAs(t, err, &refusal, name)
		require.ErrorContains(t, err, tc.says, name)
	}
}
