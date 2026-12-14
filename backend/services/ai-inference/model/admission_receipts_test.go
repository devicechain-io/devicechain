// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-ai-inference/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/usagereceipt"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestInferenceReceiptDelayedPastCompletedErasure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
		require.NoError(t, err)
		conn, err := db.DB()
		require.NoError(t, err)
		conn.SetMaxOpenConns(1)
		t.Cleanup(func() { require.NoError(t, conn.Close()) })
		require.NoError(t, rdb.RegisterTenantScoping(db))
		require.NoError(t, rdb.RegisterTenantFence(db))
		systemDB := db.WithContext(core.WithSystemContext(t.Context()))
		require.NoError(t, systemDB.AutoMigrate(&rdb.PurgedTenant{}))
		require.NoError(t, schema.NewUsageAIReceiptsMigration().Migrate(systemDB))

		store := NewInferenceReceipts(&rdb.RdbManager{Database: db})
		t.Cleanup(func() { require.NoError(t, store.Close()) })
		lost := map[string]int{}
		batch := usagereceipt.NewBatcher(store, func(reason string, n int) { lost[reason] += n }, "inference")
		batch.SetLinger(time.Hour)
		batch.Admit("acme", "before-erasure")
		time.Sleep(time.Second)
		completed := time.Now()
		require.NoError(t, systemDB.Create(&rdb.PurgedTenant{Token: "acme", Epoch: completed,
			PlantedAt: completed, CompletedAt: &completed}).Error)
		batch.Flush(t.Context())

		var rows int64
		require.NoError(t, systemDB.Model(&InferenceUsageReceipt{}).Count(&rows).Error)
		require.Zero(t, rows, "a receipt admitted before erasure must remain erased")

		time.Sleep(usagereceipt.ErasureSkew + time.Second)
		batch.Admit("acme", "successor")
		batch.Flush(t.Context())
		require.Equal(t, map[string]int{usagereceipt.LostTenantPurged: 1}, lost)
		var saved InferenceUsageReceipt
		require.NoError(t, db.WithContext(core.WithTenant(t.Context(), "acme")).Take(&saved).Error)
		require.Equal(t, "successor", saved.ReceiptID)
	})
}
