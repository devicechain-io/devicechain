// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
)

// The activation Qualify read must stand until the swap commits: no step of another activation
// can take its lock or change the policy row before that.
func TestClaimsV20DMReplacementPinsActivationPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	owner := newClaimsSwap(t, api)
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	free := func() (locked bool) {
		step := sys.Begin()
		defer step.Rollback()
		require.NoError(t, step.Raw("SELECT pg_try_advisory_xact_lock(hashtextextended('dm:control:' || ?, 0))", tenant).Scan(&locked).Error)
		if row := step.Exec("SELECT 1 FROM control_admission_policies WHERE tenant_id = ? FOR UPDATE NOWAIT", tenant); locked {
			require.NoError(t, row.Error)
		} else {
			require.Error(t, row.Error)
		}
		return locked
	}
	require.True(t, free())
	swap := api.RDB.DB(ctx).Begin(readCommittedTx(api.RDB.DB(ctx))...)
	defer swap.Rollback()
	want := control.PolicyStamp{Tenant: tenant, Epoch: 17, Revision: 3}
	require.NoError(t, owner.Qualify(swap, unitswap.Binding{}, want))
	require.False(t, free(), "the activation could change before the swap committed")
	want.Revision++
	require.ErrorIs(t, owner.Qualify(swap, unitswap.Binding{}, want), unitswap.ErrBlocked)
	require.NoError(t, swap.Rollback().Error)
	require.True(t, free())
}
