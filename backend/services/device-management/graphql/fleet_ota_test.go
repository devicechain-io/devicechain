// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
)

func TestBulkChangeOTAVisibility(t *testing.T) {
	writer := person(auth.DeviceWrite, auth.FleetOperate, auth.ArtifactWrite, auth.ArtifactRead, auth.DeviceRead)
	writer.Tenant = "acme"
	ctx, api := fleetWireCtx(t, writer)
	request := map[string]any{"token": "install", "name": "OTA", "kind": "ota.assign", "deviceTokens": []any{"d1"},
		"otaAssign": map[string]any{"artifactToken": "fw", "maxInFlight": 1}}
	vars := map[string]any{"request": request}
	calls := 0
	api.OTAEligibility = func(context.Context, string) (model.FleetOTAArtifact, []string, error) {
		calls++
		return model.FleetOTAArtifact{ArtifactID: "9", ArtifactToken: "fw", Component: "firmware", Digest: "sha256:" + strings.Repeat("b", 64), MinimumTrust: "SIGNED"}, []string{"prof"}, nil
	}
	require.False(t, ledger.Executable("ota.assign"))
	for _, query := range []string{fleetWirePlan, fleetWireCreate} {
		_, errs := execFleet(t, ctx, query, vars)
		require.Len(t, errs, 1)
		require.Contains(t, errs[0], model.FleetCodeKindNotExecutable)
	}
	require.Zero(t, calls)

	withEngine(t)
	weak := person(auth.DeviceWrite, auth.FleetOperate, auth.DeviceRead)
	weak.Tenant = "acme"
	noArtifact := auth.WithClaims(ctx, weak)
	for _, query := range []string{fleetWirePlan, fleetWireCreate} {
		_, errs := execFleet(t, noArtifact, query, vars)
		require.NotEmpty(t, errs)
	}
	require.Zero(t, calls)
	request["devicesSetEnabled"] = map[string]any{"enabled": true}
	_, errs := execFleet(t, ctx, fleetWirePlan, vars)
	require.NotEmpty(t, errs)
	delete(request, "devicesSetEnabled")
	data, errs := execFleet(t, ctx, `query($request:BulkChangeCreateRequest!){planBulkChange(request:$request){otaContract}}`, vars)
	require.Empty(t, errs)
	require.Contains(t, string(data), "minimumTrust")
	_, errs = execFleet(t, ctx, fleetWireCreate, vars)
	require.Empty(t, errs)
	require.Equal(t, 2, calls)
	for _, query := range []string{
		`{bulkChange(token:"install"){contract}}`,
		`{bulkChangeLines(token:"install",criteria:{pageNumber:1,pageSize:5}){results{ordinal}}}`,
	} {
		_, errs = execFleet(t, noArtifact, query, nil)
		require.NotEmpty(t, errs)
		_, errs = execFleet(t, ctx, query, nil)
		require.Empty(t, errs)
	}
	const list = `{bulkChanges(criteria:{pageNumber:1,pageSize:5}){results{token} pagination{totalRecords}}}`
	data, errs = execFleet(t, noArtifact, list, nil)
	require.Empty(t, errs)
	require.JSONEq(t, `{"bulkChanges":{"results":[],"pagination":{"totalRecords":0}}}`, string(data))
	data, errs = execFleet(t, ctx, list, nil)
	require.Empty(t, errs)
	require.Contains(t, string(data), "install")
	stopper := auth.WithClaims(ctx, person(auth.DeviceWrite))
	data, errs = execFleet(t, stopper, `mutation{abortBulkChange(token:"install"){contract}}`, nil)
	require.NotEmpty(t, errs)
	require.NotContains(t, string(data), "minimumTrust")
	op, err := api.FleetOperationByToken(ctx, "install")
	require.NoError(t, err)
	require.Equal(t, model.FleetDispatchAborted, op.Dispatch)
}
