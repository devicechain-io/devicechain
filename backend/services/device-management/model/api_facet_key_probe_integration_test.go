// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type facetProbePlan struct {
	Node       string           `json:"Node Type"`
	Relation   string           `json:"Relation Name"`
	Index      string           `json:"Index Name"`
	SharedHits int              `json:"Shared Hit Blocks"`
	SharedRead int              `json:"Shared Read Blocks"`
	Rows       int              `json:"Actual Rows"`
	Plans      []facetProbePlan `json:"Plans"`
}

func (p facetProbePlan) scanOf(relation string) *facetProbePlan {
	if p.Relation == relation {
		return &p
	}
	for _, child := range p.Plans {
		if scan := child.scanOf(relation); scan != nil {
			return scan
		}
	}
	return nil
}

func explainFacetProbe(t *testing.T, db *gorm.DB, sql string, args ...any) facetProbePlan {
	t.Helper()
	var raw string
	require.NoError(t, db.Raw("EXPLAIN (ANALYZE, BUFFERS, TIMING OFF, FORMAT JSON) "+sql, args...).Row().Scan(&raw))
	t.Log(raw)
	var doc []struct{ Plan facetProbePlan }
	require.NoError(t, json.Unmarshal([]byte(raw), &doc))
	require.Len(t, doc, 1)
	return doc[0].Plan
}

func TestFacetKeyProbePostgresNullSkew(t *testing.T) {
	db := driverPGManager(t).Database.WithContext(core.WithSystemContext(context.Background()))
	// Seed pre-upgrade data so this also times the actual backfill and index build.
	require.NoError(t, db.Exec(`DROP TRIGGER dc_facet_value_witness_row ON entity_attributes`).Error)
	require.NoError(t, db.Exec(`DROP TRIGGER dc_facet_value_witness_truncate ON entity_attributes`).Error)
	require.NoError(t, db.Exec(`DROP TABLE facet_value_witnesses`).Error)
	require.NoError(t, db.Exec(`INSERT INTO entity_attributes
 (tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
 SELECT 'acme', 'area', n, 'SHARED', CASE WHEN n <= 400000 THEN 'climate' ELSE 'other-' || n % 10000 END,
        'STRING', CASE WHEN n > 400000 AND n % 3 = 0 THEN 'valued' END, now()
 FROM generate_series(1, 1500000) n`).Error)
	require.NoError(t, db.Exec(`ANALYZE entity_attributes`).Error)
	start := time.Now()
	require.NoError(t, schema.NewFacetValueWitnessesSchema().Migrate(db))
	t.Logf("facet witness migration on 1.5 million attributes: %s", time.Since(start))

	const oldProbe = `SELECT id FROM entity_attributes WHERE tenant_id = ? AND entity_type = ?
 AND attr_key = ? AND value_type = ? AND scope = 'SHARED' AND value IS NOT NULL AND deleted_at IS NULL LIMIT 1`
	args := []any{"acme", "area", "climate", "STRING"}
	for _, rawIndex := range []string{"raw index present", "raw index dropped"} {
		t.Run(rawIndex, func(t *testing.T) {
			if rawIndex == "raw index dropped" {
				require.NoError(t, db.Exec(`DROP INDEX "device-management".ix_entity_attributes_facet_value`).Error)
			}
			control := explainFacetProbe(t, db, oldProbe, args...)
			oldScan := control.scanOf("entity_attributes")
			require.NotNil(t, oldScan)
			require.Equal(t, "Seq Scan", oldScan.Node, "negative control must reproduce the skew")
			require.Zero(t, oldScan.Rows)
			require.Greater(t, control.SharedHits+control.SharedRead, 1000)

			plan := explainFacetProbe(t, db, facetValueWitnessProbeSQL, args...)
			scan := plan.scanOf("facet_value_witnesses")
			require.NotNil(t, scan)
			require.Contains(t, []string{"Index Scan", "Index Only Scan"}, scan.Node)
			require.Equal(t, "facet_value_witnesses_pkey", scan.Index)
			require.Zero(t, scan.Rows)
			require.Nil(t, plan.scanOf("entity_attributes"))
			require.LessOrEqual(t, plan.SharedHits+plan.SharedRead, 8)
		})
	}

	// A different plan can scan the witnesses, but cannot read the source table.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		for _, setting := range []string{"enable_indexscan", "enable_indexonlyscan", "enable_bitmapscan"} {
			if err := tx.Exec("SET LOCAL " + setting + " = off").Error; err != nil {
				return err
			}
		}
		plan := explainFacetProbe(t, tx, facetValueWitnessProbeSQL, args...)
		require.Nil(t, plan.scanOf("entity_attributes"))
		scan := plan.scanOf("facet_value_witnesses")
		require.NotNil(t, scan)
		require.Equal(t, "Seq Scan", scan.Node)
		require.Zero(t, scan.Rows)
		return nil
	}))
}

func TestFacetKeyProbePostgresValueLifecycle(t *testing.T) {
	mgr := driverPGManager(t)
	api := NewApi(mgr)
	db := mgr.Database.WithContext(core.WithSystemContext(context.Background()))
	ctx := core.WithTenant(context.Background(), "acme")
	request := &FacetKeySetRequest{MemberType: "area", Key: "climate", ValueType: "STRING"}
	_, err := api.SetFacetKey(ctx, request)
	require.NoError(t, err)
	request.ValueType = "LONG"

	require.NoError(t, db.Exec(`INSERT INTO entity_attributes
 (tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
 VALUES ('acme', 'area', 1, 'SHARED', 'climate', 'STRING', NULL, now()),
        ('acme', 'area', 2, 'SHARED', 'climate', 'BOOLEAN', 'true', now()),
        ('other', 'area', 1, 'SHARED', 'climate', 'STRING', 'arid', now())`).Error)
	require.NoError(t, db.Exec(`DROP INDEX "device-management".ix_entity_attributes_facet_value`).Error)
	attr := ` WHERE tenant_id = 'acme' AND entity_type = 'area' AND entity_id = 1 AND attr_key = 'climate'`
	require.NoError(t, db.Exec(`UPDATE entity_attributes SET value = ''`+attr).Error)
	_, err = api.SetFacetKey(ctx, request)
	require.ErrorContains(t, err, "clear or migrate")

	// A retry after the migration committed must preserve the witness.
	require.NoError(t, schema.NewFacetValueWitnessesSchema().Migrate(db))
	_, err = api.SetFacetKey(ctx, request)
	require.ErrorContains(t, err, "clear or migrate")

	// Soft-delete an attribute with a non-NULL value and leave it on disk.
	require.NoError(t, db.Exec(`UPDATE entity_attributes SET deleted_at = now()`+attr).Error)
	facet, err := api.SetFacetKey(ctx, request)
	require.NoError(t, err)
	require.Equal(t, "LONG", facet.ValueType)

	// Restores, changes to the indexed key/type and hard deletes all maintain witnesses.
	require.NoError(t, db.Exec(`UPDATE entity_attributes SET deleted_at = NULL, value_type = 'LONG', value = '1'`+attr).Error)
	request.ValueType = "STRING"
	_, err = api.SetFacetKey(ctx, request)
	require.ErrorContains(t, err, "clear or migrate")
	require.NoError(t, db.Exec(`DELETE FROM entity_attributes`+attr).Error)
	_, err = api.SetFacetKey(ctx, request)
	require.NoError(t, err)

	require.NoError(t, db.Exec(`TRUNCATE entity_attributes`).Error)
	var count int
	require.NoError(t, db.Raw(`SELECT count(*) FROM facet_value_witnesses`).Row().Scan(&count))
	require.Zero(t, count)
}
