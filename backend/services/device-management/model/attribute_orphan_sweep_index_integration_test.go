// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOrphanSweepCandidatesStayWithinTenantOnPostgres(t *testing.T) {
	api := NewApi(driverPGManager(t))
	ctx := core.WithTenant(context.Background(), "sweep-asking")
	dev := seedConfiguredDevice(t, api, ctx, nil)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	seed := func(tenant string, id uint, n int, deleted bool) {
		require.NoError(t, protocolTx(t, db, true, func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO entity_attributes
 (created_at, updated_at, deleted_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
 SELECT now(), now(), CASE WHEN ? THEN now() END, ?, 'device', ?, 'SHARED', 'sweep-' || g, 'STRING', 'v', now()
 FROM generate_series(1, ?) g`, deleted, tenant, id, n).Error
		}))
	}
	for _, deleted := range []bool{false, true} {
		seed("sweep-noise", 900000000, 100000, deleted)
		seed("sweep-asking", dev.ID, 200, deleted)
	}
	require.NoError(t, db.Exec("VACUUM ANALYZE entity_attributes").Error)
	require.NoError(t, db.Exec("ANALYZE devices").Error)
	session, capture := capturing(api.RDB.Database)
	sweeper := NewApi(&rdb.RdbManager{Database: session})
	// No orphan: LIMIT cannot stop early. This was the instance-wide scan on every pass.
	require.NoError(t, sweeper.SweepDeviceAttributeOrphans(ctx))
	halves := map[string]int{}
	for _, q := range capture.statements {
		if !strings.HasPrefix(q, "SELECT") || !strings.Contains(q, "entity_attributes") {
			continue
		}
		require.Contains(t, q, "LIMIT 1000")
		index := "uix_entity_attributes_key"
		if strings.Contains(q, "deleted_at IS NOT NULL") {
			index = "ix_entity_attributes_deleted_entity"
		}
		halves[index]++
		var raw string
		require.NoError(t, db.Raw("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+q).Row().Scan(&raw))
		var doc []struct {
			Plan orphanProbeNode `json:"Plan"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &doc))
		require.Len(t, doc, 1)
		scans := doc[0].Plan.attributeScans()
		require.NotEmpty(t, scans, raw)
		var work float64
		foundIndex := false
		for _, scan := range scans {
			require.NotEqual(t, "Seq Scan", scan.NodeType, raw)
			if scan.Index != "" {
				allowed := []string{index}
				if index == "uix_entity_attributes_key" {
					// All four live partial indexes lead with tenant_id. Selecting id requires
					// a heap visit, so the planner may prefer any of them over the probe's index.
					allowed = append(allowed, "ix_entity_attributes_facet_lookup", "ix_entity_attributes_facet_value", "ix_entity_attributes_list_order")
				}
				require.Contains(t, allowed, scan.Index, raw)
				foundIndex = true
			}
			work += (scan.Rows + scan.Filtered) * scan.Loops
		}
		require.True(t, foundIndex, raw)
		// A bitmap path can count an entry at both its index and heap; neither can see noise.
		require.LessOrEqual(t, work, float64(400), raw)
		t.Logf("candidate %s: %.0f attribute rows/entries examined; %s", index, work, raw)
	}
	require.Equal(t, map[string]int{"uix_entity_attributes_key": 1, "ix_entity_attributes_deleted_entity": 1}, halves)

	// More than a batch in each half; all four survivor sets (including foreign orphans) stay.
	for _, deleted := range []bool{false, true} {
		seed("sweep-asking", 900000001, 1200, deleted)
	}
	require.NoError(t, sweeper.SweepDeviceAttributeOrphans(ctx), "the real writer protocol marker admits the deletes")
	var remaining int64
	require.NoError(t, db.Unscoped().Model(&EntityAttribute{}).Where("tenant_id = ?", "sweep-asking").Count(&remaining).Error)
	require.Equal(t, int64(400), remaining)
	for _, deleted := range []bool{false, true} {
		var n int64
		require.NoError(t, db.Raw(`SELECT count(*) FROM entity_attributes WHERE tenant_id = ? AND entity_id = ? AND (deleted_at IS NOT NULL) = ?`, "sweep-asking", dev.ID, deleted).Scan(&n).Error)
		require.Equal(t, int64(200), n, "surviving device's attributes are never deleted")
	}
	require.NoError(t, db.Raw(`SELECT count(*) FROM entity_attributes WHERE tenant_id = 'sweep-noise'`).Scan(&remaining).Error)
	require.Equal(t, int64(200000), remaining)
}
