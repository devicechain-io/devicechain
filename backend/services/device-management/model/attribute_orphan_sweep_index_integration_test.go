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

// orphanProbeNode is the part of an EXPLAIN (ANALYZE, FORMAT JSON) node the sweep is judged by.
type orphanProbeNode struct {
	Relation  string            `json:"Relation Name"`
	Index     string            `json:"Index Name"`
	IndexCond string            `json:"Index Cond"`
	NodeType  string            `json:"Node Type"`
	Rows      float64           `json:"Actual Rows"`
	Loops     float64           `json:"Actual Loops"`
	Filtered  float64           `json:"Rows Removed by Filter"`
	Plans     []orphanProbeNode `json:"Plans"`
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
	forPlanPageCosts(t, func(t *testing.T, pageCost string) {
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
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				setPlanPageCost(t, tx, pageCost)
				return tx.Raw("EXPLAIN (ANALYZE, BUFFERS, SETTINGS, FORMAT JSON) " + q).Row().Scan(&raw)
			}))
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
					// Which index is the planner's choice: selecting id needs a heap visit anyway, so
					// on this table it may take any index that leads with tenant_id (a live partial
					// index, the deleted-rows index, or the plain tenant_id index, which holds both
					// halves of THIS tenant). What is not its choice is the bound: the scan must be
					// entered at the asking tenant, never walk other tenants' entries to fill LIMIT.
					require.Regexp(t, `tenant_id\)?(?:::text)? = 'sweep-asking'::text`, scan.IndexCond, raw)
					foundIndex = true
				}
				work += (scan.Rows + scan.Filtered) * scan.Loops
			}
			require.True(t, foundIndex, raw)
			// The asking tenant holds 400 rows (200 live, 200 soft-deleted). An index holding both
			// halves examines all 400, and a bitmap path counts each at its index and again at the
			// heap, so 800 is the most a tenant-bounded plan can examine; reading noise is >= 100,000.
			require.LessOrEqual(t, work, float64(800), raw)
			t.Logf("candidate %s: %.0f attribute rows/entries examined; %s", index, work, raw)
		}
		require.Equal(t, map[string]int{"uix_entity_attributes_key": 1, "ix_entity_attributes_deleted_entity": 1}, halves)
	})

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
