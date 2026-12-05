// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestControlFloorOutboxCoalescesAndRepairsHeldCoverage(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	checkControlFloorOutbox(t, api, ctx, groupHold("arid", 1))
}

func checkControlFloorOutbox(t *testing.T, api *Api, ctx context.Context, request *ControlHoldPlaceRequest) {
	t.Helper()
	absent, err := api.ReadControlFloor(ctx)
	require.NoError(t, err)
	require.True(t, absent.Valid())
	require.Equal(t, control.FloorAbsent, absent.Presence)
	require.Zero(t, absent.Generation)

	claim, err := api.PlaceControlHold(ctx, request)
	require.NoError(t, err)
	first, err := api.ReadControlFloor(ctx)
	require.NoError(t, err)
	require.Equal(t, control.FloorPresent, first.Presence)
	require.Positive(t, first.CoverageEpoch)

	publishOwnFloor := func(publish func(control.ClaimFloor) error) func(context.Context, control.ClaimFloor) error {
		return func(_ context.Context, fact control.ClaimFloor) error {
			if fact.Tenant != first.Tenant {
				return nil
			}
			return publish(fact)
		}
	}
	brokerDown := errors.New("broker is unavailable")
	require.ErrorIs(t, api.RelayControlFloors(ctx, publishOwnFloor(func(control.ClaimFloor) error {
		return brokerDown
	})), brokerDown)
	// The relay also sees another tenant when it retries the fixture's floor.
	other := core.WithTenant(ctx, "other-"+first.Tenant)
	require.NoError(t, api.RDB.DB(other).Create(&ControlClaimHead{
		Generation: 1, RequiredProtocol: 1, CoverageEpoch: 1,
	}).Error)
	var published []control.ClaimFloor
	require.NoError(t, api.RelayControlFloors(ctx, publishOwnFloor(func(fact control.ClaimFloor) error {
		published = append(published, fact)
		// A publication racing the next commit can clear only the version it sent.
		_, err := api.RenewControlHold(ctx, claim.Token, request.ExpiresAt.Add(time.Minute))
		return err
	})))
	require.Len(t, published, 1)
	require.Equal(t, first.Generation, published[0].Generation)

	require.NoError(t, api.DeregisterGroupVersionForScoping(ctx, "arid", 1))
	_, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.False(t, enrolled)
	marked, err := api.SweepExpiredControlClaims(ctx)
	require.NoError(t, err)
	require.Zero(t, marked)
	repaired, err := api.ReadControlFloor(ctx)
	require.NoError(t, err)
	require.Greater(t, repaired.Generation, first.Generation)
	require.Greater(t, repaired.CoverageEpoch, first.CoverageEpoch)
	_, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.True(t, enrolled)

	record := publishOwnFloor(func(fact control.ClaimFloor) error {
		published = append(published, fact)
		return nil
	})
	require.NoError(t, api.RelayControlFloors(ctx, record))
	require.NoError(t, api.RelayControlFloors(ctx, record))
	require.Len(t, published, 2)
	require.Equal(t, repaired.Generation, published[1].Generation)
	require.Equal(t, repaired.CoverageEpoch, published[1].CoverageEpoch)
}
