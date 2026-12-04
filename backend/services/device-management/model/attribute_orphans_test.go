// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The owner checks exactly as the orphan probes spell them.
const (
	orphanAttributeOwnerMissing  = "(SELECT 1 FROM devices WHERE devices.id = entity_attributes.entity_id) IS NULL"
	orphanGenerationOwnerMissing = "(SELECT 1 FROM devices WHERE devices.id = entity_attribute_generations.device_id) IS NULL"
)

func testAttributeOrphanSweep(t *testing.T, api *Api, ctx context.Context, dev *Device) {
	t.Helper()
	live, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "live", DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	for _, id := range []uint{dev.ID, live.ID} {
		require.NoError(t, api.runDeviceAttributeTx(ctx, "set", func(tx *gorm.DB) error {
			value := "kept"
			_, err := api.applyAttributePatchTx(ctx, tx, "device", id, AttributePatch{{Scope: "SERVER", Key: "orphan", ValueType: "STRING", Value: &value, LastUpdated: time.Now()}}, testAttributeStamp)
			return err
		}))
	}
	// An unrelated entity family's row is not a device orphan, even if its ID
	// has no devices row. Both the readiness count and deletion must exclude it.
	nonDevice := EntityAttribute{EntityType: "asset", EntityId: dev.ID + 200000000, Scope: "SERVER", AttrKey: "not-device", ValueType: "STRING", LastUpdated: time.Now()}
	require.NoError(t, api.RDB.DB(ctx).Create(&nonDevice).Error)
	other := core.WithTenant(ctx, "orphan-other-tenant")
	otherRow := EntityAttribute{EntityType: "device", EntityId: dev.ID + 100000000, Scope: "SERVER", AttrKey: "other", ValueType: "STRING", LastUpdated: time.Now()}
	require.NoError(t, api.RDB.DB(other).Create(&otherRow).Error)
	otherHead := AttributeGeneration{DeviceId: otherRow.EntityId, Scope: "SERVER", AttrKey: "other", Generation: 1}
	require.NoError(t, api.RDB.DB(other).Create(&otherHead).Error)
	// The previous-release delete had no generation cascade and could orphan attributes.
	require.NoError(t, api.RDB.DB(ctx).Exec("DELETE FROM devices WHERE id = ?", dev.ID).Error)
	n, err := api.CountOrphanedDeviceAttributes(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(2), n, "one orphaned attribute row and its orphaned generation head")
	beforeAttrs := testutil.ToFloat64(deviceAttributeOrphansRemoved.WithLabelValues("entity_attributes"))
	beforeHeads := testutil.ToFloat64(deviceAttributeOrphansRemoved.WithLabelValues("entity_attribute_generations"))
	require.NoError(t, api.SweepDeviceAttributeOrphans(ctx))
	n, err = api.CountOrphanedDeviceAttributes(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Equal(t, beforeAttrs+1, testutil.ToFloat64(deviceAttributeOrphansRemoved.WithLabelValues("entity_attributes")))
	require.Equal(t, beforeHeads+1, testutil.ToFloat64(deviceAttributeOrphansRemoved.WithLabelValues("entity_attribute_generations")))
	for _, tc := range []struct {
		ctx context.Context
		id  uint
	}{{ctx, live.ID}, {other, otherRow.EntityId}} {
		var count int64
		require.NoError(t, api.RDB.DB(tc.ctx).Unscoped().Model(&EntityAttribute{}).Where("entity_id = ?", tc.id).Count(&count).Error)
		require.Equal(t, int64(1), count)
		_, found, err := attributeGeneration(api.RDB.DB(tc.ctx), tc.id, "SERVER", map[bool]string{true: "other", false: "orphan"}[tc.id == otherRow.EntityId])
		require.NoError(t, err)
		require.True(t, found)
	}
	var nonDeviceCount int64
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Model(&EntityAttribute{}).Where("id = ?", nonDevice.ID).Count(&nonDeviceCount).Error)
	require.Equal(t, int64(1), nonDeviceCount, "another entity family's attributes must be untouched")
	_, found, err := attributeGeneration(api.RDB.DB(ctx), dev.ID, "SERVER", "orphan")
	require.NoError(t, err)
	require.False(t, found)
}

func TestAttributeOrphanSweepSQLite(t *testing.T) {
	api, ctx := configTestApi(t)
	dev := seedConfiguredDevice(t, api, ctx, nil)
	testAttributeOrphanSweep(t, api, ctx, dev)
}

func TestAttributeOrphanSweepBoundsBatches(t *testing.T) {
	api, ctx := configTestApi(t)
	var rows []EntityAttribute
	for i := range 2001 {
		rows = append(rows, EntityAttribute{EntityType: "device", EntityId: uint(i + 1), Scope: "SERVER", AttrKey: "orphan", ValueType: "STRING", LastUpdated: time.Now()})
	}
	require.NoError(t, api.RDB.DB(ctx).CreateInBatches(rows, 100).Error)
	var batches []int64
	require.NoError(t, api.RDB.Database.Callback().Delete().After("gorm:delete").Register("orphan_batch_size", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "EntityAttribute" {
			batches = append(batches, tx.RowsAffected)
		}
	}))
	require.NoError(t, api.SweepDeviceAttributeOrphans(ctx))
	require.GreaterOrEqual(t, len(batches), 3)
	for _, n := range batches {
		require.LessOrEqual(t, n, int64(1000))
	}
	n, err := api.CountOrphanedDeviceAttributes(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestAttributeOrphanSweepFindsHeadOnlyTenants(t *testing.T) {
	api, ctx := configTestApi(t)
	row := AttributeGeneration{DeviceId: 999999, Scope: "SERVER", AttrKey: "only-head", Generation: 1}
	require.NoError(t, api.RDB.DB(core.WithTenant(ctx, "head-only")).Create(&row).Error)
	require.NoError(t, api.SweepAllDeviceAttributeOrphans(context.Background()))
	_, found, err := attributeGeneration(api.RDB.DB(core.WithTenant(ctx, "head-only")), row.DeviceId, row.Scope, row.AttrKey)
	require.NoError(t, err)
	require.False(t, found)
}

// Exercise physical rows in both halves across a batch boundary. The candidate statements
// must expose a partial-index predicate even on SQLite; PostgreSQL checks their actual work.
func TestAttributeOrphanSweepMixedCandidatesSQLite(t *testing.T) {
	api, ctx := configTestApi(t)
	dev := seedConfiguredDevice(t, api, ctx, nil)
	db := api.RDB.DB(ctx)
	other := core.WithTenant(ctx, "mixed-other")
	var keep []uint
	for _, deleted := range []bool{false, true} {
		stamp := gorm.DeletedAt{Time: time.Now(), Valid: deleted}
		rows := make([]EntityAttribute, 1001)
		for i := range rows {
			rows[i] = EntityAttribute{EntityType: "device", EntityId: uint(900000000 + i), Scope: "SERVER", AttrKey: "mixed", ValueType: "STRING", LastUpdated: time.Now()}
			rows[i].DeletedAt = stamp
		}
		require.NoError(t, db.CreateInBatches(&rows, 100).Error)
		for _, entity := range []struct {
			ctx context.Context
			typ string
			id  uint
		}{{ctx, "device", dev.ID}, {ctx, "asset", 999999999}, {other, "device", 999999999}} {
			row := EntityAttribute{EntityType: entity.typ, EntityId: entity.id, Scope: "SERVER", AttrKey: "kept", ValueType: "STRING", LastUpdated: time.Now()}
			row.DeletedAt = stamp
			require.NoError(t, api.RDB.DB(entity.ctx).Create(&row).Error)
			keep = append(keep, row.ID)
		}
	}
	var candidates []string
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("mixed_candidates", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "EntityAttribute" {
			candidates = append(candidates, tx.Statement.SQL.String())
		}
	}))
	t.Cleanup(func() { require.NoError(t, api.RDB.Database.Callback().Query().Remove("mixed_candidates")) })
	for _, want := range []int64{1000, 1000, 2, 0} {
		var removed int64
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			if err := markAttributeOrphanSweep(tx); err != nil {
				return err
			}
			var err error
			removed, err = deleteAttributeOrphanBatch(tx, "entity_attributes")
			return err
		}))
		require.Equal(t, want, removed)
	}
	// No selection may combine live and deleted rows: neither tenant index covers that.
	require.NotEmpty(t, candidates)
	live, deleted := false, false
	for _, q := range candidates {
		require.Contains(t, q, "LIMIT")
		require.Contains(t, q, "(SELECT 1 FROM devices WHERE devices.id = entity_attributes.entity_id) IS NULL")
		if strings.Contains(q, "deleted_at IS NOT NULL") {
			deleted = true
		} else {
			require.Contains(t, q, "`entity_attributes`.`deleted_at` IS NULL")
			live = true
		}
	}
	require.True(t, live && deleted, "both physical halves are selected")
	var survivors []uint
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).Unscoped().Model(&EntityAttribute{}).Where("id IN ?", keep).Pluck("id", &survivors).Error)
	require.ElementsMatch(t, keep, survivors, "live and tombstoned attributes of surviving devices, other entities and other tenants remain")
}

func TestAttributeOrphanSweepRechecksSurvivingOwnerSQLite(t *testing.T) {
	api, ctx := configTestApi(t)
	dev := seedConfiguredDevice(t, api, ctx, nil)
	db := api.RDB.DB(ctx)
	row := EntityAttribute{EntityType: "device", EntityId: 900000001, Scope: "SERVER", AttrKey: "restored-owner", ValueType: "STRING", LastUpdated: time.Now()}
	require.NoError(t, db.Create(&row).Error)
	// Make the selected orphan's owner survive before deletion. This callback runs on the
	// same transaction, after the candidate query, so no timing or concurrent SQLite writer
	// is needed to exercise the second statement's safety predicate.
	restored := false
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("restore_orphan_owner", func(tx *gorm.DB) {
		if !restored && !tx.DryRun && tx.Statement.Schema != nil && tx.Statement.Schema.Name == "EntityAttribute" {
			restored = true
			require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Exec("INSERT INTO devices (id, tenant_id, token, device_type_id) VALUES (?, ?, ?, ?)", row.EntityId, "acme", "restored", dev.DeviceTypeId).Error)
		}
	}))
	t.Cleanup(func() { require.NoError(t, api.RDB.Database.Callback().Query().Remove("restore_orphan_owner")) })
	require.NoError(t, api.SweepDeviceAttributeOrphans(ctx))
	require.True(t, restored, "a real candidate selection ran before deletion")
	var n int64
	require.NoError(t, db.Unscoped().Model(&EntityAttribute{}).Where("id = ?", row.ID).Count(&n).Error)
	require.Equal(t, int64(1), n, "the selected attribute now belongs to a surviving device")
}
