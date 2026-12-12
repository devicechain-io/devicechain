// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
)

func TestFacetBulkPostDeliversCommittedDesiredConfiguration(t *testing.T) {
	p := facetFleetFixture(t)
	declareFleetFacet(t, p, "k", "STRING")
	require.Equal(t, FleetPosted, p.post(t).Outcome)
	prior := desiredOf(t, p.api, p.ctx, p.dev.Token)

	e := startFacetFleet(t, p, facetFleetRequest("facet-config", "k", "STRING", "updated", p.dev.Token))
	publisher := &recordingDesired{}
	e.api.DeviceDesiredPublisher = publisher
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	require.Equal(t, string(ledger.SettlementServerApplied), e.reload(t).Settlement.String)
	require.Equal(t, FleetPostLostRace, e.post(t).Outcome)

	committed := desiredOf(t, e.api, e.ctx, e.dev.Token)
	require.Equal(t, prior.Revision+1, committed.Revision)
	require.JSONEq(t, `{"k":"updated"}`, committed.Document)
	require.Equal(t, []sentRevision{{
		token: e.dev.Token, revision: committed.Revision, digest: committed.Digest, document: committed.Document,
	}}, publisher.snapshot())
}

func TestFacetBulkPlanBoundsRawStringBeforeTrimming(t *testing.T) {
	api, ctx := fleetFixture(t, 1)
	require.NoError(t, api.RDB.Database.AutoMigrate(&FacetKey{}))
	declareFleetFacet(t, &postEnv{api: api, ctx: ctx}, "region", "STRING")

	atLimit := strings.Repeat(" ", MaxAttributeValueBytes-1) + "x"
	req := facetFleetRequest("raw-limit", "region", "STRING", atLimit, "d1")
	plan, err := api.PlanFleetOperation(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 1, plan.Admitted)
	require.JSONEq(t, `{"key":"region","valueType":"STRING","value":"x"}`, plan.Intent)

	req.FacetsSet.Value = atLimit + " "
	_, err = api.PlanFleetOperation(ctx, req)
	requireFleetCode(t, err, FleetCodeInvalidRequest)
}
