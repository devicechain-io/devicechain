// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// countingNamer counts how often a handle works out a table name.
type countingNamer struct {
	schema.NamingStrategy
	tables int
}

func (n *countingNamer) TableName(table string) string {
	n.tables++
	return n.NamingStrategy.TableName(table)
}

// dryRunApi builds statements under a table prefix without running them, and records each.
func dryRunApi(tb testing.TB, prefix string) (*Api, *string, *countingNamer) {
	tb.Helper()
	namer := &countingNamer{NamingStrategy: schema.NamingStrategy{TablePrefix: prefix}}
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{DryRun: true, NamingStrategy: namer})
	require.NoError(tb, err)
	conn, err := db.DB()
	require.NoError(tb, err)
	tb.Cleanup(func() { _ = conn.Close() })
	var last string
	require.NoError(tb, db.Callback().Query().After("gorm:query").Register("test:sql", func(tx *gorm.DB) {
		last = tx.Statement.SQL.String()
	}))
	return NewApi(&rdb.RdbManager{Database: db}), &last, namer
}

// Each handle reads its own area's tables, whichever handle in the process asked first.
func TestCurrentDeviceTokensNamesItsOwnHandlesTables(t *testing.T) {
	area, areaSQL, _ := dryRunApi(t, "device-management.")
	other, otherSQL, _ := dryRunApi(t, "other.")
	read := func(api *Api) {
		_, err := api.CurrentDeviceTokens(t.Context(), "acme", []uint{1, 2})
		require.NoError(t, err)
	}
	want := func(schema string) string {
		return "SELECT id, token, COALESCE((SELECT version FROM `" + schema + "`.`event_scope_versions` WHERE tenant_id = ?), 'initial') AS scope_version" +
			" FROM `" + schema + "`.`devices` WHERE (tenant_id = ? AND id IN (?,?)) AND `devices`.`deleted_at` IS NULL"
	}
	for range 2 {
		read(area)
		read(other)
		require.Equal(t, want("device-management"), *areaSQL)
		require.Equal(t, want("other"), *otherSQL)
	}
}

// Working out a table name runs gorm's plural rules, which at one read per event was a sixth of
// the service's CPU: only a handle's first read may do it.
func TestCurrentDeviceTokensWorksOutTableNamesOnce(t *testing.T) {
	api, _, namer := dryRunApi(t, "device-management.")
	read := func() {
		_, err := api.CurrentDeviceTokens(t.Context(), "acme", []uint{1})
		require.NoError(t, err)
	}
	read()
	first := namer.tables
	require.Positive(t, first)
	for range 5 {
		read()
	}
	require.Equal(t, first, namer.tables)
}

// BenchmarkCurrentDeviceTokensStatement is the client side of the read, without the database.
func BenchmarkCurrentDeviceTokensStatement(b *testing.B) {
	api, _, _ := dryRunApi(b, "device-management.")
	b.ReportAllocs()
	for b.Loop() {
		if _, err := api.CurrentDeviceTokens(b.Context(), "acme", []uint{1}); err != nil {
			b.Fatal(err)
		}
	}
}
