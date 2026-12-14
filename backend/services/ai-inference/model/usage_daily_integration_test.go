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
