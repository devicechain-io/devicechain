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

func TestInferenceUsageDelayedWriteAndLoss(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(t.Context(), "acme")
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}))
	store := NewInferenceReceipts(api.RDB)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	// A batch admitted on an earlier day is dated only when the DB writes it.
	admitted := time.Now().UTC().Truncate(24 * time.Hour).Add(-time.Microsecond)
	require.NoError(t, store.WriteReceipts(usagereceipt.WithAdmittedAt(ctx, admitted), []string{"delayed"}))
	var saved InferenceUsageReceipt
	require.NoError(t, api.RDB.DB(ctx).Take(&saved).Error)
	require.NotNil(t, saved.AdmittedAt)
	written := saved.AdmittedAt.UTC().Truncate(24 * time.Hour)
	require.True(t, written.After(admitted))

	// Force the whole next batch to fail on a duplicate receipt ID. Neither
	// the new admission nor the reported loss belongs in the daily count.
	lost := map[string]int{}
	batch := usagereceipt.NewBatcher(store, func(reason string, n int) { lost[reason] += n }, "inference")
	batch.SetLinger(time.Hour)
	batch.Admit("acme", "delayed")
	batch.Admit("acme", "lost")
	batch.Flush(t.Context())
	require.Equal(t, map[string]int{usagereceipt.LostWriteFailed: 2}, lost)

	days, err := api.TenantInferenceUsage(ctx, "acme", admitted, written)
	require.NoError(t, err)
	require.Equal(t, usagereceipt.UsageDay{TenantId: "acme", Day: admitted.Truncate(24 * time.Hour), Quality: "LOWER_BOUND"}, days[0])
	require.Equal(t, usagereceipt.UsageDay{TenantId: "acme", Day: written, Count: 1, Quality: "LOWER_BOUND"}, days[len(days)-1])
}

func TestTenantInferenceUsageUTCAndIsolation(t *testing.T) {
	checkInferenceUsageDays(t, newTestApi(t))
}

func checkInferenceUsageDays(t *testing.T, api *Api) {
	t.Helper()
	midnight := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	insert := func(tenant, id string, at time.Time) {
		t.Helper()
		row := InferenceUsageReceipt{TenantId: tenant, ReceiptID: id, AdmittedAt: &at}
		require.NoError(t, api.RDB.DB(tenantCtx(tenant)).Create(&row).Error)
	}
	for _, tenant := range []string{"acme", "globex"} {
		insert(tenant, "before", midnight.Add(-time.Microsecond))
		insert(tenant, "at", midnight)
		insert(tenant, "after", midnight.Add(time.Microsecond))
	}
	insert("globex", "extra", midnight.Add(-time.Second))
	insert("acme", "last", midnight.AddDate(0, 0, 3).Add(-time.Microsecond))
	insert("acme", "outside", midnight.AddDate(0, 0, 3))

	from, to := midnight.AddDate(0, 0, -1), midnight.AddDate(0, 0, 2)
	for tenant, counts := range map[string][]int64{"acme": {1, 2, 0, 1}, "globex": {2, 2, 0, 0}} {
		days, err := api.TenantInferenceUsage(core.WithSystemContext(t.Context()), tenant, from, to)
		require.NoError(t, err)
		require.Len(t, days, len(counts))
		for i, count := range counts {
			require.Equal(t, usagereceipt.UsageDay{
				TenantId: tenant, Day: from.AddDate(0, 0, i), Count: count, Quality: "LOWER_BOUND",
			}, days[i])
		}
	}
}
