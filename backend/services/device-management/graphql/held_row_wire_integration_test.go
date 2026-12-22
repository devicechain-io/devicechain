// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package graphql

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/test/msgtest"
)

// A write that would wait for a row another transaction holds, while it holds that row's parent,
// is refused at once with STALE_WRITE, and nothing is written. The row really is locked here, by
// an open transaction that outlives the call. Once it is released, the same call succeeds.
func TestAHeldRowIsAStaleWriteOnTheWireOnPostgres(t *testing.T) {
	f := newControlHoldPG(t)
	ctx := context.WithValue(f.operator(), ContextCachedApiKey,
		model.NewCachedApi(f.api, &model.Caches{ProfileResolutionByType: msgtest.NewMemoryKV().NewCache()}))
	for _, token := range []string{"held-p", "held-q"} {
		_, err := f.api.CreateDeviceProfile(ctx, &model.DeviceProfileCreateRequest{Token: token})
		require.NoError(t, err)
	}
	_, err := f.api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "held-to"})
	require.NoError(t, err)
	_, err = f.api.CreateMetricDefinition(ctx, &model.MetricDefinitionCreateRequest{Token: "held-metric", DeviceProfileToken: "held-p",
		MetricKey: "tempC", DataType: string(model.MetricDouble)})
	require.NoError(t, err)

	for _, c := range []struct{ name, table, token, mutation, subject string }{
		{"metric reparent", "metric_definitions", "held-metric",
			`mutation { updateMetricDefinition(token: "held-metric", request: {deviceProfileToken: "held-q"}) { token } }`, "metric definition"},
		{"type re-point", "devices", "acme-pump",
			`mutation { updateDeviceType(token: "pump", request: {profileToken: "held-q"}) { token } }`, "a device of this type"},
		{"device re-type", "devices", "acme-pump",
			`mutation { updateDevice(token: "acme-pump", request: {deviceTypeToken: "held-to"}) { token } }`, "device"},
	} {
		t.Run(c.name, func(t *testing.T) {
			other := f.api.RDB.DB(core.WithSystemContext(ctx)).Begin()
			require.NoError(t, other.Error)
			defer other.Rollback()
			var id uint
			require.NoError(t, other.Raw(`SELECT id FROM "device-management".`+c.table+` WHERE tenant_id = ? AND token = ? FOR UPDATE`, f.tenant, c.token).Scan(&id).Error)
			require.NotZero(t, id)

			bounded, cancel := context.WithTimeout(ctx, 20*time.Second) // a call that waits fails, not hangs
			defer cancel()
			got := serve(t, bounded, c.mutation, nil)
			require.Len(t, got.errs, 1)
			require.Equal(t, "STALE_WRITE", got.errs[0].Extensions["code"], got.errs[0].Message)
			require.Equal(t, c.subject+" was modified by another writer; reload and try again", got.errs[0].Message)

			require.NoError(t, other.Rollback().Error)
			require.Empty(t, serve(t, ctx, c.mutation, nil).errs, "the retry succeeds")
		})
	}
}
