// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// seedTier creates a tier and returns it — the test-side stand-in for the seeds the
// ADR-065 migration installs.
func seedTier(t *testing.T, s *Store, token string) *TenantTier {
	t.Helper()
	tier := &TenantTier{Token: token}
	require.NoError(t, s.CreateTenantTier(context.Background(), tier))
	return tier
}

// A v1.16 writer saves the entire stale row here. Keep the interleaving
// reproducible so a return to that writer fails even without overlapping pods.
func TestTierRenameWritesOnlyName(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	stale := seedTier(t, s, TierGoldToken)
	current, err := s.TenantTierByToken(ctx, stale.Token)
	require.NoError(t, err)
	other := seedTier(t, s, TierBronzeToken)
	wrong, err := other.EditRevision()
	require.NoError(t, err)
	require.ErrorIs(t, s.UpdateTenantTier(ctx, current, nil, &wrong), ErrCatalogConflict)
	current.Config = map[string]any{"ingestReadingsPerSecond": float64(5)}
	require.NoError(t, s.UpdateTenantTier(ctx, current, []string{"config"}, nil))

	stale.Name.String, stale.Name.Valid = "Renamed", true
	require.NoError(t, s.UpdateTenantTier(ctx, stale, []string{"name"}, nil))
	got, err := s.TenantTierByToken(ctx, stale.Token)
	require.NoError(t, err)
	require.Equal(t, "Renamed", got.Name.String)
	require.Equal(t, current.Config, got.Config)
	require.Equal(t, int64(3), got.Revision)
	expected, err := current.EditRevision()
	require.NoError(t, err)
	require.ErrorIs(t, s.UpdateTenantTier(ctx, current, []string{"config"}, &expected), ErrCatalogConflict)
}

// TestUpdateTenantRoundTripsTier pins the write-side of a live tier change (ADR-065
// decision 14): re-tiering a tenant through UpdateTenant must actually persist.
//
// UpdateTenant writes through a column ALLOWLIST rather than a full-row Save, so a
// TierID missing from that Select would leave the update silently dropped — the
// caller sees success, the tenant keeps its old packaging, and it stays on ceilings
// and entitlements someone believes they changed. That is the same fail-open shape
// the AI-consent revoke hit; this is its guard for the tier.
func TestUpdateTenantRoundTripsTier(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	bronze := seedTier(t, s, TierBronzeToken)
	gold := seedTier(t, s, TierGoldToken)

	require.NoError(t, s.CreateTenant(ctx, &Tenant{Token: "acme", TierID: bronze.ID}))

	reload := func() *Tenant {
		got, err := s.TenantByToken(ctx, "acme")
		require.NoError(t, err)
		return got
	}

	// The tier the tenant was created at is the tier it reads back at, preloaded.
	created := reload()
	require.Equal(t, bronze.ID, created.TierID)
	require.NotNil(t, created.Tier, "TenantByToken must preload the tier")
	require.Equal(t, TierBronzeToken, created.Tier.Token)

	// Upgrade to gold — the paying-customer case, and the one that must not
	// silently no-op.
	up := reload()
	up.TierID = gold.ID
	require.NoError(t, s.UpdateTenant(ctx, up, []string{"TierID"}, nil))
	require.Equal(t, gold.ID, reload().TierID, "re-tiering must persist through UpdateTenant's Select allowlist")
	require.Equal(t, TierGoldToken, reload().Tier.Token)

	// And back down again: the change is not one-way.
	down := reload()
	down.TierID = bronze.ID
	require.NoError(t, s.UpdateTenant(ctx, down, []string{"TierID"}, nil))
	require.Equal(t, bronze.ID, reload().TierID)
}

// TestUpdateTenantPreservesTierWhenOtherFieldsChange guards the other half of the
// allowlist: an update that does NOT intend to re-tier must leave the tier alone.
// A tier is a commercial fact — editing a tenant's rate limit must never move it.
func TestUpdateTenantPreservesTierWhenOtherFieldsChange(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	gold := seedTier(t, s, TierGoldToken)
	require.NoError(t, s.CreateTenant(ctx, &Tenant{Token: "acme", TierID: gold.ID}))

	rate := 500.0
	got, err := s.TenantByToken(ctx, "acme")
	require.NoError(t, err)
	bronze := seedTier(t, s, TierBronzeToken)
	current, err := s.TenantByToken(ctx, "acme")
	require.NoError(t, err)
	current.TierID = bronze.ID
	current.Name.String, current.Name.Valid = "Renamed", true
	require.NoError(t, s.UpdateTenant(ctx, current, []string{"TierID", "Name"}, nil))
	got.IngestReadingsPerSecond = &rate
	require.NoError(t, s.UpdateTenant(ctx, got, []string{"IngestReadingsPerSecond"}, nil))

	after, err := s.TenantByToken(ctx, "acme")
	require.NoError(t, err)
	require.Equal(t, bronze.ID, after.TierID)
	require.Equal(t, "Renamed", after.Name.String)
	require.Equal(t, int64(3), after.Revision)
	expected, err := current.EditRevision()
	require.NoError(t, err)
	require.ErrorIs(t, s.UpdateTenant(ctx, current, []string{"Name"}, &expected), ErrCatalogConflict)
	require.NotNil(t, after.IngestReadingsPerSecond)
}

// Simulate v1.16's selected tenant update and full tier Save. Force a repeated
// timestamp so a check based on the clock and counter alone cannot pass.
func TestCatalogRevisionAcrossLegacyWrites(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	tier := seedTier(t, s, TierGoldToken)
	require.NoError(t, s.CreateTenant(ctx, &Tenant{Token: "acme", TierID: tier.ID}))
	tenant, err := s.TenantByToken(ctx, "acme")
	require.NoError(t, err)
	tenantRev, err := tenant.EditRevision()
	require.NoError(t, err)
	require.NotNil(t, tenant.Tier)
	tierRev, err := tier.EditRevision()
	require.NoError(t, err)

	legacyTier := *tier
	legacyTier.Config = map[string]any{"mfaRequired": true}
	db := s.sys(ctx).Session(&gorm.Session{NowFunc: func() time.Time { return tier.UpdatedAt }})
	require.NoError(t, db.Omit("Revision").Save(&legacyTier).Error)
	require.ErrorIs(t, s.UpdateTenantTier(ctx, tier, []string{"Config"}, &tierRev), ErrCatalogConflict)
	gotTier, err := s.TenantTierByToken(ctx, tier.Token)
	require.NoError(t, err)
	require.Equal(t, legacyTier.Config, gotTier.Config)
	require.Equal(t, tier.Revision, gotTier.Revision)
	require.True(t, tier.UpdatedAt.Equal(gotTier.UpdatedAt))

	// A tier-only edit does not invalidate a tenant edit.
	require.NoError(t, s.UpdateTenant(ctx, tenant, nil, &tenantRev))
	legacyTenant := *tenant
	legacyTenant.Name.String, legacyTenant.Name.Valid = "Legacy", true
	db = s.sys(ctx).Session(&gorm.Session{NowFunc: func() time.Time { return tenant.UpdatedAt }})
	require.NoError(t, db.Model(&legacyTenant).Select("Name").Updates(&legacyTenant).Error)
	tenant.Name.String, tenant.Name.Valid = "New", true
	require.ErrorIs(t, s.UpdateTenant(ctx, tenant, []string{"Name"}, &tenantRev), ErrCatalogConflict)
	got, err := s.TenantByToken(ctx, tenant.Token)
	require.NoError(t, err)
	require.Equal(t, legacyTenant.Name, got.Name)
	require.Equal(t, tenant.Revision, got.Revision)
	require.True(t, tenant.UpdatedAt.Equal(got.UpdatedAt))
	fresh, err := got.EditRevision()
	require.NoError(t, err)
	require.NoError(t, s.UpdateTenant(ctx, tenant, []string{"Name"}, &fresh))
}

func TestUpdateTenantEmptyAndMissing(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	tier := seedTier(t, s, TierGoldToken)
	row := &Tenant{Token: "acme", TierID: tier.ID}
	require.NoError(t, s.CreateTenant(ctx, row))
	row.Name.String, row.Name.Valid = "Unrequested", true
	require.NoError(t, s.UpdateTenant(ctx, row, nil, nil))
	got, err := s.TenantByToken(ctx, row.Token)
	require.NoError(t, err)
	require.False(t, got.Name.Valid)

	require.NoError(t, s.sys(ctx).Unscoped().Delete(row).Error)
	require.ErrorIs(t, s.UpdateTenant(ctx, row, []string{"Name"}, nil), gorm.ErrRecordNotFound)
}

// TestCountTenantsAtTier backs the deletion guard (ADR-065 decision 9): the count
// must see tenants at THIS tier and no others, or a tier deletion would be refused
// for the wrong reason — or, worse, allowed while in use.
func TestCountTenantsAtTier(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	gold := seedTier(t, s, TierGoldToken)
	bronze := seedTier(t, s, TierBronzeToken)

	require.NoError(t, s.CreateTenant(ctx, &Tenant{Token: "acme", TierID: gold.ID}))
	require.NoError(t, s.CreateTenant(ctx, &Tenant{Token: "globex", TierID: gold.ID}))
	require.NoError(t, s.CreateTenant(ctx, &Tenant{Token: "initech", TierID: bronze.ID}))

	n, err := s.CountTenantsAtTier(ctx, gold.ID)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)

	n, err = s.CountTenantsAtTier(ctx, bronze.ID)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)

	// An unreferenced tier counts zero — the case that makes deletion legal.
	empty := seedTier(t, s, TierSilverToken)
	n, err = s.CountTenantsAtTier(ctx, empty.ID)
	require.NoError(t, err)
	require.EqualValues(t, 0, n)
}

// TestDeleteTenantTierIsHard pins that a deleted tier frees its token. Every iam
// entity embeds gorm.Model, so a default (soft) delete would leave the row
// occupying the unique token index and block re-creating a tier by the same name —
// the tombstone trap this repo has hit before.
func TestDeleteTenantTierIsHard(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	tier := seedTier(t, s, TierBronzeToken)
	require.NoError(t, s.DeleteTenantTier(ctx, tier))

	_, err := s.TenantTierByToken(ctx, TierBronzeToken)
	require.Error(t, err)

	require.NoError(t, s.CreateTenantTier(ctx, &TenantTier{Token: TierBronzeToken}),
		"a deleted tier must free its token for re-creation")
}

// TestTenantByTokenPreloadsTheTier pins the association itself, not a fixture that
// supplies it.
//
// This looks redundant next to the round-trip above, and it is not. The graphql layer's
// TenantGovernanceResolver.TierToken() reads t.Tier.Token and returns "" when Tier is
// nil, which is only correct because THIS query preloads it. Every test on that
// resolver hand-builds &Tenant{Tier: &TenantTier{...}} — so each one derives its
// expectation from a fixture that guarantees the very thing production has to supply,
// and dropping the Preload here would leave all of them green.
//
// The failure that would ship is silent and total: every tenant resolves tierToken:"",
// ai-inference joins that against its grant tables, finds nothing, and reports the NL
// authoring door "unavailable" for everyone — which is indistinguishable from the
// correct fail-closed answer for an unknown tier. Nothing logs, nothing errors.
func TestTenantByTokenPreloadsTheTier(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	gold := seedTier(t, s, TierGoldToken)
	require.NoError(t, s.CreateTenant(ctx, &Tenant{Token: "acme", TierID: gold.ID}))

	got, err := s.TenantByToken(ctx, "acme")
	require.NoError(t, err)
	require.NotNil(t, got.Tier,
		"TenantByToken must preload Tier: the governance wire reads Tier.Token and degrades to \"\" — silently — without it")
	require.Equal(t, TierGoldToken, got.Tier.Token)
}

// TestListTenantsPreloadsTheTier pins the same association on the admin list path,
// which renders the tier column and the effective-settings cascade.
func TestListTenantsPreloadsTheTier(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	gold := seedTier(t, s, TierGoldToken)
	require.NoError(t, s.CreateTenant(ctx, &Tenant{Token: "acme", TierID: gold.ID}))

	tenants, err := s.ListTenants(ctx)
	require.NoError(t, err)
	require.Len(t, tenants, 1)
	require.NotNil(t, tenants[0].Tier, "the admin list resolves each tenant's tier + effective settings")
	require.Equal(t, TierGoldToken, tenants[0].Tier.Token)
}

func TestTenantFleetBudgetUsesOneSnapshot(t *testing.T) {
	for _, read := range []string{"governance", "admin list"} {
		for _, action := range []string{"delete", "edit"} {
			t.Run(read+"/"+action, func(t *testing.T) {
				s := newTestStore(t)
				ctx := t.Context()
				const key = "fleetTargetsPerOperation"
				a := &TenantTier{Token: "silver", Config: map[string]any{key: 5}}
				b := &TenantTier{Token: "gold", Config: map[string]any{key: 5}}
				require.NoError(t, s.CreateTenantTier(ctx, a))
				require.NoError(t, s.CreateTenantTier(ctx, b))
				tenant := &Tenant{Token: "acme", TierID: a.ID}
				require.NoError(t, s.CreateTenant(ctx, tenant))

				// Move after the tenant SELECT, before any separate tier SELECT.
				// The tenant was never entitled to the default or to 99 targets.
				moved := false
				require.NoError(t, s.sys(ctx).Callback().Query().After("gorm:query").Before("gorm:preload").
					Register("test:move_tenant", func(tx *gorm.DB) {
						if moved || tx.Statement.Table != tenant.TableName() {
							return
						}
						moved = true
						tenant.TierID = b.ID
						require.NoError(t, s.UpdateTenant(ctx, tenant, []string{"TierID"}, nil))
						if action == "delete" {
							require.NoError(t, s.DeleteTenantTier(ctx, a))
						} else {
							a.Config[key] = 99
							require.NoError(t, s.sys(ctx).Model(a).Select("config").Updates(a).Error)
						}
					}))

				var got *Tenant
				if read == "governance" {
					var err error
					got, err = s.TenantByToken(ctx, tenant.Token)
					require.NoError(t, err)
				} else {
					rows, err := s.ListTenants(ctx)
					require.NoError(t, err)
					require.Len(t, rows, 1)
					got = &rows[0]
				}
				require.True(t, moved)
				limit, source, err := got.EffectiveFleetCeiling(key)
				require.NoError(t, err)
				require.Equal(t, SourceTier, source)
				require.NotNil(t, limit)
				require.Equal(t, 5, *limit)
			})
		}
	}
}

// TestListTenantTiersOrdersByDisplayOrder pins the S5c sort: display_order ascending,
// ties broken by token. Before anyone arranges the tiers they all sit at 0, so the
// listing must be alphabetical rather than insertion-ordered.
func TestListTenantTiersOrdersByDisplayOrder(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	// Insert out of both alphabetical and desired order.
	seedTier(t, s, "silver")
	seedTier(t, s, "bronze")
	seedTier(t, s, "gold")

	tiers, err := s.ListTenantTiers(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"bronze", "gold", "silver"},
		tokensOf(tiers), "unarranged tiers (all display_order 0) sort alphabetically")

	before := tokensOf(tiers)
	require.NoError(t, s.ReorderTenantTiers(ctx, []string{"gold", "silver", "bronze"}, before))
	require.ErrorIs(t, s.ReorderTenantTiers(ctx, before, before), ErrCatalogConflict)
	tiers, err = s.ListTenantTiers(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"gold", "silver", "bronze"},
		tokensOf(tiers), "after reorder the list follows the arranged order")
	for _, tier := range tiers {
		require.Equal(t, int64(2), tier.Revision)
	}
}

// TestReorderTenantTiersRejectsAStaleSet is the optimistic-concurrency guard: a token
// list that is not exactly the current catalog is refused, so a client that has not
// seen a just-added tier cannot silently drop it, and the whole reorder is rolled back.
func TestReorderTenantTiersRejectsAStaleSet(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seedTier(t, s, "gold")
	seedTier(t, s, "silver")
	seedTier(t, s, "bronze")

	// FIRST establish a NON-default arrangement, so "rolled back" is distinguishable from
	// "partially committed". If every tier stayed at display_order 0, a non-transactional
	// implementation that wrote gold→0, silver→1 and then errored would leave the exact
	// same (display_order, token) sort as a clean rollback — and this test would pass
	// while pinning nothing. With gold/silver/bronze at 0/1/2, a partial write of a
	// rejected reorder moves a row to a slot that visibly changes the sort.
	require.NoError(t, s.ReorderTenantTiers(ctx, []string{"gold", "silver", "bronze"}, nil))
	require.Equal(t, []string{"gold", "silver", "bronze"}, tokensOf(mustList(t, s, ctx)))

	// Missing one (the stale-client case): a set of 2 against a catalog of 3.
	err := s.ReorderTenantTiers(ctx, []string{"silver", "gold"}, nil)
	require.ErrorIs(t, err, ErrTierReorderMismatch)

	// An unknown token — AND the surviving tokens are arranged so a partial commit would
	// reorder them: bronze→0, silver→1 would flip bronze above gold before the error.
	err = s.ReorderTenantTiers(ctx, []string{"bronze", "silver", "platinum"}, nil)
	require.ErrorIs(t, err, ErrTierReorderMismatch)

	// A duplicate (count matches, but it is not a permutation) — likewise bronze first.
	err = s.ReorderTenantTiers(ctx, []string{"bronze", "bronze", "silver"}, nil)
	require.ErrorIs(t, err, ErrTierReorderMismatch)

	// Every rejected reorder must have changed NOTHING: still the arranged order, not the
	// partial writes any of the attempts would have made.
	require.Equal(t, []string{"gold", "silver", "bronze"}, tokensOf(mustList(t, s, ctx)),
		"a refused reorder is rolled back whole — not one row moved")
}

func mustList(t *testing.T, s *Store, ctx context.Context) []TenantTier {
	t.Helper()
	tiers, err := s.ListTenantTiers(ctx)
	require.NoError(t, err)
	return tiers
}

func tokensOf(tiers []TenantTier) []string {
	out := make([]string, len(tiers))
	for i, t := range tiers {
		out[i] = t.Token
	}
	return out
}

// A pod's local zone and the sub-microsecond part of an unread value must not
// change the token of an unchanged row.
func TestEditRevisionIgnoresZoneAndSubMicrosecond(t *testing.T) {
	at := time.Date(2026, 12, 1, 10, 0, 0, 123456789, time.UTC)
	purge := at
	a := Tenant{Token: "acme", PurgeEpoch: &purge}
	a.CreatedAt, a.UpdatedAt = at, at
	other := at.In(time.FixedZone("x", -5*3600)).Truncate(time.Microsecond)
	purge2 := other
	b := a
	b.PurgeEpoch = &purge2
	b.CreatedAt, b.UpdatedAt = other, other
	ra, err := a.EditRevision()
	require.NoError(t, err)
	rb, err := b.EditRevision()
	require.NoError(t, err)
	require.Equal(t, ra, rb)
	require.Equal(t, at, a.CreatedAt, "the caller's row is not rewritten")
	b.UpdatedAt = b.UpdatedAt.Add(time.Microsecond)
	rc, err := b.EditRevision()
	require.NoError(t, err)
	require.NotEqual(t, ra, rc)
	ta := TenantTier{Token: "gold"}
	ta.UpdatedAt = at
	tb := ta
	tb.UpdatedAt = other
	r1, _ := ta.EditRevision()
	r2, _ := tb.EditRevision()
	require.Equal(t, r1, r2)
}

func TestEditRevisionIgnoresZoneOfZeroInstant(t *testing.T) {
	zero := time.Time{}
	east := zero.In(time.FixedZone("east", 3600))
	require.True(t, east.IsZero())
	a := Tenant{Token: "acme", PurgeEpoch: &zero}
	b := Tenant{Token: "acme", PurgeEpoch: &east}
	b.UpdatedAt = east
	ra, err := a.EditRevision()
	require.NoError(t, err)
	rb, err := b.EditRevision()
	require.NoError(t, err)
	require.Equal(t, ra, rb)
}
