// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// orphanProbeNode is the part of an EXPLAIN (ANALYZE, FORMAT JSON) node the probe is judged by.
type orphanProbeNode struct {
	Relation    string            `json:"Relation Name"`
	Index       string            `json:"Index Name"`
	IndexCond   string            `json:"Index Cond"`
	NodeType    string            `json:"Node Type"`
	Rows        float64           `json:"Actual Rows"`
	Loops       float64           `json:"Actual Loops"`
	Filtered    float64           `json:"Rows Removed by Filter"`
	HeapFetches float64           `json:"Heap Fetches"`
	Plans       []orphanProbeNode `json:"Plans"`
}

// attributeScans returns every node that reads entity_attributes (a bitmap index scan names only
// its index, every other scan its relation).
func (n orphanProbeNode) attributeScans() []orphanProbeNode {
	var out []orphanProbeNode
	if n.Relation == "entity_attributes" || (n.NodeType == "Bitmap Index Scan" && strings.Contains(n.Index, "entity_attr")) {
		out = append(out, n)
	}
	for _, child := range n.Plans {
		out = append(out, child.attributeScans()...)
	}
	return out
}

// The orphaned-attribute probe reads soft-deleted rows too, and every attribute index that leads
// with the tenant is partial on live rows, so asked as one statement it read every tenant's device
// attributes and fetched each heap row to learn its tenant: its cost grew with the instance. It
// now asks the live and the soft-deleted rows separately, each through an index that leads with
// the tenant and holds only that half. This proves, on the statements the probe itself issues,
// that each half reads only the asking tenant's rows, index-only, and that the answer is the one
// a single statement over both halves gives.
func TestOrphanProbeReadsOnlyTheAskingTenantIndexOnlyOnPostgres(t *testing.T) {
	api := NewApi(driverPGManager(t))
	db := api.RDB.DB(core.WithSystemContext(context.Background()))

	// The migration has already run; it must replay as a no-op, as the chain does after a failure.
	for range 2 {
		require.NoError(t, schema.NewAttributeDeletedEntityIndexSchema().Migrate(api.RDB.Database), "replay")
	}

	// The instance database is this test's own, so its tenants see nothing else.
	asking, noise := "orphanix-asking", "orphanix-noise"
	const askingDevices, askingKeys, noiseDevices, noiseKeys = 200, 10, 2000, 10
	seed := func(tenant string, devices, keys int, key string, deleted bool) {
		require.NoError(t, protocolTx(t, db, true, func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO "device-management".entity_attributes
 (created_at, updated_at, deleted_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
 SELECT now(), now(), CASE WHEN ? THEN now() END, ?, 'device', 900000000 + d, 'SHARED', ? || k, 'STRING', 'v', now()
 FROM generate_series(1, ?) d CROSS JOIN generate_series(1, ?) k`, deleted, tenant, key, devices, keys).Error
		}))
	}
	seed(asking, askingDevices, askingKeys, "k", false)
	seed(noise, noiseDevices, noiseKeys, "k", false)
	// Soft-deleted rows are still physical rows the sweep must remove, so the probe counts them.
	// The noise tenant has many, so the soft-deleted half must find the tenant in its index too.
	seed(asking, 1, 1, "gone", true)
	seed(noise, noiseDevices, 1, "gone", true)
	require.NoError(t, protocolTx(t, db, true, func(tx *gorm.DB) error {
		return tx.Exec(`INSERT INTO "device-management".entity_attributes
 (created_at, updated_at, deleted_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
 VALUES (now(), now(), NULL, ?, 'asset', 900000001, 'SHARED', 'k1', 'STRING', 'v', now())`, asking).Error
	}))
	require.NoError(t, db.Exec(`VACUUM ANALYZE "device-management".entity_attributes`).Error)
	askingLive, askingDeleted := int64(askingDevices*askingKeys), int64(1)

	// The reference: one statement over both halves, as the probe was asked before.
	var reference int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-management".entity_attributes WHERE tenant_id = ? AND entity_type = 'device'
 AND NOT EXISTS (SELECT 1 FROM "device-management".devices WHERE devices.id = entity_attributes.entity_id)`, asking).Scan(&reference).Error)
	require.Equal(t, askingLive+askingDeleted, reference)

	session, capture := capturing(api.RDB.Database)
	probe := NewApi(&rdb.RdbManager{Database: session})
	ctx := core.WithTenant(context.Background(), asking)
	count, err := probe.CountOrphanedDeviceAttributes(ctx)
	require.NoError(t, err)
	require.Equal(t, reference, count, "every device row of the asking tenant, live or soft-deleted; no asset row and no other tenant's row")
	found, err := probe.HasOrphanedDeviceAttributes(ctx)
	require.NoError(t, err)
	require.True(t, found)

	halves := map[string]int{}
	for _, statement := range capture.statements {
		if !strings.Contains(statement, "entity_attributes") || !strings.HasPrefix(statement, "SELECT") {
			continue
		}
		index, bound := "uix_entity_attributes_key", askingLive
		if strings.Contains(statement, "deleted_at IS NOT NULL") {
			index, bound = "ix_entity_attributes_deleted_entity", askingDeleted
		}
		halves[index]++
		var out string
		require.NoError(t, db.Raw("EXPLAIN (ANALYZE, FORMAT JSON) "+statement).Row().Scan(&out))
		var plans []struct {
			Plan orphanProbeNode `json:"Plan"`
		}
		require.NoError(t, json.Unmarshal([]byte(out), &plans))
		require.Len(t, plans, 1)
		scans := plans[0].Plan.attributeScans()
		require.Len(t, scans, 1, "one read of entity_attributes: %s", statement)
		scan := scans[0]
		t.Logf("%s on %s: %.0f rows, %.0f filtered, %.0f heap fetches: %s", scan.NodeType, scan.Index, scan.Rows, scan.Filtered, scan.HeapFetches, statement)
		require.Equal(t, "Index Only Scan", scan.NodeType, statement)
		require.Equal(t, index, scan.Index, statement)
		// A vacuumed table answers from the index alone; a page the visibility map has not yet
		// marked may still cost a fetch, so allow a sliver, never one fetch per row.
		require.LessOrEqual(t, scan.HeapFetches, 1+(scan.Rows+scan.Filtered)/100, "the probe reads the index, not the heap")
		require.LessOrEqual(t, int64((scan.Rows+scan.Filtered)*scan.Loops), bound, "the asking tenant's rows of this half, never the noise tenant's")
	}
	// The count asks both halves; the existence probe stops at the live half, which has an orphan.
	require.Equal(t, map[string]int{"uix_entity_attributes_key": 2, "ix_entity_attributes_deleted_entity": 1}, halves)
}

// A tenant whose only orphan is a soft-deleted device's attribute row, with no generation head,
// is answered by the soft-deleted half alone: the probe finds it, the tenant is not ready, the
// activation gate refuses, and the statement that found it reads the partial index built for it.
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
	var out string
	require.NoError(t, db.Raw("EXPLAIN (ANALYZE, FORMAT JSON) "+deleted[0]).Row().Scan(&out))
	var plans []struct {
		Plan orphanProbeNode `json:"Plan"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &plans))
	require.Len(t, plans, 1)
	scans := plans[0].Plan.attributeScans()
	require.Len(t, scans, 1, "one read of entity_attributes: %s", deleted[0])
	require.Equal(t, "ix_entity_attributes_deleted_entity", scans[0].Index, deleted[0])
	require.NotEqual(t, "Seq Scan", scans[0].NodeType, deleted[0])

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
