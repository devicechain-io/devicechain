// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package unitswap

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOwnerGateAndDurableReplies(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&Gate{}, &rdb.PurgedTenant{}))
	ctx := core.WithTenant(t.Context(), "one")
	store := &rdb.RdbManager{Database: db, Microservice: &core.Microservice{FunctionalArea: Commands}}
	b := Binding{Tenant: "one", Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: 7, Next: 9, Operation: uuid.NewString()}
	admit := func(ctx context.Context, device, gen uint) error {
		return store.DB(ctx).Transaction(func(tx *gorm.DB) error { return Admit(tx, device, gen) })
	}
	require.ErrorIs(t, Admit(store.DB(ctx), 7, 0), gorm.ErrInvalidTransaction)
	require.ErrorIs(t, admit(ctx, 7, 8), ErrBlocked)
	o := Owner{Store: store}
	_, err := o.Close(ctx, b)
	require.ErrorIs(t, err, ErrUnavailable)
	require.NoError(t, admit(ctx, 7, 0))
	o.CloseWork = func(tx *gorm.DB, b Binding) error { return ErrBlocked }
	ack, err := o.Close(ctx, b)
	require.ErrorIs(t, err, ErrBlocked)
	require.Zero(t, ack)
	require.NoError(t, admit(ctx, 7, 0))
	calls := 0
	o.CloseWork = func(tx *gorm.DB, b Binding) error { calls++; return nil }
	for range 2 {
		ack, err := o.Close(ctx, b)
		require.NoError(t, err)
		require.Equal(t, NewReceipt(b, Commands, 0), ack)
	}
	require.Equal(t, 1, calls)
	wrongNext := b
	wrongNext.Next++
	_, err = o.Close(ctx, wrongNext)
	require.ErrorIs(t, err, ErrBlocked)
	_, err = o.Release(ctx, wrongNext, wrongNext.Next)
	require.ErrorIs(t, err, ErrBlocked)
	require.ErrorIs(t, admit(ctx, 7, b.Next), ErrBlocked)
	require.ErrorIs(t, admit(ctx, 7, 0), ErrBlocked)
	require.NoError(t, admit(ctx, 8, 0))
	other := core.WithTenant(ctx, "other")
	require.NoError(t, admit(other, 7, 0))
	_, err = o.Close(other, b)
	require.ErrorIs(t, err, ErrBlocked)
	bad := b
	bad.Operation = uuid.NewString()
	_, err = o.Close(ctx, bad)
	require.ErrorIs(t, err, ErrBlocked)
	_, err = o.Release(ctx, bad, 9)
	require.ErrorIs(t, err, ErrBlocked)
	for range 2 {
		ack, err = o.Release(ctx, b, 9)
		require.NoError(t, err)
		require.Equal(t, NewReceipt(b, Commands, 9), ack)
	}
	require.NoError(t, admit(ctx, 7, 9))
	require.ErrorIs(t, admit(ctx, 7, 0), ErrBlocked)
	_, err = o.Close(ctx, b)
	require.ErrorIs(t, err, ErrBlocked)
	next := b
	next.Expected, next.Next, next.Operation = 9, 15, uuid.NewString()
	_, err = o.Close(ctx, next)
	require.NoError(t, err)
	_, err = o.Release(ctx, b, 9)
	require.ErrorIs(t, err, ErrBlocked)
	require.ErrorIs(t, admit(ctx, 7, 9), ErrBlocked)
	_, err = o.Release(ctx, next, 15)
	require.NoError(t, err)
	require.NoError(t, admit(ctx, 7, 15))

	cut := time.Now().Add(-time.Minute).UTC()
	require.NoError(t, db.Create(&rdb.PurgedTenant{Token: b.Tenant, Epoch: cut, PlantedAt: cut, CompletedAt: &cut}).Error)
	_, err = o.Release(ctx, next, 15)
	require.ErrorIs(t, err, ErrBlocked, "a lost reply from the erased incarnation cannot be reissued")
}

func TestScopedGate(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&Gate{}))
	require.NoError(t, db.AutoMigrate(&rdb.AuditEvent{}))
	require.NoError(t, rdb.RegisterAuditJournal(db))
	plain := core.WithTenant(t.Context(), "one")
	claims := &auth.Claims{Tenant: "one", Username: "operator", ScopeAnchors: []string{"customer:mine"}}
	scoped := auth.WithClaims(plain, claims)
	unit := ResolvedUnit{"one", 7, 0, []string{"customer:mine"}, time.Time{}}
	for _, tc := range []struct {
		ctx  context.Context
		unit ResolvedUnit
	}{
		{auth.WithClaims(t.Context(), claims), unit},
		{scoped, ResolvedUnit{"other", 7, 0, unit.Anchors, time.Time{}}},
		{scoped, ResolvedUnit{"one", 0, 0, unit.Anchors, time.Time{}}},
		{scoped, ResolvedUnit{"one", 8, 0, []string{"customer:theirs"}, time.Time{}}},
		{scoped, ResolvedUnit{"one", 9, 0, nil, time.Time{}}},
		{core.WithTenant(scoped, "other"), ResolvedUnit{"other", 10, 0, unit.Anchors, time.Time{}}},
		{auth.WithClaims(plain, &auth.Claims{TokenType: auth.TokenTypeAccess}), unit},
		{auth.WithClaims(plain, &auth.Claims{TokenType: auth.TokenTypeService, Tenant: "other"}), unit},
		{auth.WithClaims(plain, &auth.Claims{TokenType: auth.TokenTypeService}), ResolvedUnit{"other", 7, 0, nil, time.Time{}}},
	} {
		require.NoError(t, db.WithContext(tc.ctx).Transaction(func(tx *gorm.DB) error {
			require.ErrorIs(t, AdmitResolved(tx, tc.unit), ErrBlocked)
			return nil // even if the caller commits, nothing was written
		}))
	}
	count := func(want int64) {
		var n int64
		require.NoError(t, db.WithContext(plain).Model(&Gate{}).Count(&n).Error)
		require.Equal(t, want, n)
	}
	count(0)
	attempt := func(rollback error) error {
		return db.WithContext(scoped).Transaction(func(tx *gorm.DB) error {
			require.NoError(t, AdmitResolved(tx, unit))
			got, ok := auth.ClaimsFromContext(tx.Statement.Context)
			require.True(t, ok)
			require.Same(t, claims, got)
			require.Equal(t, []string{"customer:mine"}, got.ScopeAnchors)
			require.ErrorIs(t, tx.Create(&Gate{DeviceID: 11}).Error, auth.ErrScopeUnsupported)
			return rollback
		})
	}
	require.ErrorIs(t, attempt(ErrBlocked), ErrBlocked)
	count(0)
	require.NoError(t, attempt(nil))
	count(1)
	var audit rdb.AuditEvent
	require.NoError(t, db.WithContext(plain).Where("table_name = ?", "unit_admission_gates").Take(&audit).Error)
	require.Equal(t, "operator", audit.Actor)
	// A service token names no tenant: the one of the request counts.
	service := auth.WithClaims(plain, &auth.Claims{TokenType: auth.TokenTypeService, Username: "event-sources"})
	require.NoError(t, db.WithContext(service).Transaction(func(tx *gorm.DB) error {
		return AdmitResolved(tx, ResolvedUnit{"one", 12, 0, nil, time.Time{}})
	}))
	count(2)
}
