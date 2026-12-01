// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// facetIndexes reports which of the two facet value indexes exist, with their definitions.
func facetIndexes(t *testing.T, db *gorm.DB) map[string]string {
	t.Helper()
	var rows []struct{ Indexname, Indexdef string }
	require.NoError(t, db.Raw(`SELECT indexname, indexdef FROM pg_indexes WHERE schemaname = 'device-management'
 AND tablename = 'entity_attributes' AND indexname IN (?, ?)`, schema.FacetValueIndex, schema.FacetMemberIndex).Scan(&rows).Error)
	out := map[string]string{}
	for _, r := range rows {
		out[r.Indexname] = r.Indexdef
	}
	return out
}

// errRollbackProbe rolls a probe insert back once it has succeeded.
var errRollbackProbe = errors.New("probe inserted")

// The facet member index replaces the facet value index: after the chain only the new one
// exists, ending in entity_id and partial on live rows; the migration replays as a no-op; its
// rollback restores the old index before dropping the new one.
//
// And the one failure it absorbs: a live value whose facet value entry sits within the eight
// bytes the new entry adds of the btree entry limit. That row is real (the write path's only size
// check past MaxAttributeValueBytes is the old index itself), so the migration is run against it:
// it must succeed, keep the old index and build nothing, and on a later run with the row gone it
// must make the swap.
func TestFacetMemberIndexReplacesFacetValueOnPostgres(t *testing.T) {
	api := NewApi(driverPGManager(t))
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	migration := schema.NewAttributeFacetMemberIndexSchema()

	want := `CREATE INDEX ix_entity_attributes_facet_member ON "device-management".entity_attributes USING btree (tenant_id, entity_type, scope, attr_key, value, entity_id) WHERE (deleted_at IS NULL)`
	require.Equal(t, map[string]string{schema.FacetMemberIndex: want}, facetIndexes(t, db), "after the chain")
	for range 2 {
		require.NoError(t, migration.Migrate(api.RDB.Database), "replay")
	}
	require.Equal(t, map[string]string{schema.FacetMemberIndex: want}, facetIndexes(t, db), "after replays")

	require.NoError(t, migration.Rollback(api.RDB.Database))
	got := facetIndexes(t, db)
	require.Contains(t, got, schema.FacetValueIndex, "the rollback restores the old index")
	require.NotContains(t, got, schema.FacetMemberIndex)

	// The longest incompressible value the old index still accepts: its entry is at the limit, so
	// the new one, eight bytes wider, is over it. Base64 of hash output gives pglz nothing to
	// compress, so an entry's size grows with the value's length.
	const tenant = "facetix-borderline"
	insert := func(tx *gorm.DB, n int, id int64) error {
		return tx.Exec(`INSERT INTO "device-management".entity_attributes
 (created_at, updated_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
 SELECT now(), now(), ?, 'device', ?, 'SHARED', 'blob', 'STRING',
 left(translate(encode((SELECT string_agg(decode(md5(g::text), 'hex'), ''::bytea) FROM generate_series(1, 400) g), 'base64'), E'\n', ''), ?), now()`,
			tenant, id, n).Error
	}
	fits := func(n int) bool {
		err := protocolTx(t, db, true, func(tx *gorm.DB) error {
			if err := insert(tx, n, 900000001); err != nil {
				return err
			}
			return errRollbackProbe
		})
		return errors.Is(err, errRollbackProbe)
	}
	lo, hi := 1000, 8000 // fits(lo), !fits(hi)
	require.True(t, fits(lo))
	require.False(t, fits(hi), "an incompressible value of %d bytes is over the btree entry limit", hi)
	for hi-lo > 1 {
		if mid := (lo + hi) / 2; fits(mid) {
			lo = mid
		} else {
			hi = mid
		}
	}
	t.Logf("the longest value the facet value index accepts is %d bytes", lo)
	require.NoError(t, protocolTx(t, db, true, func(tx *gorm.DB) error { return insert(tx, lo, 900000001) }))

	require.NoError(t, migration.Migrate(api.RDB.Database), "a value too large for the new index must not fail the migration")
	got = facetIndexes(t, db)
	require.Contains(t, got, schema.FacetValueIndex, "the old index is kept when the new one cannot be built")
	require.NotContains(t, got, schema.FacetMemberIndex)

	require.NoError(t, protocolTx(t, db, true, func(tx *gorm.DB) error {
		return tx.Exec(`DELETE FROM "device-management".entity_attributes WHERE tenant_id = ?`, tenant).Error
	}))
	require.NoError(t, migration.Migrate(api.RDB.Database))
	require.Equal(t, map[string]string{schema.FacetMemberIndex: want}, facetIndexes(t, db), "the swap, once nothing blocks it")
}
