// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

var sbomTables = []string{
	"sbom_revisions", "sbom_components", "sbom_heads", "sbom_feed_generations",
	"sbom_advisory_pairs", "sbom_feed_heads", "sbom_import_attempts",
}

func TestSBOMFrozenPrefix(t *testing.T) {
	at := chainIndex(t, "20270710000100")
	require.Greater(t, at, chainIndex(t, "20270601000131"))
	// Exercise the area's namer without relying on a default search_path.
	const prefix = "update_management_"
	db := sqlitetest.OpenMemory(t, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: prefix}})
	require.NoError(t, Migrations[at].Migrate(db))
	var tables []string
	require.NoError(t, db.Raw("SELECT name FROM sqlite_master WHERE type='table'").Scan(&tables).Error)
	var want []string
	for _, name := range sbomTables {
		want = append(want, prefix+name)
	}
	require.ElementsMatch(t, want, tables)
}

func TestSBOMTenantKeys(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, newSBOMSchema().Migrate(db))
	for _, table := range sbomTables {
		t.Run(table, func(t *testing.T) {
			var count int
			require.NoError(t, db.Raw(`SELECT count(*) FROM pragma_table_info(?)
				WHERE name='tenant_id' AND type='TEXT' AND "notnull"=1 AND pk=1`, table).Row().Scan(&count))
			require.Equal(t, 1, count, "purge needs a required character tenant_id leading the primary key")
			var wrong []string
			require.NoError(t, db.Raw(`SELECT i.name FROM pragma_index_list(?) i
				JOIN pragma_index_info(i.name) c ON c.seqno=0 WHERE c.name <> 'tenant_id'`, table).Scan(&wrong).Error)
			require.Empty(t, wrong, "all indexes start with tenant_id")
		})
	}
}

func TestSBOMReplayAfterEveryStatement(t *testing.T) {
	m := newSBOMSchema()
	catalog := func(db *gorm.DB) []string {
		var ddl []string
		require.NoError(t, db.Raw("SELECT sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY name").Scan(&ddl).Error)
		return ddl
	}
	clean := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, m.Migrate(clean))
	want := catalog(clean)
	require.Len(t, want, len(sbomTables)+3) // history, matching, lease
	for stop := 1; stop <= len(want); stop++ {
		t.Run(fmt.Sprint(stop), func(t *testing.T) {
			db := sqlitetest.OpenMemory(t, nil)
			interrupted := errors.New("lost reply after DDL")
			n := 0
			raw := db.Callback().Raw()
			require.NoError(t, raw.After("gorm:raw").Register("stop_sbom", func(tx *gorm.DB) {
				n++
				if n == stop {
					tx.AddError(interrupted)
				}
			}))
			require.ErrorIs(t, m.Migrate(db), interrupted)
			require.NoError(t, raw.Remove("stop_sbom"))
			require.Len(t, catalog(db), stop)
			require.NoError(t, m.Migrate(db))
			require.Equal(t, want, catalog(db))
		})
	}
}

func TestSBOMOldArtifactWriter(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewArtifactsSchema().Migrate(db))
	require.NoError(t, NewUploadLeaseSchema().Migrate(db))
	require.NoError(t, newUploadLeaseIDSchema().Migrate(db))
	// Reuse the same prepared statement and connection across expansion.
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	insert, err := pool.Prepare(`INSERT INTO artifacts
		(tenant_id,token,kind,name,version,component,size_bytes,digest,media_type,compatible_profiles,trust_status,state)
		VALUES ('sample',?,'FIRMWARE','fixture',?,'main',1,'sample','a/b','[]','UNVERIFIED','UPLOADING')`)
	require.NoError(t, err)
	defer insert.Close()
	_, err = insert.Exec("first", "1")
	require.NoError(t, err)
	require.NoError(t, newSBOMSchema().Migrate(db))
	_, err = insert.Exec("second", "2")
	require.NoError(t, err)
	result := db.Exec("UPDATE artifacts SET upload_lease_id = 'fixture' WHERE tenant_id = 'sample' AND state = 'UPLOADING'")
	require.NoError(t, result.Error)
	require.EqualValues(t, 2, result.RowsAffected)
}
