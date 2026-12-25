// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
)

func TestSnapshotCreateClosed(t *testing.T) {
	const doc = `mutation($request: BulkChangeCreateRequest!) {
		createBulkChange(request: $request) { token }
	}`
	request := map[string]any{
		"token": "op", "name": "op", "kind": "config.set", "snapshotToken": "frozen", "deviceTokens": []any{},
		"configSet": map[string]any{"key": "site", "value": "north", "valueType": "STRING"},
	}
	vars := map[string]any{"request": request}
	claims := person(auth.DeviceWrite, auth.FleetOperate)
	ctx, _ := fleetWireCtx(t, claims)
	_, errs := execFleet(t, ctx, doc, vars)
	require.Len(t, errs, 1)
	require.Contains(t, errs[0], "BULK_CHANGES_NOT_ACTIVATED")
	request["deviceTokens"] = []any{"d1"}
	_, errs = execFleet(t, ctx, doc, vars)
	require.Len(t, errs, 1)
	require.Contains(t, errs[0], "provide one snapshot")
	request["deviceTokens"] = []any{}
	claims.ScopeAnchors = []string{"group:group"}
	_, errs = execFleet(t, auth.WithClaims(ctx, claims), doc, vars)
	require.Len(t, errs, 1)
	require.Contains(t, errs[0], auth.ErrScopeUnsupported.Error())
}

func TestSnapshotFieldsCannotFallBackToList(t *testing.T) {
	withEngine(t)
	ctx, api := fleetWireCtx(t, person(auth.DeviceWrite, auth.FleetOperate, auth.DeviceRead))
	for field, value := range map[string]any{"snapshotToken": "frozen", "snapshotKeys": []any{}, "snapshotWaves": []any{}} {
		t.Run(field, func(t *testing.T) {
			vars := fleetWireRequest("list", "d1")
			vars["request"].(map[string]any)[field] = value
			_, errs := execFleet(t, ctx, fleetWirePlan, vars)
			require.Len(t, errs, 1)
			require.Contains(t, errs[0], "snapshot review requires a sealed bulk change")
			_, errs = execFleet(t, ctx, fleetWireCreate, vars)
			require.Len(t, errs, 1)
			require.Contains(t, errs[0], "provide one snapshot")
		})
	}
	var count int64
	require.NoError(t, api.RDB.DB(ctx).Model(&model.FleetOperation{}).Count(&count).Error)
	require.Zero(t, count)
	for _, doc := range []string{fleetWirePlan, fleetWireCreate} {
		_, errs := execFleet(t, ctx, doc, fleetWireRequest("list", "d1"))
		require.Empty(t, errs)
	}
}

func TestBulkChangeSnapshotCapabilities(t *testing.T) {
	const query = `{ bulkChangeSnapshotCapabilities {
  contractVersion driverProtocol supportedKinds maxTargets maxKeys maxIntentBytes startActivated
} }`
	ctx := core.WithTenant(context.Background(), "acme")
	operator := auth.WithClaims(ctx, person(auth.FleetOperate))
	data, errs := execFleet(t, operator, query, nil)
	require.Empty(t, errs)
	var response struct {
		Capabilities *ledger.SnapshotPlanCapabilities `json:"bulkChangeSnapshotCapabilities"`
	}
	require.NoError(t, json.Unmarshal(data, &response))
	require.Equal(t, &ledger.SnapshotPlanCapabilities{
		ContractVersion: 2, DriverProtocol: 2, SupportedKinds: []string{"config.set"},
		MaxTargets: 256, MaxKeys: 16, MaxIntentBytes: 16384, StartActivated: false,
	}, response.Capabilities)
	require.False(t, response.Capabilities.CanStart("config.set"))

	_, errs = execFleet(t, auth.WithClaims(ctx, person(auth.DeviceRead)), query, nil)
	require.Len(t, errs, 1)
	scoped := person(auth.FleetOperate)
	scoped.ScopeAnchors = []string{"group:group"}
	_, errs = execFleet(t, auth.WithClaims(ctx, scoped), query, nil)
	require.Len(t, errs, 1)

	// A predecessor has no discovery field. Its GraphQL error supplies no capability.
	const field = `    """Snapshot bulk change capabilities of the answering build, covered from v1.18. Snapshot execution remains opt-in Preview. Requires fleet:operate. Scoped members are refused. A missing answer leaves snapshot bulk changes unavailable."""
    bulkChangeSnapshotCapabilities: BulkChangeSnapshotCapabilities!
`
	priorSDL := strings.Replace(SchemaContent, field, "", 1)
	require.NotEqual(t, SchemaContent, priorSDL)
	prior := gqlcore.MustParseSchema(priorSDL, &SchemaResolver{}).Exec(operator, query, "", nil)
	require.NotEmpty(t, prior.Errors)
	require.Empty(t, prior.Data)
	response.Capabilities = nil
	require.False(t, response.Capabilities.CanStart("config.set"))
}
