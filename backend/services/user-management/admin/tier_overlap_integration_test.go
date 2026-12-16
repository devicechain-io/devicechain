// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package admin

import (
	"testing"
	"time"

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

// tierConfigIs reports whether the stored config equals want as JSON, or is
// SQL NULL when want is empty.
func tierConfigIs(t *testing.T, e *planeEnv, token, want string) {
	t.Helper()
	var ok bool
	q := "SELECT config IS NULL FROM iam_tenant_tiers WHERE token = ?"
	args := []any{token}
	if want != "" {
		q = "SELECT config::jsonb = ?::jsonb FROM iam_tenant_tiers WHERE token = ?"
		args = []any{want, token}
	}
	require.NoError(t, e.db.Raw(q, args...).Row().Scan(&ok))
	require.True(t, ok, "config of %s, want %q", token, want)
}

// Legacy saves against every empty spelling the nullable text column can
// hold, and a legacy clear, all at an unchanged revision.
func TestPostgresLegacyTierSaveEmptyConfigSpellings(t *testing.T) {
	e := newPostgresPlaneEnv(t)
	const token = "it-silver"
	set := func(config any) {
		t.Helper()
		require.NoError(t, e.db.Exec("UPDATE iam_tenant_tiers SET config = ?, revision = revision + 1 WHERE token = ?", config, token).Error)
	}
	legacy := func(config any) error {
		return e.db.Exec("UPDATE iam_tenant_tiers SET config = ?, name = 'legacy' WHERE token = ?", config, token).Error
	}
	for _, c := range []struct {
		name, stored string
		storedNull   bool
		incoming     any
		want         string
	}{
		{name: "empty string stored", stored: "", incoming: `{"shedPriority":1}`, want: `{"shedPriority":1}`},
		{name: "blank stored", stored: "  ", incoming: `{"shedPriority":2}`, want: `{"shedPriority":2}`},
		{name: "legacy clear keeps ceilings", stored: `{"fleetUnpostedLines":7,"shedPriority":1}`, incoming: nil, want: `{"fleetUnpostedLines":7}`},
		{name: "legacy json null keeps ceilings", stored: `{"fleetUnpostedLines":7}`, incoming: "null", want: `{"fleetUnpostedLines":7}`},
		{name: "legacy empty string keeps ceilings", stored: `{"fleetRetainedLines":3}`, incoming: "", want: `{"fleetRetainedLines":3}`},
		{name: "stale ceiling over null", storedNull: true, incoming: `{"fleetUnpostedLines":9}`, want: ""},
		{name: "stale ceiling over json null", stored: "null", incoming: `{"fleetUnpostedLines":9,"shedPriority":4}`, want: `{"shedPriority":4}`},
		{name: "stale ceiling over empty object", stored: "{}", incoming: `{"fleetAttemptsPerSecond":9}`, want: ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.storedNull {
				set(nil)
			} else {
				set(c.stored)
			}
			require.NoError(t, legacy(c.incoming))
			tierConfigIs(t, e, token, c.want)
		})
	}
}

// The legacy UPDATE blocks behind an uncommitted v1.17 replacement and must
// see that committed row, not the one its statement started from.
func TestPostgresLegacyTierSaveWaitsForConcurrentReplacement(t *testing.T) {
	e := newPostgresPlaneEnv(t)
	const token = "it-silver"
	require.NoError(t, e.db.Exec(`UPDATE iam_tenant_tiers SET config = '{"fleetUnpostedLines":1,"shedPriority":1}', revision = revision + 1 WHERE token = ?`, token).Error)

	v117 := e.db.Begin()
	require.NoError(t, v117.Error)
	defer v117.Rollback()
	require.NoError(t, v117.Exec(`UPDATE iam_tenant_tiers SET config = '{"fleetRetainedLines":40,"shedPriority":1}', revision = revision + 1 WHERE token = ?`, token).Error)
	var pid int
	require.NoError(t, v117.Raw("SELECT pg_backend_pid()").Row().Scan(&pid))

	done := make(chan error, 1)
	go func() {
		// The stale v1.16 copy: the old ceiling and a changed shared setting.
		done <- e.db.Exec(`UPDATE iam_tenant_tiers SET config = '{"fleetUnpostedLines":1,"shedPriority":5}', name = 'legacy' WHERE token = ?`, token).Error
	}()
	require.Eventually(t, func() bool {
		var blocked bool
		return e.db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", pid).Row().Scan(&blocked) == nil && blocked
	}, 10*time.Second, 20*time.Millisecond, "the legacy save never waited on the v1.17 row lock")
	require.NoError(t, v117.Commit().Error)
	require.NoError(t, <-done)
	tierConfigIs(t, e, token, `{"fleetRetainedLines":40,"shedPriority":5}`)
}
