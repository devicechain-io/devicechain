// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package admin

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
)

func TestPostgresLegacyTierSavePreservesFleetCeilings(t *testing.T) {
	e := newPostgresPlaneEnv(t)
	ctx := core.WithSystemContext(t.Context())
	const token = "it-silver"
	const limits = `{"fleetTargetsPerOperation":101,"fleetUnpostedLines":202,"fleetEvidenceOpenLines":303,"fleetRetainedLines":404,"fleetAttemptsPerSecond":5}`

	// Pause v1.16 after its read. Its Save writes every column it knows,
	// including config even on a rename. Only v1.17 knows about revision.
	stale, err := e.s.iam.TenantTierByToken(ctx, token)
	require.NoError(t, err)
	current, err := e.s.UpdateTenantTier(ctx, token, &TierUpdateRequest{Config: graphql.OptionalStringOf(limits)})
	require.NoError(t, err)
	require.Len(t, current.Config, 5)
	stale.Name.String, stale.Name.Valid = "renamed", true
	require.NoError(t, e.db.WithContext(ctx).Omit("Revision").Save(stale).Error)
	got, err := e.s.iam.TenantTierByToken(ctx, token)
	require.NoError(t, err)
	require.Equal(t, "renamed", got.Name.String)
	require.Equal(t, current.Config, got.Config)

	// Replay on a populated tier. A stale copy now contains all five keys.
	require.NoError(t, schema.NewTierFleetGuardMigration().Migrate(e.db))
	cleared, err := e.s.UpdateTenantTier(ctx, token, &TierUpdateRequest{Config: graphql.OptionalString{Set: true}})
	require.NoError(t, err)
	require.Empty(t, cleared.Config)
	got.Name.String = "after clear"
	require.NoError(t, e.db.WithContext(ctx).Omit("Revision").Save(got).Error)
	after, err := e.s.iam.TenantTierByToken(ctx, token)
	require.NoError(t, err)
	require.Equal(t, "after clear", after.Name.String)
	require.Empty(t, after.Config)

	// Preserve a changed value and four omissions while still accepting a
	// legacy edit to a setting both releases understand.
	_, err = e.s.UpdateTenantTier(ctx, token, &TierUpdateRequest{Config: graphql.OptionalStringOf(`{"fleetUnpostedLines":12}`)})
	require.NoError(t, err)
	got.Config["shedPriority"] = 23
	require.NoError(t, e.db.WithContext(ctx).Omit("Revision").Save(got).Error)
	after, err = e.s.iam.TenantTierByToken(ctx, token)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"fleetUnpostedLines": float64(12), "shedPriority": float64(23)}, after.Config)
}
