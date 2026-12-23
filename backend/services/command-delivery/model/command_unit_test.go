// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type resolvedTarget struct {
	unitswap.ResolvedUnit
	beforeReturn func()
}

func (v resolvedTarget) ValidateUnitEnqueue(context.Context, string, string, []byte) (unitswap.ResolvedUnit, error) {
	if v.beforeReturn != nil {
		v.beforeReturn()
	}
	return v.ResolvedUnit, nil
}

func TestDirectUnitAdmission(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(t.Context(), "A")
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&unitswap.Gate{}))
	req := &CommandCreateRequest{Token: "one", DeviceToken: "device", Name: "reset"}
	v := resolvedTarget{ResolvedUnit: unitswap.ResolvedUnit{Tenant: "A", DeviceID: 17}}
	api.Replacement = v
	first, err := api.CreateCommand(ctx, req)
	require.NoError(t, err)
	binding := func(id uint) CommandUnit {
		var row CommandUnit
		require.NoError(t, db.Where("command_id = ?", id).Take(&row).Error)
		return row
	}
	require.Equal(t, sql.NullInt64{Valid: true}, binding(first.ID).UnitGeneration)

	require.NoError(t, db.Model(&unitswap.Gate{}).Where("device_id = ?", 17).Update("generation", 42).Error)
	replay, err := api.CreateCommand(ctx, req)
	require.NoError(t, err)
	require.Equal(t, first.ID, replay.ID)
	req.Token = "second"
	_, err = api.CreateCommand(ctx, req)
	require.ErrorIs(t, err, unitswap.ErrBlocked)
	v.Generation = 42
	api.Replacement = v
	_, err = api.CreateCommand(ctx, req)
	require.NoError(t, err)
	second := commandRow(t, api, ctx, req.Token)
	require.EqualValues(t, 17, second.DeviceIncarnation.Int64)
	require.Equal(t, sql.NullInt64{Int64: 42, Valid: true}, binding(second.ID).UnitGeneration)
	require.False(t, binding(second.ID).ClosureReason.Valid || binding(second.ID).ClosingOperation.Valid)

	// A second caller wins the token between the initial lookup and our
	// stale admission. It still owns the only effect.
	req.Token = "race"
	winner := *api
	v.Generation = 0
	v.beforeReturn = func() {
		_, err := winner.CreateCommand(ctx, req)
		require.NoError(t, err)
	}
	api.Replacement = v
	replay, err = api.CreateCommand(ctx, req)
	require.NoError(t, err)
	require.Equal(t, binding(second.ID).UnitGeneration, binding(replay.ID).UnitGeneration)
	require.Equal(t, sql.NullInt64{Valid: true}, binding(first.ID).UnitGeneration)

	require.NoError(t, db.Delete(first).Error)
	require.NoError(t, db.Unscoped().Where("id = ?", second.ID).Delete(&Command{}).Error)
	var rows []CommandUnit
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, replay.ID, rows[0].CommandID)
}

func TestDirectUnitAdmissionRollsBackWithInsert(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(t.Context(), "A")
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&unitswap.Gate{}))
	api.Replacement = resolvedTarget{ResolvedUnit: unitswap.ResolvedUnit{Tenant: "A", DeviceID: 17}}
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:fail-insert", func(tx *gorm.DB) {
		if tx.Statement.Table == "command_units" {
			tx.AddError(gorm.ErrInvalidData)
		}
	}))
	_, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "fail", DeviceToken: "device", Name: "reset"})
	require.ErrorIs(t, err, gorm.ErrInvalidData)
	var n int64
	require.NoError(t, db.Model(&unitswap.Gate{}).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, db.Model(&Command{}).Count(&n).Error)
	require.Zero(t, n)
}
