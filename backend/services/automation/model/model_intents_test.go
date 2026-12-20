// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type columnShape struct {
	Type     string
	Nullable bool
	Default  string
	Length   int64
}

func tableShape(t *testing.T, db *gorm.DB, table string) map[string]columnShape {
	t.Helper()
	types, err := db.Migrator().ColumnTypes(table)
	require.NoError(t, err)
	shape := map[string]columnShape{}
	for _, c := range types {
		nullable, _ := c.Nullable()
		def, _ := c.DefaultValue()
		length, _ := c.Length()
		shape[c.Name()] = columnShape{Type: c.DatabaseTypeName(), Nullable: nullable, Default: def, Length: length}
	}
	return shape
}

func indexNames(t *testing.T, db *gorm.DB, table string) []string {
	t.Helper()
	var names []string
	require.NoError(t, db.Raw(`SELECT name FROM sqlite_master WHERE type='index' AND tbl_name = ? AND sql IS NOT NULL ORDER BY name`, table).Scan(&names).Error)
	sort.Strings(names)
	return names
}

func tableDDL(t *testing.T, db *gorm.DB, table string) string {
	t.Helper()
	var ddl string
	require.NoError(t, db.Raw(`SELECT sql FROM sqlite_master WHERE type='table' AND name = ?`, table).Scan(&ddl).Error)
	return ddl
}

// checkOf returns the normalized CHECK clause of a table's stored DDL, or "".
func checkOf(t *testing.T, db *gorm.DB, table string) string {
	t.Helper()
	ddl := tableDDL(t, db, table)
	i := strings.Index(ddl, "CHECK")
	if i < 0 {
		return ""
	}
	return strings.Join(strings.Fields(ddl[i:]), " ")
}

// TestIntentModelsMatchTheMigration is the guard between the migration's snapshot and the live
// models: the migration declares its own copy of every shape, so nothing but this test notices a
// model that drifted from the DDL it reads and writes.
func TestIntentModelsMatchTheMigration(t *testing.T) {
	migrated := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, schema.NewIntentsSchema().Migrate(migrated))
	require.NoError(t, schema.NewIntentPromotionSchema().Migrate(migrated))
	live := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, live.AutoMigrate(IntentModels...))

	for _, table := range []string{"intents", "intent_versions", "intent_events", "intent_authorship"} {
		want := tableShape(t, migrated, table)
		require.NotEmpty(t, want, table)
		require.Equal(t, want, tableShape(t, live, table), table)
		// The migration adds its own indexes by hand, so the live models' tag indexes must be a
		// subset of what it built.
		for _, name := range indexNames(t, live, table) {
			require.Contains(t, indexNames(t, migrated, table), name, table)
		}
		require.Equal(t, checkOf(t, migrated, table), checkOf(t, live, table), table)
	}
	require.NotEmpty(t, checkOf(t, migrated, "intents"), "the comparison must not be vacuous")
}

// The header and the versions are audited; the journal is not, and every table is tenant-scoped.
func TestIntentModelsAreInTheTenantScopeAndAuditJournalAsDesigned(t *testing.T) {
	db := partialupdatetest.NewSQLiteDB(t, IntentModels...)
	ctx := core.WithTenant(context.Background(), "acme")
	audited := func(table string) int64 {
		var n int64
		require.NoError(t, db.Raw(`SELECT count(*) FROM audit_events WHERE table_name LIKE ?`, "%"+table).Scan(&n).Error)
		return n
	}
	in := &Intent{Token: "t1", Name: "n", Owner: "u", Lifecycle: "DRAFT"}
	require.NoError(t, db.WithContext(ctx).Create(in).Error)
	require.Equal(t, "acme", in.TenantId, "the tenant is stamped from the context")
	require.NoError(t, db.WithContext(ctx).Create(&IntentVersion{IntentId: int64(in.ID), Version: 1, Spec: "{}",
		SpecDigest: "d", SpecSchema: 1, CompilerBuild: "b", GroupToken: "g", GroupVersion: 1, PointKey: "k",
		Class: "SCHEDULE", PublishedBy: "u"}).Error)
	require.NoError(t, db.WithContext(ctx).Create(&IntentEvent{IntentId: int64(in.ID), At: time.Now(), Kind: "CREATED"}).Error)
	require.Equal(t, int64(1), audited("intents"), "the header is audited (negative control: the exemption is per model)")
	require.Equal(t, int64(1), audited("intent_versions"), "a published version is audited")
	require.Zero(t, audited("intent_events"), "the journal stays out of the audit journal")

	var rows []IntentEvent
	require.Error(t, db.Find(&rows).Error, "fail closed: no tenant in the context")
	require.NoError(t, db.WithContext(core.WithTenant(context.Background(), "globex")).Find(&rows).Error)
	require.Empty(t, rows)
}
