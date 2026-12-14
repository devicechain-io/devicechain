// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFleetPostgresConcurrentMembershipPosters(t *testing.T) {
	if !inFleetMembershipPreview(t) {
		return
	}
	p := newPostPG(t, "legacy")
	group, err := p.api.CreateEntityGroup(p.ctx, &EntityGroupCreateRequest{Token: "north", MemberType: "device"})
	require.NoError(t, err)
	base := &postEnv{api: p.api, ctx: p.ctx, dev: p.devs[0], lease: p.lease}
	e := startFacetFleet(t, base, membershipRequest("join", "ADD", base.dev.Token))
	cleanupFleetTestOperation(t, e.api, e.ctx, e.op.Token)

	const posters = 6
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]FleetPostResult, posters)
	errs := make([]error, posters)
	for i := range posters {
		wg.Go(func() {
			<-start
			results[i], errs[i] = e.api.PostFleetLine(e.ctx, e.op.ID, e.line.ID, e.lease)
		})
	}
	close(start)
	wg.Wait()
	winners := 0
	for i, result := range results {
		require.NoError(t, errs[i])
		switch result.Outcome {
		case FleetPosted:
			winners++
		case FleetPostBusy, FleetPostLostRace:
		default:
			t.Fatalf("poster %d: %v", i, result)
		}
	}
	require.Equal(t, 1, winners)
	require.Equal(t, "SERVER_APPLIED", e.reload(t).Settlement.String)
	assertFleetMembership(t, e, group, 1, 1)
}
