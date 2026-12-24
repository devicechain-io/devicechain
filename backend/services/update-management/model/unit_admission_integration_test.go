// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/devicechain-io/dc-update-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUnitAdmissionPostgres(t *testing.T) {
	mgr := newPGRollouts(t, 1).mgr
	tenant := fmt.Sprintf("units%d", time.Now().UnixNano())
	ctx := core.WithTenant(t.Context(), tenant)
	sys := mgr.Database.WithContext(core.WithSystemContext(ctx))
	for range 2 {
		require.NoError(t, schema.NewUnitAdmissionSchema().Migrate(sys))
	}
	b := unitswap.Binding{Tenant: tenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: 4, Next: 7, Operation: "8b13afd7-547a-43fc-a814-fc4b6e66596c"}
	owner := unitswap.Owner{Store: mgr, CloseWork: func(tx *gorm.DB, b unitswap.Binding) error { return nil }}
	db := mgr.DB(ctx)
	tx := db.Begin()
	defer tx.Rollback()
	require.NoError(t, unitswap.Admit(tx, 4, 0))
	// Even the first INSERT must wait for work admitted by this transaction.
	done := make(chan error, 1)
	go func() { _, err := owner.Close(ctx, b); done <- err }()
	require.Eventually(t, func() bool {
		var blocked bool
		return tx.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pg_backend_pid() = ANY(pg_blocking_pids(pid)))").Scan(&blocked).Error == nil && blocked
	}, 10*time.Second, 20*time.Millisecond)
	require.NoError(t, tx.Commit().Error)
	require.NoError(t, <-done)
	admit := func(g uint) error { return db.Transaction(func(tx *gorm.DB) error { return unitswap.Admit(tx, 4, g) }) }
	require.ErrorIs(t, admit(0), unitswap.ErrBlocked)
	ack, err := owner.Release(ctx, b, 7)
	require.NoError(t, err)
	require.Equal(t, unitswap.NewReceipt(b, unitswap.Updates, 7), ack)
	require.ErrorIs(t, admit(0), unitswap.ErrBlocked)
	require.NoError(t, admit(7))
}
