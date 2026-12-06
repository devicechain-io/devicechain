// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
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
	// Autovacuum would run on its own schedule against the rows seeded below, and an automatic
	// ANALYZE that holds a snapshot while settleVisibility vacuums keeps the newest pages from
	// being marked all-visible. The planner then prices the covering index as a heap scan and
	// takes the plain tenant index instead, which this test would read as lost coverage.
	for _, table := range []string{"devices", "entity_attributes"} {
		require.NoError(t, db.Exec(`ALTER TABLE "device-management".`+table+` SET (autovacuum_enabled = false)`).Error)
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
		settleVisibility(t, db)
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
			if isProbeStatement(query) && strings.Contains(query, "entity_attributes") {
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
				// The owner check reads each of the asking tenant's devices at most once, not one
				// device per attribute row: the live half holds ten rows per device.
				requireWithin(t, root, query, []workBound{
					{"attribute rows", max(work.scanRows, work.bitmapEntries), rowCap + 24},
					{"attribute heap rows", work.heapRows, heapSlack},
					{"device rows", max(devices.scanRows, devices.bitmapEntries), int64(askingDevices + 24)},
				})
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
					requireNoGrowth(t, work.growth(small[j], 24, 32), query)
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
		if isProbeStatement(s) && strings.Contains(s, "entity_attributes") && strings.Contains(s, "deleted_at IS NOT NULL") {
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

// isProbeStatement is an existence probe or a count as the orphan code issues them: a SELECT, or
// the existence probe's MATERIALIZED CTE.
func isProbeStatement(s string) bool {
	return strings.HasPrefix(s, "SELECT") || strings.HasPrefix(s, "WITH")
}

// The existence probe is planned for every row it may have to read, not for its first. A no-hit
// probe reads all of the tenant's rows, and planned for its first row a LIMIT 1 anti-join is a
// near tie between a merge anti-join (each device once) and a nested loop (a device lookup per
// attribute row): on the 1,000,000-device acceptance fixture the two LIMIT 1 plans cost 0.92 and
// 1.54, and the nested loop took 8 s against 0.8 s, past the readiness statement's 5 s budget, on
// a host whose statistics sample tipped it. Here the merge join is switched off, as that tie
// tipping the other way does, and each probe must still read every device at most once; the
// first-row spelling, under the same switch, must not (the control).
func TestOrphanProbeIsPlannedForEveryRowOnPostgres(t *testing.T) {
	forPlanPageCosts(t, checkOrphanProbePlannedForEveryRow)
}

func checkOrphanProbePlannedForEveryRow(t *testing.T, pageCost string) {
	api := NewApi(driverPGManager(t))
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	const asking, noise = "orphanplan-asking", "orphanplan-noise"
	const askingDevices, askingKeys = 200, 10
	for tenant, base := range map[string]int{asking: 920000000, noise: 930000000} {
		devices := askingDevices
		if tenant == noise {
			devices = 4000
		}
		require.NoError(t, db.Exec(`INSERT INTO "device-management".devices (id, tenant_id, token, created_at, updated_at)
 SELECT ?::bigint + d, ?, 'orphanplan-' || d, now(), now() FROM generate_series(1, ?::integer) d`, base, tenant, devices).Error)
		require.NoError(t, protocolTx(t, db, true, func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO "device-management".entity_attributes
 (created_at, updated_at, deleted_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
 SELECT now(), now(), CASE WHEN k > ? THEN now() END, ?, 'device', ?::bigint + d, 'SHARED', 'k' || k, 'STRING', 'v', now()
 FROM generate_series(1, ?::integer) d CROSS JOIN generate_series(1, ? + 1) k`, askingKeys, tenant, base, devices, askingKeys).Error
		}))
	}
	require.NoError(t, db.Exec(`VACUUM (ANALYZE) "device-management".entity_attributes`).Error)
	require.NoError(t, db.Exec(`VACUUM (ANALYZE) "device-management".devices`).Error)

	ctx := core.WithTenant(context.Background(), asking)
	session, capture := capturing(api.RDB.Database)
	found, err := NewApi(&rdb.RdbManager{Database: session}).HasOrphanedDeviceAttributes(ctx)
	require.NoError(t, err)
	require.False(t, found)
	var probes []string
	for _, s := range capture.statements {
		if isProbeStatement(s) && strings.Contains(s, "entity_attributes") {
			probes = append(probes, s)
		}
	}
	require.Len(t, probes, 2, "both attribute halves are asked")

	const budget = askingDevices + 24
	for _, probe := range probes {
		require.True(t, strings.HasPrefix(probe, "WITH "), "the existence probe is planned for every row: %s", probe)
		require.Contains(t, probe, asking, "the probe is the asking tenant's")
		for _, settings := range []string{"", "enable_mergejoin"} {
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				setPlanPageCost(t, tx, pageCost)
				if settings != "" {
					require.NoError(t, tx.Exec("SELECT set_config(?, 'off', true)", settings).Error)
				}
				devices := measureWork(t, tx, probe, "devices")
				require.LessOrEqual(t, max(devices.scanRows, devices.bitmapEntries), int64(budget),
					"%s off: the probe reads a device per attribute row\n%s", settings, devices.explain)
				return nil
			}))
		}
	}

	// The control: the live half spelled as a first-row LIMIT 1, under the same switch, is the
	// nested loop, and exceeds the same budget.
	live := probes[0]
	if strings.Contains(live, "deleted_at IS NOT NULL") {
		live = probes[1]
	}
	open, end := strings.Index(live, "MATERIALIZED ("), strings.LastIndex(live, ") SELECT ")
	require.True(t, open > 0 && end > open, live)
	firstRow := live[open+len("MATERIALIZED ("):end] + " LIMIT 1"
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		setPlanPageCost(t, tx, pageCost)
		require.NoError(t, tx.Exec("SELECT set_config('enable_mergejoin', 'off', true)").Error)
		devices := measureWork(t, tx, firstRow, "devices")
		require.Greater(t, max(devices.scanRows, devices.bitmapEntries), int64(budget),
			"the first-row spelling must exceed the device budget\n%s", devices.explain)
		return nil
	}))
}

type workBound struct {
	what       string
	got, limit int64
}

// requireWithin fails on the first bound exceeded with ONE line that names it, the query and a
// compact plan (node, relation or index, rows x loops). The line is printed before and after the
// plan so a runner that keeps only the head or the tail of a failing test's output still shows it.
func requireWithin(t *testing.T, root planNode, query string, bounds []workBound) {
	t.Helper()
	for _, b := range bounds {
		if b.got <= b.limit {
			continue
		}
		line := fmt.Sprintf("BOUND EXCEEDED: %s %d > %d in %s", b.what, b.got, b.limit, query)
		t.Log(line)
		t.Log("plan:\n" + planOutline(root, ""))
		t.Fatal(line)
	}
}

func planOutline(n planNode, indent string) string {
	target := n.Relation
	if n.Index != "" {
		target += " using " + n.Index
	}
	out := fmt.Sprintf("%s%s %s rows=%.0f loops=%.0f removed=%.0f\n", indent, n.NodeType, target, n.Rows, n.Loops, n.Filtered)
	for _, child := range n.Plans {
		out += planOutline(child, indent+"  ")
	}
	return out
}

// settleVisibility vacuums and analyzes the probe's two tables until every heap page is marked
// all-visible, so the heap budget measures index coverage independently of tuple age and the
// planner prices the covering indexes as index-only. A page left unmarked after a few passes is a
// harness failure, reported as one with the sessions that could be holding a snapshot, never a
// bound the probe exceeded.
func settleVisibility(t *testing.T, db *gorm.DB) {
	t.Helper()
	for attempt := 1; ; attempt++ {
		for _, table := range []string{"entity_attributes", "devices"} {
			require.NoError(t, db.Exec(`VACUUM (ANALYZE) "device-management".`+table).Error)
		}
		var unsettled []string
		require.NoError(t, db.Raw(`SELECT relname || ' ' || relallvisible || '/' || relpages FROM pg_class
 WHERE relnamespace = '"device-management"'::regnamespace AND relname IN ('entity_attributes', 'devices')
   AND relallvisible < relpages`).Scan(&unsettled).Error)
		if len(unsettled) == 0 {
			return
		}
		if attempt == 5 {
			var holders []string
			require.NoError(t, db.Raw(`SELECT backend_type || ' xmin=' || coalesce(backend_xmin::text, '-') || ' ' || left(query, 80)
 FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`).Scan(&holders).Error)
			t.Fatalf("HARNESS: pages still not all-visible after %d vacuums: %v; other sessions: %v", attempt, unsettled, holders)
		}
	}
}

// requireNoGrowth fails with the growth summary (its first line) and the query on ONE line,
// printed before and after the two plans it carries, for the same reason as requireWithin.
func requireNoGrowth(t *testing.T, growth, query string) {
	t.Helper()
	if growth == "" {
		return
	}
	summary, plans, _ := strings.Cut(growth, "\n")
	line := "GROWTH EXCEEDED: " + summary + " in " + query
	t.Log(line)
	t.Log(plans)
	t.Fatal(line)
}
