// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
)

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
	const field = `    """Preview. Snapshot bulk change capabilities of the answering build. Requires fleet:operate. A missing answer leaves snapshot bulk changes unavailable."""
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
