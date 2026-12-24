// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package admin

import (
	"context"
	"testing"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Run a competing service call after the first matching read, while the original
// caller still holds its snapshot. Both writes use the real store and commit.
func afterCatalogRead(t *testing.T, db *gorm.DB, match func(*gorm.DB) bool, compete func()) {
	t.Helper()
	fired := false
	const name = "test:after_catalog_read"
	require.NoError(t, db.Callback().Query().After("gorm:after_query").Register(name, func(tx *gorm.DB) {
		if !fired && tx.Error == nil && match(tx) {
			fired = true
			compete()
		}
	}))
	t.Cleanup(func() {
		db.Callback().Query().Remove(name)
		assert.True(t, fired, "the competing write must run")
	})
}

func TestMembershipAddRacingTenantPurge(t *testing.T) {
	checkMembershipAddRacingTenantPurge(t, newPurgeTestServiceDB)
}

func checkMembershipAddRacingTenantPurge(t *testing.T, setup func(*testing.T) (*Service, *gorm.DB)) {
	for _, first := range []string{"add", "purge"} {
		t.Run(first+"_commits_first", func(t *testing.T) {
			s, db := setup(t)
			ctx := context.Background()
			createTenant(t, s, "racing")
			const email = "racer@example.com"
			require.NoError(t, s.iam.CreateIdentity(ctx, &iam.Identity{Email: email, Enabled: true}))
			add := func() error {
				_, err := s.AddMembership(ctx, email, "racing", nil)
				return err
			}
			purge := func() (bool, error) { return s.DeleteTenant(ctx, "racing") }
			wantState, wantCount := iam.PurgeActive, int64(1)
			if first == "add" {
				afterCatalogRead(t, db, func(tx *gorm.DB) bool {
					n, ok := tx.Statement.Dest.(*int64)
					return ok && *n == 0 && tx.Statement.Table == "iam_memberships"
				}, func() { require.NoError(t, add()) })
				deleted, err := purge()
				assert.ErrorIs(t, err, ErrTenantHasMemberships)
				assert.False(t, deleted)
			} else {
				afterCatalogRead(t, db, func(tx *gorm.DB) bool {
					tenant, ok := tx.Statement.Dest.(*iam.Tenant)
					return ok && tenant.Token == "racing"
				}, func() {
					deleted, err := purge()
					require.NoError(t, err)
					require.True(t, deleted)
				})
				assert.ErrorIs(t, add(), ErrTenantDeleted)
				wantState, wantCount = iam.PurgePurging, 0
			}
			tenant, err := s.iam.TenantByToken(ctx, "racing")
			require.NoError(t, err)
			n, err := s.iam.CountMembershipsInTenant(ctx, "racing")
			require.NoError(t, err)
			assert.Equal(t, wantState, tenant.PurgeState)
			assert.Equal(t, wantCount, n)
		})
	}
}

func TestTenantRenamePreservesConcurrentEdits(t *testing.T) {
	s, db := newPurgeTestServiceDB(t)
	ctx := t.Context()
	_, err := s.CreateTenant(ctx, TenantInput{Token: new("racing"), TierToken: iam.TierGoldToken})
	require.NoError(t, err)
	afterCatalogRead(t, db, func(tx *gorm.DB) bool {
		tenant, ok := tx.Statement.Dest.(*iam.Tenant)
		return ok && tenant.Token == "racing"
	}, func() {
		moved, err := s.UpdateTenant(ctx, "racing", &TenantUpdateRequest{
			TierToken:         dcgraphql.OptionalStringOf(iam.TierBronzeToken),
			IngestBurst:       dcgraphql.OptionalInt32Of(200),
			AiExternalEnabled: dcgraphql.OptionalBoolOf(false),
			Config:            dcgraphql.OptionalStringOf(`{"region":"west"}`),
		})
		require.NoError(t, err)
		require.Equal(t, iam.TierBronzeToken, moved.Tier.Token)
	})
	renamed, err := s.UpdateTenant(ctx, "racing", &TenantUpdateRequest{
		Name: dcgraphql.OptionalStringOf("New name"),
	})
	require.NoError(t, err)
	require.Equal(t, "New name", renamed.Name.String)
	require.Equal(t, iam.TierBronzeToken, renamed.Tier.Token)
	require.Equal(t, iptr(200), renamed.IngestBurst)
	require.NotNil(t, renamed.AiExternalEnabled)
	require.False(t, *renamed.AiExternalEnabled)
	require.Equal(t, "west", renamed.Config["region"])
}

func TestTierRenamePreservesConcurrentBudgetAndOrder(t *testing.T) {
	s, db := newPurgeTestServiceDB(t)
	checkTierRenamePreservesConcurrentBudgetAndOrder(t, s, db)
}

func checkTierRenamePreservesConcurrentBudgetAndOrder(t *testing.T, s *Service, db *gorm.DB) {
	ctx := context.Background()
	const gold = iam.TierGoldToken
	_, err := s.CreateTenant(ctx, TenantInput{Token: new("inheritor"), TierToken: gold})
	require.NoError(t, err)
	setBudget := func(config string) {
		_, err := s.UpdateTenantTier(ctx, gold, &TierUpdateRequest{Config: dcgraphql.OptionalStringOf(config)})
		require.NoError(t, err)
	}
	setBudget(`{"geoFencePositionBudget":80000}`)
	tiers, err := s.ListTenantTiers(ctx)
	require.NoError(t, err)
	var order []string
	for _, tier := range tiers {
		if tier.Token != gold {
			order = append(order, tier.Token)
		}
	}
	order = append(order, gold)
	afterCatalogRead(t, db, func(tx *gorm.DB) bool {
		tier, ok := tx.Statement.Dest.(*iam.TenantTier)
		return ok && tier.Token == gold
	}, func() {
		setBudget(`{"geoFencePositionBudget":40000}`)
		require.NoError(t, s.ReorderTenantTiers(ctx, order, nil))
	})
	_, err = s.UpdateTenantTier(ctx, gold, &TierUpdateRequest{Name: dcgraphql.OptionalStringOf("Gold Plus")})
	require.NoError(t, err)
	tier, err := s.loadTier(ctx, gold)
	require.NoError(t, err)
	assert.Equal(t, "Gold Plus", tier.Name.String)
	assert.Equal(t, float64(40000), tier.Config[iam.GeoFencePositionBudgetConfigKey])
	assert.Equal(t, int64(5), tier.Revision)
	assert.Equal(t, len(order)-1, tier.DisplayOrder)
	tenant, err := s.iam.TenantByToken(ctx, "inheritor")
	require.NoError(t, err)
	budget, source := tenant.EffectiveGeoFencePositionBudget()
	require.NotNil(t, budget)
	assert.Equal(t, iam.SourceTier, source)
	assert.Equal(t, 40000, *budget)
}

func TestTenantRevisionCheckedAtWrite(t *testing.T) {
	s, db := newPurgeTestServiceDB(t)
	ctx := t.Context()
	row, err := s.CreateTenant(ctx, TenantInput{Token: new("racing"), TierToken: iam.TierGoldToken})
	require.NoError(t, err)
	expected, err := row.EditRevision()
	require.NoError(t, err)
	afterCatalogRead(t, db, func(tx *gorm.DB) bool {
		_, ok := tx.Statement.Dest.(*iam.Tenant)
		return ok
	}, func() {
		require.NoError(t, s.iam.SetTenantMfaRequired(ctx, row, true))
	})
	_, err = s.UpdateTenant(ctx, row.Token, &TenantUpdateRequest{
		ExpectedRevision:  dcgraphql.OptionalStringOf(expected),
		AiExternalEnabled: dcgraphql.OptionalBoolOf(true),
	})
	require.ErrorIs(t, err, iam.ErrCatalogConflict)
	got, err := s.iam.TenantByToken(ctx, row.Token)
	require.NoError(t, err)
	require.True(t, got.MfaRequired)
	require.Nil(t, got.AiExternalEnabled)
}

func TestMfaChangeRollsBackOnTokenReuse(t *testing.T) {
	s, db := newPurgeTestServiceDB(t)
	ctx := t.Context()
	input := TenantInput{Token: new("original"), TierToken: iam.TierGoldToken}
	row, err := s.CreateTenant(ctx, input)
	require.NoError(t, err)
	afterCatalogRead(t, db, func(tx *gorm.DB) bool {
		_, ok := tx.Statement.Dest.(*iam.Tenant)
		return ok
	}, func() {
		// Release the token but keep the old row so we can detect a stray write.
		require.NoError(t, s.iam.UpdateTenantFields(ctx, row, map[string]any{"token": "retired"}))
		_, err := s.CreateTenant(ctx, input)
		require.NoError(t, err)
	})
	got, err := s.SetTenantMfaRequired(ctx, *input.Token, true)
	require.ErrorIs(t, err, ErrTenantNotFound)
	require.Nil(t, got)
	retired, err := s.iam.TenantByToken(ctx, "retired")
	require.NoError(t, err)
	require.False(t, retired.MfaRequired)
}

func TestTenantServiceWritersAdvanceRevision(t *testing.T) {
	s, _ := newPurgeTestServiceDB(t)
	ctx := t.Context()
	row, err := s.CreateTenant(ctx, TenantInput{Token: new("first"), TierToken: iam.TierGoldToken})
	require.NoError(t, err)
	other, err := s.CreateTenant(ctx, TenantInput{Token: new("other"), TierToken: iam.TierGoldToken})
	require.NoError(t, err)
	wrong, err := other.EditRevision()
	require.NoError(t, err)
	_, err = s.UpdateTenant(ctx, row.Token, &TenantUpdateRequest{ExpectedRevision: dcgraphql.OptionalStringOf(wrong)})
	require.ErrorIs(t, err, iam.ErrCatalogConflict)

	// Deliberately reuse a stale model so assigning its revision + 1 would fail.
	revision := row.Revision
	check := func(err error) {
		t.Helper()
		require.NoError(t, err)
		got, err := s.iam.TenantByToken(ctx, row.Token)
		require.NoError(t, err)
		revision++
		require.Equal(t, revision, got.Revision)
	}
	check(s.iam.UpdateTenantFields(ctx, row, map[string]any{"locale": "es"}))
	check(s.iam.SetTenantSsoEnforced(ctx, row, true))
	check(s.iam.SetTenantMfaRequired(ctx, row, true))
	check(s.iam.SetTenantEnabled(ctx, row, false))
	_, err = s.DeleteTenant(ctx, row.Token)
	check(err)
}
