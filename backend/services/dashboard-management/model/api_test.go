// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	util "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func strp(s string) *string { return &s }

// newTestApi spins up an in-memory sqlite database with the tenant-scope
// callbacks registered and the Dashboard table migrated, then wraps it in an Api
// so the CRUD path can be exercised exactly as production does.
func newTestApi(t *testing.T) *Api {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	// Register the token-grammar callbacks too, so the CRUD path is exercised
	// exactly as production does (ADR-042 P2): a non-conforming token fixture would
	// fail here as it would live.
	require.NoError(t, rdb.RegisterTokenGrammar(db))
	require.NoError(t, db.AutoMigrate(&Dashboard{}, &DashboardVersion{}, &DashboardShare{}, &DashboardShareLink{}, &DashboardShareLinkAudit{}, &DashboardNote{}))
	// Mirror the migration's per-tenant partial unique index (ADR-042 P1) so the
	// token-uniqueness tests run against the real constraint, not a bare table.
	require.NoError(t, rdb.CreateTenantTokenIndex(db, &Dashboard{}))
	return NewApi(&rdb.RdbManager{Database: db})
}

// TestDashboardCrud exercises create -> read -> update -> delete.
func TestDashboardCrud(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	created, err := api.CreateDashboard(ctx, &DashboardCreateRequest{
		Token:      "fleet",
		Name:       strp("Fleet overview"),
		Definition: `{"schemaVersion":1,"widgets":[]}`,
	})
	require.NoError(t, err)
	assert.Equal(t, "fleet", created.Token)
	assert.Equal(t, "Fleet overview", created.Name.String)

	// Read back by token.
	found, err := api.DashboardsByToken(ctx, []string{"fleet"})
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.JSONEq(t, `{"schemaVersion":1,"widgets":[]}`, string(found[0].Definition))

	// Update: rename + new definition. The update input carries no token — the
	// argument is the only thing that names the row.
	updated, err := api.UpdateDashboard(ctx, "fleet", &DashboardUpdateRequest{
		Name:       util.OptionalStringOf("Fleet v2"),
		Definition: util.OptionalStringOf(`{"schemaVersion":1,"widgets":[{"id":"w1"}]}`),
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "Fleet v2", updated.Name.String)
	assert.JSONEq(t, `{"schemaVersion":1,"widgets":[{"id":"w1"}]}`, string(updated.Definition))

	// Search finds it.
	page, err := api.Dashboards(ctx, DashboardSearchCriteria{Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10}})
	require.NoError(t, err)
	assert.Len(t, page.Results, 1)

	// Delete reports true, then the row is gone.
	ok, err := api.DeleteDashboard(ctx, "fleet")
	require.NoError(t, err)
	assert.True(t, ok)

	gone, err := api.DashboardsByToken(ctx, []string{"fleet"})
	require.NoError(t, err)
	assert.Empty(t, gone)

	// Deleting a missing dashboard reports false, not an error.
	ok, err = api.DeleteDashboard(ctx, "fleet")
	require.NoError(t, err)
	assert.False(t, ok)
}

// TestTokenReusableAfterDelete guards hard deletion and token reuse independently.
// The partial unique index excludes soft-deleted rows, so token reuse alone cannot
// detect a revert to soft deletion: the original row must also be physically absent.
func TestTokenReusableAfterDelete(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	def := `{"schemaVersion":1,"widgets":[]}`

	created, err := api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "reuse", Definition: def})
	require.NoError(t, err)
	originalID := created.ID

	ok, err := api.DeleteDashboard(ctx, "reuse")
	require.NoError(t, err)
	require.True(t, ok)

	// Unscoped includes soft-deleted rows while DB(ctx) retains tenant scoping.
	// Check the original ID before creating a replacement with the same token.
	var count int64
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Model(&Dashboard{}).
		Where("id = ?", originalID).Count(&count).Error)
	assert.Equal(t, int64(0), count, "original dashboard must be physically deleted")

	// The token must also be reusable; the partial index permits this even after a soft delete.
	_, err = api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "reuse", Definition: def})
	require.NoError(t, err, "token should be reusable after delete")
}

// TestInvalidDefinitionRejected confirms a non-JSON definition is refused on both
// create and update rather than stored silently.
func TestInvalidDefinitionRejected(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	_, err := api.CreateDashboard(ctx, &DashboardCreateRequest{
		Token:      "bad",
		Definition: "not json",
	})
	assert.ErrorIs(t, err, ErrInvalidDefinition)

	// A valid one, then an invalid update.
	_, err = api.CreateDashboard(ctx, &DashboardCreateRequest{
		Token:      "ok",
		Definition: `{"schemaVersion":1}`,
	})
	require.NoError(t, err)

	_, err = api.UpdateDashboard(ctx, "ok", &DashboardUpdateRequest{
		Definition: util.OptionalStringOf("}{"),
	}, nil)
	assert.ErrorIs(t, err, ErrInvalidDefinition)
}

// TestNonObjectDefinitionRejected confirms a well-formed-but-non-object document
// (a scalar or array) is refused — it would only fail later at render time.
func TestNonObjectDefinitionRejected(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	for _, def := range []string{`42`, `true`, `"hello"`, `null`, `[]`, `[{"id":"w1"}]`} {
		_, err := api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "scalar", Definition: def})
		assert.ErrorIsf(t, err, ErrInvalidDefinition, "definition %q must be rejected", def)
	}
}

// TestOversizedDefinitionRejected confirms a definition beyond the size cap is
// refused before it can exhaust shared storage.
func TestOversizedDefinitionRejected(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	// A well-formed object whose padding pushes it past the cap.
	big := `{"schemaVersion":1,"pad":"` + strings.Repeat("x", maxDefinitionBytes) + `"}`
	_, err := api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "big", Definition: big})
	assert.ErrorIs(t, err, ErrDefinitionTooLarge)
}

// TestTenantIsolation confirms a dashboard created under one tenant is invisible
// to another (the storage-layer isolation the whole platform relies on).
func TestTenantIsolation(t *testing.T) {
	api := newTestApi(t)
	acme := core.WithTenant(context.Background(), "acme")
	other := core.WithTenant(context.Background(), "other")

	_, err := api.CreateDashboard(acme, &DashboardCreateRequest{
		Token:      "shared-token",
		Definition: `{"schemaVersion":1}`,
	})
	require.NoError(t, err)

	found, err := api.DashboardsByToken(other, []string{"shared-token"})
	require.NoError(t, err)
	assert.Empty(t, found, "dashboard must not be visible across tenants")
}

// TestUpdateOptimisticConcurrency confirms the expectedUpdatedAt precondition:
// a stale timestamp is rejected with ErrConflict, the current one succeeds, and a
// nil precondition is unconditional (backward-compatible last-write-wins).
func TestUpdateOptimisticConcurrency(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	created, err := api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "d", Definition: `{"schemaVersion":1}`})
	require.NoError(t, err)
	// Build the precondition with the SAME function the GraphQL layer hands the client
	// (core/graphql.FormatTime) rather than re-spelling a layout here — see the comment
	// on UpdateDashboard: the read formatter and this compare are one contract.
	current := *util.FormatTime(created.UpdatedAt)

	req := func() *DashboardUpdateRequest {
		return &DashboardUpdateRequest{
			Definition: util.OptionalStringOf(`{"schemaVersion":1,"widgets":[]}`),
		}
	}

	// A wrong expected timestamp is a conflict (stands in for a concurrent writer
	// having moved the row on; deterministic vs. relying on sub-second timing).
	_, err = api.UpdateDashboard(ctx, "d", req(), strp("2000-01-01T00:00:00Z"))
	assert.ErrorIs(t, err, ErrConflict)

	// The current timestamp passes the precondition.
	_, err = api.UpdateDashboard(ctx, "d", req(), &current)
	require.NoError(t, err)

	// No precondition → unconditional save.
	_, err = api.UpdateDashboard(ctx, "d", req(), nil)
	require.NoError(t, err)
}

// TestPublishVersionsAndRollback exercises the versioning lifecycle: publish
// snapshots the draft, versions list newest-first with the right numbers/labels/
// snapshots, and rollback re-drafts a snapshot without deleting history.
func TestPublishVersionsAndRollback(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	defA := `{"schemaVersion":1,"widgets":[{"id":"a"}]}`
	defB := `{"schemaVersion":1,"widgets":[{"id":"b"}]}`
	defC := `{"schemaVersion":1,"widgets":[{"id":"c"}]}`

	_, err := api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "d", Definition: defA})
	require.NoError(t, err)

	// Publish A as v1.
	v1, _, err := api.PublishDashboard(ctx, "d", strp("v1.0.0"), nil, "alice", nil)
	require.NoError(t, err)
	assert.Equal(t, int32(1), v1.Version)
	assert.Equal(t, "alice", v1.PublishedBy)

	// Move the draft to B, publish as v2.
	_, err = api.UpdateDashboard(ctx, "d", &DashboardUpdateRequest{
		Definition: util.OptionalStringOf(defB),
	}, nil)
	require.NoError(t, err)
	v2, _, err := api.PublishDashboard(ctx, "d", strp("v2.0.0"), strp("second"), "bob", nil)
	require.NoError(t, err)
	assert.Equal(t, int32(2), v2.Version)

	// Versions list is newest-first with per-version snapshots preserved.
	versions, err := api.DashboardVersions(ctx, "d", nil, nil)
	require.NoError(t, err)
	require.Len(t, versions, 2)
	assert.Equal(t, int32(2), versions[0].Version)
	assert.Equal(t, int32(1), versions[1].Version)
	// The list is metadata only: the snapshots are read by rollback, never by a list.
	assert.Empty(t, versions[0].Definition)
	assert.Empty(t, versions[1].Definition)

	// Move the draft to C (unpublished), then roll back to v1 (defA).
	_, err = api.UpdateDashboard(ctx, "d", &DashboardUpdateRequest{
		Definition: util.OptionalStringOf(defC),
	}, nil)
	require.NoError(t, err)
	rolled, err := api.RollbackDashboard(ctx, "d", 1, nil)
	require.NoError(t, err)
	assert.JSONEq(t, defA, string(rolled.Definition))

	// History is append-only — rollback didn't delete any version.
	versions, err = api.DashboardVersions(ctx, "d", nil, nil)
	require.NoError(t, err)
	assert.Len(t, versions, 2)

	// Rolling back to a non-existent version errors, not silently succeeds.
	_, err = api.RollbackDashboard(ctx, "d", 99, nil)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

// TestVersionsTenantIsolation confirms versioning is confined to the owning tenant:
// another tenant can neither see nor publish against the dashboard.
func TestVersionsTenantIsolation(t *testing.T) {
	api := newTestApi(t)
	acme := core.WithTenant(context.Background(), "acme")
	other := core.WithTenant(context.Background(), "other")

	_, err := api.CreateDashboard(acme, &DashboardCreateRequest{Token: "d", Definition: `{"schemaVersion":1}`})
	require.NoError(t, err)
	_, _, err = api.PublishDashboard(acme, "d", nil, nil, "alice", nil)
	require.NoError(t, err)

	// The other tenant can't see the dashboard, so versions/publish resolve to
	// "no such dashboard" rather than leaking another tenant's history.
	_, err = api.DashboardVersions(other, "d", nil, nil)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, _, err = api.PublishDashboard(other, "d", nil, nil, "mallory", nil)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

// TestPublishOptimisticPrecondition confirms publish honors expectedUpdatedAt: a
// stale timestamp is refused (so publish can't freeze a draft that moved on), the
// current one is accepted, and nil bypasses the check.
func TestPublishOptimisticPrecondition(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	created, err := api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "d", Definition: `{"schemaVersion":1}`})
	require.NoError(t, err)
	// Build the precondition with the SAME function the GraphQL layer hands the client
	// (core/graphql.FormatTime) rather than re-spelling a layout here — see the comment
	// on UpdateDashboard: the read formatter and this compare are one contract.
	current := *util.FormatTime(created.UpdatedAt)

	_, _, err = api.PublishDashboard(ctx, "d", nil, nil, "alice", strp("2000-01-01T00:00:00Z"))
	assert.ErrorIs(t, err, ErrConflict)

	v, _, err := api.PublishDashboard(ctx, "d", nil, nil, "alice", &current)
	require.NoError(t, err)
	assert.Equal(t, int32(1), v.Version)
}

// TestDeleteRemovesVersions guards the cascade: deleting a dashboard must also drop
// its version snapshots, not orphan them.
func TestDeleteRemovesVersions(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	_, err := api.CreateDashboard(ctx, &DashboardCreateRequest{Token: "d", Definition: `{"schemaVersion":1}`})
	require.NoError(t, err)
	_, _, err = api.PublishDashboard(ctx, "d", strp("v1"), nil, "alice", nil)
	require.NoError(t, err)
	_, _, err = api.PublishDashboard(ctx, "d", strp("v2"), nil, "alice", nil)
	require.NoError(t, err)

	ok, err := api.DeleteDashboard(ctx, "d")
	require.NoError(t, err)
	require.True(t, ok)

	// No orphaned version rows remain for the deleted dashboard.
	//
	// 🔴 UNSCOPED, AND THAT IS THE POINT. A scoped count hides soft-deleted rows, so a
	// delete reverted to a soft delete would leave every snapshot (up to 1 MiB each) in
	// the table and this would still read 0.
	var count int64
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Model(&DashboardVersion{}).Count(&count).Error)
	assert.Equal(t, int64(0), count)
}

// TestDashboardsNameFilterIsLiteral pins that the name filter is a literal substring
// search: `%` and `_` in the filter text are characters to find, not LIKE wildcards.
// Unescaped, "50%" matches "500 sensors" too, and "e_a" matches "linexa". The escape
// character is text too: `C:\ops` must find "C:\ops" and not "C:ops".
func TestDashboardsNameFilterIsLiteral(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	for token, name := range map[string]string{
		"pct":     "50% load",
		"digits":  "500 sensors",
		"under":   "line_a",
		"letter":  "linexa",
		"slash":   `C:\ops`,
		"noslash": "C:ops",
		"slashpc": `a\%b`,
		"pcb":     "a%b",
	} {
		_, err := api.CreateDashboard(ctx, &DashboardCreateRequest{
			Token: token, Name: strp(name), Definition: `{"schemaVersion":1,"widgets":[]}`,
		})
		require.NoError(t, err)
	}
	names := func(filter string) []string {
		page, err := api.Dashboards(ctx, DashboardSearchCriteria{
			Name: strp(filter), Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10},
		})
		require.NoError(t, err)
		out := make([]string, 0, len(page.Results))
		for _, d := range page.Results {
			out = append(out, d.Name.String)
		}
		return out
	}
	assert.ElementsMatch(t, []string{"50% load"}, names("50%"))
	assert.ElementsMatch(t, []string{"line_a"}, names("e_a"))
	assert.ElementsMatch(t, []string{`C:\ops`}, names(`C:\ops`))
	assert.ElementsMatch(t, []string{`a\%b`}, names(`a\%`))
	// The counterweight: an ordinary substring still matches across rows.
	assert.ElementsMatch(t, []string{"line_a", "linexa"}, names("line"))
}
