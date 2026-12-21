// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package unitswap

import (
	"context"
	"testing"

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
	require.NoError(t, db.AutoMigrate(&Gate{}))
	ctx := core.WithTenant(t.Context(), "one")
	store := &rdb.RdbManager{Database: db, Microservice: &core.Microservice{FunctionalArea: Commands}}
	b := Binding{"one", 7, 0, uuid.NewString()}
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
		require.Equal(t, Receipt{b, Commands, 0}, ack)
	}
	require.Equal(t, 1, calls)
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
		require.Equal(t, Receipt{b, Commands, 9}, ack)
	}
	require.NoError(t, admit(ctx, 7, 9))
	require.ErrorIs(t, admit(ctx, 7, 0), ErrBlocked)
	_, err = o.Close(ctx, b)
	require.ErrorIs(t, err, ErrBlocked)
	next := Binding{"one", 7, 9, uuid.NewString()}
	_, err = o.Close(ctx, next)
	require.NoError(t, err)
	_, err = o.Release(ctx, b, 9)
	require.ErrorIs(t, err, ErrBlocked)
	require.ErrorIs(t, admit(ctx, 7, 9), ErrBlocked)
	_, err = o.Release(ctx, next, 15)
	require.NoError(t, err)
	require.NoError(t, admit(ctx, 7, 15))
}
