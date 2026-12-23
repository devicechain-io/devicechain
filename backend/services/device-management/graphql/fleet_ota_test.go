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
		return model.FleetOTAArtifact{ArtifactID: "9", ArtifactToken: "fw", Component: "firmware", Digest: "sha256:" + strings.Repeat("b", 64), MinimumTrust: "SIGNED", SignerToken: "signer"}, []string{"prof"}, nil
	}
	require.False(t, ledger.Executable("ota.assign"))
	for _, query := range []string{fleetWirePlan, fleetWireCreate} {
		_, errs := execFleet(t, ctx, query, vars)
		require.Len(t, errs, 1)
		require.Equal(t, model.FleetCodeKindNotExecutable, strings.SplitN(errs[0], "|", 2)[0])
	}
	require.Zero(t, calls)

	withEngine(t)
	weak := person(auth.DeviceWrite, auth.FleetOperate, auth.DeviceRead)
	weak.Tenant = "acme"
	noArtifact := auth.WithClaims(ctx, weak)
	for _, query := range []string{fleetWirePlan, fleetWireCreate} {
		_, errs := execFleet(t, noArtifact, query, vars)
		require.Len(t, errs, 1)
		require.Equal(t, "FORBIDDEN", strings.SplitN(errs[0], "|", 2)[0])
	}
	require.Zero(t, calls)
	request["devicesSetEnabled"] = map[string]any{"enabled": true}
	_, errs := execFleet(t, ctx, fleetWirePlan, vars)
	require.Len(t, errs, 1)
	require.Equal(t, model.FleetCodeInvalidRequest, strings.SplitN(errs[0], "|", 2)[0])
	delete(request, "devicesSetEnabled")
	const planContract = `query($request:BulkChangeCreateRequest!){planBulkChange(request:$request){otaContract}}`
	t.Run("write without read", func(t *testing.T) {
		writeOnly := person(auth.DeviceWrite, auth.FleetOperate, auth.ArtifactWrite)
		writeOnly.Tenant = "acme"
		data, errs := execFleet(t, auth.WithClaims(ctx, writeOnly), planContract, vars)
		require.Empty(t, errs)
		require.JSONEq(t, `{"planBulkChange":{"otaContract":null}}`, string(data))
	})
	data, errs := execFleet(t, ctx, planContract, vars)
	require.Empty(t, errs)
	require.Contains(t, string(data), "minimumTrust")
	_, errs = execFleet(t, ctx, fleetWireCreate, vars)
	require.Empty(t, errs)
	require.Equal(t, 3, calls)
	for _, query := range []string{
		`{bulkChange(token:"install"){contract}}`,
		`{bulkChangeLines(token:"install",criteria:{pageNumber:1,pageSize:5}){results{ordinal}}}`,
	} {
		_, errs = execFleet(t, noArtifact, query, nil)
		require.Len(t, errs, 1)
		require.Equal(t, "FORBIDDEN", strings.SplitN(errs[0], "|", 2)[0])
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
	require.Equal(t, []string{"FORBIDDEN|the operation succeeded but reading its result requires artifact:read"}, errs)
	require.NotContains(t, string(data), "minimumTrust")
	op, err := api.FleetOperationByToken(ctx, "install")
	require.NoError(t, err)
	require.Equal(t, model.FleetDispatchAborted, op.Dispatch)
}

func TestBulkChangeOTADormantAbort(t *testing.T) {
	ctx, api := fleetWireCtx(t, person(auth.DeviceWrite))
	require.False(t, ledger.Executable(model.FleetKindOTAAssign))
	op := &model.FleetOperation{Token: "install", Kind: model.FleetKindOTAAssign, TargetKind: "DEVICE_LIST", DriverProtocol: 4, Dispatch: model.FleetDispatchRunning}
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Create(op).Error)
	require.NoError(t, db.Create(&model.FleetOperationRuntime{OperationId: int64(op.ID)}).Error)
	_, errs := execFleet(t, ctx, `mutation{abortBulkChange(token:"install"){dispatch}}`, nil)
	require.Len(t, errs, 1)
	require.Equal(t, model.FleetCodeNewerThanServer, strings.SplitN(errs[0], "|", 2)[0])
	require.NoError(t, db.First(op, op.ID).Error)
	require.Equal(t, model.FleetDispatchRunning, op.Dispatch)
	_, errs = execFleet(t, ctx, `mutation{pauseBulkChange(token:"install"){contract}}`, nil)
	require.Equal(t, []string{"FORBIDDEN|the operation succeeded but reading its result requires artifact:read"}, errs)
	require.NoError(t, db.First(op, op.ID).Error)
	require.Equal(t, model.FleetDispatchPaused, op.Dispatch)
}
