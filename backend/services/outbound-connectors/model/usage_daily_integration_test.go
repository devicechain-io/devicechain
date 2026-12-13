// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/usagereceipt"
	"github.com/stretchr/testify/require"
)

func TestConnectorUsageFirstWritePerTenant(t *testing.T) {
	api := &Api{RDB: &rdb.RdbManager{Database: receiptArea(t)}}
	store := NewDispatchReceipts(api.RDB)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	first := time.Now().UTC().Truncate(24 * time.Hour).Add(-time.Microsecond)
	ctx := core.WithTenant(t.Context(), "first")
	require.NoError(t, api.RDB.DB(ctx).Create(&ConnectorUsageReceipt{
		TenantId: "first", DispatchKey: "shared", AdmittedAt: &first,
	}).Error)

	// The same key is a redelivery for one tenant and a first send for another.
	for _, tenant := range []string{"first", "second"} {
		write := usagereceipt.WithAdmittedAt(core.WithTenant(t.Context(), tenant), time.Now())
		require.NoError(t, store.WriteReceipts(write, []string{"shared"}))
	}
	var saved ConnectorUsageReceipt
	require.NoError(t, api.RDB.DB(core.WithTenant(t.Context(), "second")).Take(&saved).Error)
	require.NotNil(t, saved.AdmittedAt)
	second := saved.AdmittedAt.UTC().Truncate(24 * time.Hour)
	require.True(t, second.After(first))
	days, err := api.TenantConnectorUsage(t.Context(), "first", first, second)
	require.NoError(t, err)
	require.Equal(t, usagereceipt.UsageDay{TenantId: "first", Day: first.Truncate(24 * time.Hour), Count: 1, Quality: "LOWER_BOUND"}, days[0])
	require.Equal(t, usagereceipt.UsageDay{TenantId: "first", Day: second, Quality: "LOWER_BOUND"}, days[len(days)-1])
	days, err = api.TenantConnectorUsage(t.Context(), "second", second, second)
	require.NoError(t, err)
	require.Equal(t, []usagereceipt.UsageDay{{TenantId: "second", Day: second, Count: 1, Quality: "LOWER_BOUND"}}, days)
}
