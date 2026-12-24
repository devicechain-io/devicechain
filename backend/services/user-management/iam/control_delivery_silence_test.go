// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"maps"
	"testing"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
)

// Only an answer can show that an owner stopped taking part. A pod that hears
// from neither owner must not hold every enforced tenant.
func TestBackgroundLossNeedsAnAnswer(t *testing.T) {
	const dm, cd = cj.DeviceManagement, cj.CommandDelivery
	answer := cj.ReadinessEvidence{Tenant: "acme", Guard: cj.GuardArmed}
	trusted := []cr.Writer{{Name: "one", UID: "one", Trusted: true}}
	old := []cj.ReadinessBlocker{{Area: cd, Code: "LIVE_OLD_WRITER", Subject: "one"}}
	for name, tc := range map[string]struct {
		scan, probe cr.Census
		lost        bool
	}{
		"cut off from everything":      {},
		"both owners silent":           {scan: cr.Census{Writers: map[string][]cr.Writer{dm: trusted, cd: trusted}}},
		"only update-management heard": {scan: cr.Census{Evidence: map[string]cj.ReadinessEvidence{cj.UpdateManagement: {Tenant: "acme"}}}},
		"one owner answers the scan":   {scan: cr.Census{Evidence: map[string]cj.ReadinessEvidence{dm: answer}}, lost: true},
		"one owner answers the probe":  {probe: cr.Census{Evidence: map[string]cj.ReadinessEvidence{cd: answer}}, lost: true},
		"an old release answers":       {probe: cr.Census{Blockers: old}, lost: true},
		"an unqualified replica":       {scan: cr.Census{Writers: map[string][]cr.Writer{cd: {{Name: "rogue", UID: "rogue"}}}}, lost: true},
	} {
		t.Run(name, func(t *testing.T) {
			c := &Coordinator{capable: func(context.Context, string, ...string) cr.Census { return tc.probe }}
			reason, err := c.backgroundDeliveryLoss(t.Context(), tc.scan, "acme")
			if tc.lost {
				require.NoError(t, err)
				require.Equal(t, "PARTICIPATION_LOST", reason)
				return
			}
			require.ErrorIs(t, err, errActivationFenced, "retry")
			require.Empty(t, reason)
		})
	}
}

// Another replica supplied the evidence, so only the busy one is unverified.
func TestBackgroundLossAsksAgainForABusyReplica(t *testing.T) {
	c, _ := coordinatorFixture(t)
	good := c.census(t.Context(), "acme", 1)
	require.Contains(t, good.Evidence, cj.UpdateManagement, "it has no guard, and is no owner")
	scan, probe := good, good
	c.capable = func(context.Context, string, ...string) cr.Census { return probe }
	check := func(reason string, want error) {
		t.Helper()
		got, err := c.backgroundDeliveryLoss(t.Context(), scan, "acme")
		require.Equal(t, reason, got)
		require.ErrorIs(t, err, want)
	}
	check("", nil)
	busy := []cj.ReadinessBlocker{{Area: cj.CommandDelivery, Code: "WRITER_UNVERIFIED", Subject: "one"}}
	scan.Blockers = busy
	check("", errActivationFenced)
	probe.Blockers = busy
	check("PARTICIPATION_LOST", nil)

	probe = good
	scan.Evidence = maps.Clone(good.Evidence)
	e := scan.Evidence[cj.CommandDelivery]
	e.Guard = cj.GuardDormant
	scan.Evidence[cj.CommandDelivery] = e
	check("PARTICIPATION_LOST", nil) // the probe does not read the store
}
