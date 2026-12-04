// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestFacetValueWitnessMigrationRegistered(t *testing.T) {
	id := NewFacetValueWitnessesSchema().ID
	for _, migration := range Migrations {
		if migration.ID == id {
			return
		}
	}
	t.Fatalf("missing facet value witness migration %s", id)
}

func TestFacetValueWitnessBackfill(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.AutoMigrate(&facetValueWitnessSnapshot{}))
	var columns []string
	require.NoError(t, db.Raw(`SELECT name FROM pragma_table_info('facet_value_witnesses') WHERE pk > 0 ORDER BY pk`).Scan(&columns).Error)
	require.Equal(t, []string{"tenant_id", "entity_type", "attr_key", "value_type", "attribute_id"}, columns)
	require.NoError(t, db.Exec(`CREATE TABLE entity_attributes (
 id bigint, tenant_id text, entity_type text, attr_key text, scope text, value_type text, value text, deleted_at text
)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO entity_attributes VALUES
 (1, 'acme', 'area', 'climate', 'SHARED', 'STRING', 'arid', NULL),
 (2, 'acme', 'area', 'climate', 'SHARED', 'STRING', '', NULL),
 (3, 'acme', 'area', 'climate', 'SHARED', 'STRING', NULL, NULL),
 (4, 'acme', 'area', 'climate', 'SHARED', 'STRING', 'arid', '2026-12-03'),
 (5, 'acme', 'area', 'climate', 'CLIENT', 'STRING', 'arid', NULL)`).Error)
	// The DML is portable. Strip only the PostgreSQL schema qualifier.
	backfill := strings.ReplaceAll(backfillFacetValueWitnesses, `"device-management".`, "")
	for range 2 {
		require.NoError(t, db.Exec(backfill).Error)
		var ids []int64
		require.NoError(t, db.Raw(`SELECT attribute_id FROM facet_value_witnesses ORDER BY attribute_id`).Scan(&ids).Error)
		require.Equal(t, []int64{1, 2}, ids)
	}
}
