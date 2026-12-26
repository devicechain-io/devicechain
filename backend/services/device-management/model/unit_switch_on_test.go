// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
)

func TestABuildWithoutTheBoundaryReportsAQualifiedReplacementOnce(t *testing.T) {
	for name, qualified := range map[string]bool{"prepared only": false, "qualified": true} {
		t.Run(name, func(t *testing.T) {
			out := logSink.Capture(t)
			api, ctx := replacementTestApi(t)
			api.Replacement = nil
			op := UnitReplacement{Operation: "one", DeviceID: 1, NextGeneration: 1, PreparedAt: time.Now()}
			if qualified {
				op.Generation = &op.NextGeneration
			}
			require.NoError(t, api.RDB.DB(ctx).Create(&op).Error)
			require.NoError(t, api.RecoverAllReplacements(context.Background()), "never stops the service")
			require.NoError(t, api.RecoverAllReplacements(context.Background()))
			require.Equal(t, map[bool]int{false: 0, true: 1}[qualified], strings.Count(out.String(), "cannot honour it"))
		})
	}
}

func TestReplacementOperationsAreRefusedWithoutTheBoundary(t *testing.T) {
	api, ctx := replacementTestApi(t)
	d := seedReplacementDevice(t, api, ctx, "dozer")
	req := &DeviceReplaceRequest{DeviceToken: d.Token}
	api.Replacement = testBoundary{reply: func(unitswap.Receipt) (unitswap.Receipt, error) {
		return unitswap.Receipt{}, unitswap.ErrUnavailable
	}}
	_, err := api.ReplaceDevice(ctx, req, "tech", time.Now())
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	var op UnitReplacement
	require.NoError(t, api.RDB.DB(ctx).Take(&op).Error)

	api.Replacement = nil
	_, err = api.ReplaceDevice(ctx, req, "tech", time.Now())
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	_, err = api.ResumeReplacement(ctx, req, "tech", time.Now(), op.binding())
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	require.ErrorIs(t, api.RecoverReplacements(ctx), unitswap.ErrUnavailable)
}

func TestRecoveryReachesEveryTenantWithAnUnacknowledgedRequest(t *testing.T) {
	api, ctx := replacementTestApi(t)
	down := testBoundary{reply: func(unitswap.Receipt) (unitswap.Receipt, error) {
		return unitswap.Receipt{}, unitswap.ErrUnavailable
	}}
	for _, c := range []context.Context{ctx, core.WithTenant(context.Background(), "globex")} {
		api.Replacement = down
		d := seedReplacementDevice(t, api, c, "pump")
		_, err := api.ReplaceDevice(c, &DeviceReplaceRequest{DeviceToken: d.Token}, "tech", time.Now())
		require.ErrorIs(t, err, unitswap.ErrUnavailable)
	}
	asked := map[string]int{}
	api.Replacement = testBoundary{reply: func(r unitswap.Receipt) (unitswap.Receipt, error) {
		asked[r.Tenant]++
		return r, nil
	}}
	require.NoError(t, api.RecoverAllReplacements(context.Background()))
	require.Equal(t, map[string]int{"acme": 2, "globex": 2}, asked, "both owners of both tenants")
}
