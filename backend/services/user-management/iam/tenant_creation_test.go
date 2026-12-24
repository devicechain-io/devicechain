// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func creationStore(t *testing.T) *Store {
	t.Helper()
	s := newPurgeTestStore(t)
	for range 2 {
		require.NoError(t, schema.NewTenantCreationMigration().Migrate(s.sys(t.Context())))
	}
	return s
}

func TestTenantCreationRollsBackBetweenWrites(t *testing.T) {
	s := creationStore(t)
	ctx, token := t.Context(), uuid.NewString()
	interrupted := errors.New("creation interrupted before commit")
	updates := s.sys(ctx).Callback().Update()
	require.NoError(t, updates.After("gorm:update").Register("test:creation-interruption", func(tx *gorm.DB) {
		tx.AddError(interrupted)
	}))
	unreached := func(context.Context, string, uint) (rdb.EvidencePlacement, error) {
		t.Fatal("handoff reached after a rolled-back creation")
		return rdb.EvidencePlacement{}, nil
	}
	err := s.ProvisionTenant(ctx, &Tenant{Token: token, Enabled: true}, false, unreached)
	require.NoError(t, updates.Remove("test:creation-interruption"))
	require.ErrorIs(t, err, interrupted)
	_, err = s.TenantByToken(ctx, token)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestProvisionWithoutInitializerLeavesNothingBehind(t *testing.T) {
	s := creationStore(t)
	ctx, token := t.Context(), uuid.NewString()
	require.ErrorIs(t, s.ProvisionTenant(ctx, &Tenant{Token: token}, false, nil), ErrTenantCreationPending)
	_, err := s.TenantByToken(ctx, token)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	// The token is not retired either: the same token still creates.
	require.NoError(t, s.CreateTenant(ctx, &Tenant{Token: token}))
}

func TestTenantCreationStaysRestrictedUntilHandoff(t *testing.T) {
	s := creationStore(t)
	ctx, token := t.Context(), uuid.NewString()
	crashed := errors.New("lost Command Delivery reply")
	var incarnation uint
	err := s.ProvisionTenant(ctx, &Tenant{Token: token, Enabled: true}, false, func(_ context.Context, got string, id uint) (rdb.EvidencePlacement, error) {
		require.Equal(t, token, got)
		row, err := s.TenantByToken(ctx, got)
		require.NoError(t, err)
		require.Equal(t, id, row.ID)
		require.False(t, row.Enabled)
		pending, err := tenantCreationPending(s.sys(ctx), id)
		require.NoError(t, err)
		require.NotNil(t, pending)
		require.True(t, *pending)
		incarnation = id
		return rdb.EvidencePlacement{}, crashed
	})
	require.ErrorIs(t, err, crashed)
	require.ErrorContains(t, err, token)

	restarted := NewStore(s.db)
	row, err := restarted.TenantByToken(ctx, token)
	require.NoError(t, err)
	require.False(t, row.Enabled)
	require.ErrorContains(t, restarted.SetTenantEnabled(ctx, &Tenant{Model: gorm.Model{ID: row.ID}}, true),
		"chk_iam_tenants_creation_restricted")
	require.ErrorIs(t, restarted.ProvisionTenant(ctx, &Tenant{Token: token}, true, func(context.Context, string, uint) (rdb.EvidencePlacement, error) {
		return rdb.EvidencePlacement{Known: true, Generation: 1}, nil
	}), ErrTenantCreationPending, "a CLEAN reply for a different placement cannot open traffic")
	require.NoError(t, restarted.ProvisionTenant(ctx, &Tenant{Token: token}, true, func(_ context.Context, got string, id uint) (rdb.EvidencePlacement, error) {
		require.Equal(t, token, got)
		require.Equal(t, incarnation, id)
		return rdb.EvidencePlacement{Known: true}, nil
	}))

	row, err = restarted.TenantByToken(ctx, token)
	require.NoError(t, err)
	require.True(t, row.Enabled)
	pending, err := tenantCreationPending(restarted.sys(ctx), row.ID)
	require.NoError(t, err)
	require.NotNil(t, pending)
	require.False(t, *pending)
}

func TestHistoricalTenantCannotSupplyCreationProof(t *testing.T) {
	s := newPurgeTestStore(t)
	ctx := t.Context()
	historical := &Tenant{Token: uuid.NewString(), Enabled: true}
	require.NoError(t, s.CreateTenant(ctx, historical))
	require.NoError(t, schema.NewTenantCreationMigration().Migrate(s.sys(ctx)))
	pending, err := tenantCreationPending(s.sys(ctx), historical.ID)
	require.NoError(t, err)
	require.Nil(t, pending)
	err = s.ProvisionTenant(ctx, &Tenant{Token: historical.Token}, true, func(context.Context, string, uint) (rdb.EvidencePlacement, error) {
		t.Fatal("a historical row cannot attest its birth")
		return rdb.EvidencePlacement{Known: true}, nil
	})
	require.True(t, conflict.Is(err), "%v", err) // the duplicate-key answer main gives
}

func TestCreationHandoffCannotReopenPurgingTenant(t *testing.T) {
	s := creationStore(t)
	ctx, token := t.Context(), uuid.NewString()
	var record *TenantPurge
	epoch := time.Now().UTC().Truncate(time.Microsecond)
	tenant := &Tenant{Token: token}
	err := s.ProvisionTenant(ctx, tenant, false, func(_ context.Context, _ string, id uint) (rdb.EvidencePlacement, error) {
		require.Equal(t, id, tenant.ID)
		require.NoError(t, s.BeginTenantPurge(ctx, tenant, epoch))
		var err error
		record, err = s.PurgeRecordFor(ctx, token, epoch)
		require.NoError(t, err)
		return rdb.EvidencePlacement{Known: true}, nil
	})
	require.ErrorIs(t, err, ErrTenantPurging)
	row, err := s.TenantByToken(ctx, token)
	require.NoError(t, err)
	require.False(t, row.Enabled)
	require.NoError(t, s.CompleteTenantPurge(ctx, row, record, 0, epoch))
	_, err = tenantCreationPending(s.sys(ctx), row.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestCreationRetryRefusesAPendingRowThatIsPurging(t *testing.T) {
	s := creationStore(t)
	ctx, token := t.Context(), uuid.NewString()
	epoch := time.Now().UTC().Truncate(time.Microsecond)
	tenant := &Tenant{Token: token}
	crashed := errors.New("lost Command Delivery reply")
	require.ErrorIs(t, s.ProvisionTenant(ctx, tenant, false, func(context.Context, string, uint) (rdb.EvidencePlacement, error) {
		return rdb.EvidencePlacement{}, crashed
	}), crashed)
	require.NoError(t, s.BeginTenantPurge(ctx, tenant, epoch))
	err := s.ProvisionTenant(ctx, &Tenant{Token: token}, true, func(context.Context, string, uint) (rdb.EvidencePlacement, error) {
		t.Fatal("a purging row must not be resumed")
		return rdb.EvidencePlacement{}, nil
	})
	require.True(t, conflict.Is(err), "%v", err) // the duplicate-key answer main gives
}

func TestActivationBlocksATenantWithoutCreationProof(t *testing.T) {
	c, in := coordinatorFixture(t)
	ctx := t.Context()
	require.NoError(t, c.store.sys(ctx).Model(&Tenant{}).Where("token = ?", in.Tenant).
		UpdateColumn("control_creation_pending", nil).Error)
	codes := func() []string {
		status, err := c.Request(ctx, in)
		require.NoError(t, err)
		var out []string
		for _, b := range status.Blockers {
			out = append(out, b.Code)
		}
		return out
	}
	// "acme" predates the proof column, so its history is unknown.
	require.Contains(t, codes(), "TENANT_CREATION_HISTORY_UNAVAILABLE")
	require.NoError(t, c.store.sys(ctx).Model(&Tenant{}).Where("token = ?", in.Tenant).
		UpdateColumn("control_creation_pending", false).Error)
	require.NotContains(t, codes(), "TENANT_CREATION_HISTORY_UNAVAILABLE")
}

func TestTenantCreationRefusesUnissuedRetry(t *testing.T) {
	s := creationStore(t)
	ctx, token := t.Context(), uuid.NewString()
	err := s.ProvisionTenant(ctx, &Tenant{Token: token}, true, func(context.Context, string, uint) (rdb.EvidencePlacement, error) {
		t.Fatal("an unissued token must not reach the handoff")
		return rdb.EvidencePlacement{}, nil
	})
	require.ErrorIs(t, err, ErrTenantCreationToken)
	_, err = s.TenantByToken(ctx, token)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}
