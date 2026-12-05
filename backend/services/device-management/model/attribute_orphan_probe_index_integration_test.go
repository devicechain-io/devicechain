// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAttributeDeletedEntityIndexSchemaReplaysOnPostgres(t *testing.T) {
	db := driverPGManager(t).Database.WithContext(core.WithSystemContext(context.Background()))
	for range 2 {
		require.NoError(t, schema.NewAttributeDeletedEntityIndexSchema().Migrate(db), "replay")
	}
}

func TestDeviceOwnerProbeIndexSchemaReplaysOnPostgres(t *testing.T) {
	db := driverPGManager(t).Database.WithContext(core.WithSystemContext(context.Background()))
	for range 2 {
		require.NoError(t, schema.NewDeviceOwnerProbeIndexSchema().Migrate(db), "replay")
	}
	var valid []bool
	require.NoError(t, db.Raw(`SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
 JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = 'device-management' AND c.relname = 'ix_devices_tenant_owner_probe'`).Scan(&valid).Error)
	require.Equal(t, []bool{true}, valid)
}

// A no-hit probe has to exhaust the asking tenant's live and deleted rows, and reads each of the
// tenant's devices at most once while doing so. Grow unrelated attributes and devices while
// holding the asking tenant fixed.
func TestOrphanProbeReadsOnlyTheAskingTenantIndexOnlyOnPostgres(t *testing.T) {
	forPlanPageCosts(t, checkOrphanProbeWork)
}

func checkOrphanProbeWork(t *testing.T, pageCost string) {
	api := NewApi(driverPGManager(t))
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	const asking, noise = "orphanix-asking", "orphanix-noise"
	const askingDevices, askingKeys = 200, 10
	ctx := core.WithTenant(context.Background(), asking)
	idBase := map[string]int{asking: 900000000, noise: 910000000}
	seedDevices := func(tenant string, first, last int) {
		t.Helper()
		require.NoError(t, db.Exec(`INSERT INTO "device-management".devices (id, tenant_id, token, created_at, updated_at)
 SELECT ?::bigint + d, ?, 'orphanix-' || d, now(), now()
 FROM generate_series(?::integer, ?::integer) d`, idBase[tenant], tenant, first, last).Error)
	}
	seedDevices(asking, 1, askingDevices)
	seed := func(tenant, entityType, key string, first, last, keys int, deleted bool) {
		t.Helper()
		require.NoError(t, protocolTx(t, db, true, func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO "device-management".entity_attributes
 (created_at, updated_at, deleted_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
 SELECT now(), now(), CASE WHEN ? THEN now() END, ?, ?, ?::bigint + d, 'SHARED', ? || k, 'STRING', 'v', now()
 FROM generate_series(?::integer, ?::integer) d CROSS JOIN generate_series(1, ?) k`, deleted, tenant, entityType, idBase[tenant], key, first, last, keys).Error
		}))
	}
	seed(asking, "device", "live", 1, askingDevices, askingKeys, false)
	seed(asking, "device", "gone", 1, askingDevices, 1, true)
	seed(asking, "asset", "live", askingDevices+1, askingDevices+1, 1, false)

	var small, attributeControlSmall, deviceControlSmall [4]planWork
	const heapSlack = int64(8)
	for i, span := range [][2]int{{1, 2000}, {2001, 16000}} {
		seedDevices(noise, span[0], span[1])
		seed(noise, "device", "live", span[0], span[1], 10, false)
		seed(noise, "device", "gone", span[0], span[1], 2, true)
		// Set the visibility map after each committed seed so the heap
		// budget measures index coverage independently of tuple age.
		require.NoError(t, db.Exec(`VACUUM (ANALYZE) "device-management".entity_attributes`).Error)
		require.NoError(t, db.Exec(`VACUUM (ANALYZE) "device-management".devices`).Error)
		session, capture := capturing(api.RDB.Database)
		probe := NewApi(&rdb.RdbManager{Database: session})
		count, err := probe.CountOrphanedDeviceAttributes(ctx)
		require.NoError(t, err)
		require.Zero(t, count)
		found, err := probe.HasOrphanedDeviceAttributes(ctx)
		require.NoError(t, err)
		require.False(t, found)

		var queries []string
		for _, query := range capture.statements {
			if strings.HasPrefix(query, "SELECT") && strings.Contains(query, "entity_attributes") {
				queries = append(queries, query)
			}
		}
		require.Len(t, queries, 4, "count and existence must each ask both halves")
		for j, query := range queries {
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				setPlanPageCost(t, tx, pageCost)
				root, _, explain := explainWork(t, tx, query)
				work := planWork{buffers: root.Hit + root.Read, explain: explain}
				root.tally("entity_attributes", &work)
				var devices planWork
				root.tally("devices", &devices)
				rowCap := int64(askingDevices * askingKeys)
				if strings.Contains(query, "deleted_at IS NOT NULL") {
					rowCap = askingDevices
				}
				require.LessOrEqual(t, max(work.scanRows, work.bitmapEntries), rowCap+24, explain)
				require.LessOrEqual(t, work.heapRows, heapSlack, explain)
				// The owner check reads each of the asking tenant's devices at most once, not one
				// device per attribute row: the live half holds ten rows per device.
				require.LessOrEqual(t, max(devices.scanRows, devices.bitmapEntries), int64(askingDevices+24), explain)
				if !strings.Contains(query, "deleted_at IS NOT NULL") {
					// The planted per-row owner lookup (the v1.12 spelling) reads a device for
					// every attribute row, ten times the tenant's devices, and must fail the bound.
					perRow := strings.Replace(query, orphanAttributeOwnerMissing,
						"(SELECT 1 FROM devices WHERE devices.id = entity_attributes.entity_id) IS NULL", 1)
					require.NotEqual(t, query, perRow)
					badPerRow := measureWork(t, tx, perRow, "devices")
					require.Greater(t, max(badPerRow.scanRows, badPerRow.bitmapEntries), int64(askingDevices+24),
						"a per-row owner lookup must exceed the device budget")
				}

				// Hide the tenant condition from the index and require a heap-only column.
				attributeControl := strings.Replace(query, `"tenant_id" = `, `"tenant_id" || '' = `, 1)
				require.NotEqual(t, query, attributeControl)
				attributeControl = strings.Replace(attributeControl, orphanAttributeOwnerMissing, "entity_attributes.id > 0 AND "+orphanAttributeOwnerMissing, 1)
				badAttributes := measureWork(t, tx, attributeControl, "entity_attributes")

				// Reading all device IDs once preserves the answer but spends work on
				// every foreign device, including devices unrelated to the tested tenant.
				deviceControl := strings.Replace(query, orphanAttributeOwnerMissing,
					"entity_attributes.entity_id <> ALL (ARRAY(SELECT id FROM devices))", 1)
				require.NotEqual(t, query, deviceControl)
				badDevices := measureWork(t, tx, deviceControl, "devices")
				require.Greater(t, badDevices.scanRows, rowCap+24, "the instance-wide device scan must exceed the same row budget")
				if i == 0 {
					small[j], attributeControlSmall[j], deviceControlSmall[j] = work, badAttributes, badDevices
				} else {
					require.Empty(t, work.growth(small[j], 24, 32), query)
					require.NotEmpty(t, badAttributes.growth(attributeControlSmall[j], 24, 32), "losing the tenant seek must exceed the same budget")
					require.Greater(t, badAttributes.heapRows, heapSlack, "the heap access must exceed the same budget")
					require.NotEmpty(t, badDevices.growth(deviceControlSmall[j], 24, 32), "scanning all devices must grow with foreign devices")
				}
				return nil
			}))
		}
	}

	// Orphan rows from both halves count. The asset and the foreign rows do not.
	seed(asking, "device", "live", askingDevices+1, askingDevices+1, 1, false)
	seed(asking, "device", "gone", askingDevices+1, askingDevices+1, 1, true)
	count, err := api.CountOrphanedDeviceAttributes(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 2, count)
	found, err := api.HasOrphanedDeviceAttributes(ctx)
	require.NoError(t, err)
	require.True(t, found)
}

// A tenant whose only orphan is a soft-deleted device's attribute row, with no generation head,
// is answered by the soft-deleted half alone: the probe finds it, the tenant is not ready, the
// activation gate refuses.
func TestOrphanProbeFindsATombstoneOnlyOrphanOnPostgres(t *testing.T) {
	api := NewApi(driverPGManager(t))
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	tomb, clean, noise := "orphanix-tomb", "orphanix-clean", "orphanix-tomb-noise"
	seed := func(tenant string, devices int, key string, deleted bool) {
		require.NoError(t, protocolTx(t, db, true, func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO "device-management".entity_attributes
 (created_at, updated_at, deleted_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
 SELECT now(), now(), CASE WHEN ? THEN now() END, ?, 'device', 900000000 + d, 'SHARED', ?, 'STRING', 'v', now()
 FROM generate_series(1, ?) d`, deleted, tenant, key, devices).Error
		}))
	}
	// Other tenants' rows give the planner a table worth indexing; neither makes the asker's orphan.
	seed(noise, 2000, "k", false)
	seed(noise, 2000, "gone", true)
	seed(tomb, 1, "gone", true)
	var heads int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-management".entity_attribute_generations WHERE tenant_id = ?`, tomb).Scan(&heads).Error)
	require.Zero(t, heads, "the tenant has no generation head")
	require.NoError(t, db.Exec(`VACUUM ANALYZE "device-management".entity_attributes`).Error)

	ctx := core.WithTenant(context.Background(), tomb)
	session, capture := capturing(api.RDB.Database)
	probe := NewApi(&rdb.RdbManager{Database: session})
	found, err := probe.HasOrphanedDeviceAttributes(ctx)
	require.NoError(t, err)
	require.True(t, found, "a soft-deleted device's attribute row is an orphan")

	var deleted []string
	for _, s := range capture.statements {
		require.NotContains(t, s, "entity_attribute_generations", "the soft-deleted half answered; no head was asked")
		if strings.HasPrefix(s, "SELECT") && strings.Contains(s, "entity_attributes") && strings.Contains(s, "deleted_at IS NOT NULL") {
			deleted = append(deleted, s)
		}
	}
	require.Len(t, deleted, 1, "the soft-deleted half's existence query was captured")
	ready, err := api.IntentBulkChangeReadiness(ctx)
	require.NoError(t, err)
	require.NotNil(t, ready)
	require.False(t, *ready, "the tenant is not ready")
	require.NoError(t, api.fleetCheckOrphansErr(ctx, FleetCodeNotActivated), "activation is refused")

	// The control: a tenant with nothing orphaned is ready and activates.
	other := core.WithTenant(context.Background(), clean)
	ready, err = api.IntentBulkChangeReadiness(other)
	require.NoError(t, err)
	require.NotNil(t, ready)
	require.True(t, *ready, "another tenant is not answered by this one's orphan")
	require.NoError(t, api.fleetCheckOrphans(other))
}
