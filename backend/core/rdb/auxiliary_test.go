// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Record the real GORM calls in order. Substitute catalog results at the driver
// boundary so the statement regression also runs without PostgreSQL.
type grantTrace struct {
	sql        []string
	runtime    bool
	membership bool
	extra      bool
}

func (g *grantTrace) open(t *testing.T) *gorm.DB {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { pool.Close() })
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("catalog", func(tx *gorm.DB) {
		q := tx.Statement.SQL.String()
		g.sql = append(g.sql, q)
		answer := "SELECT 1 WHERE false"
		switch {
		case q == "SELECT current_database()":
			answer = "SELECT 'db'"
		case strings.HasPrefix(q, "SELECT oid FROM pg_roles"):
			answer = "SELECT 42"
		case strings.Contains(q, "session_user AS session_user"):
			answer = "SELECT 'reader' AS session_user, 'reader' AS current_user, 'db' AS database, 42 AS oid"
		case strings.Contains(q, "has_function_privilege") && strings.HasPrefix(q, "SELECT EXISTS (SELECT FROM pg_proc"):
			answer = "SELECT false"
		case strings.Contains(q, "current_schemas("):
			answer = "SELECT true"
		case strings.Contains(q, "pg_has_role") && strings.Contains(q, "'MEMBER'") && g.membership:
			answer = "SELECT 'writers'"
		case strings.Contains(q, "LEFT JOIN pg_attribute a ON a.attrelid = c.oid"):
			answer = "SELECT 'items' AS relname, 'name' AS attname"
			for _, g := range minimalManifest("fleet") {
				answer += " UNION ALL SELECT '" + g.Table + "', NULL"
			}
		case strings.HasPrefix(q, "SELECT c.relname, p.priv") && strings.Contains(q, "has_table_privilege") && g.runtime:
			answer = "SELECT '" + MigrationTableName("fleet") + "' AS relname, 'SELECT' AS priv" +
				" UNION ALL SELECT 'audit_events', 'INSERT' UNION ALL SELECT 'audit_events', 'SELECT' UNION ALL SELECT 'purged_tenants', 'SELECT'"
		case strings.HasPrefix(q, "SELECT c.relname, a.attname, p.priv") && !g.runtime:
			answer = "SELECT 'items' AS relname, 'name' AS attname, 'UPDATE' AS priv"
			if g.extra {
				answer += " UNION ALL SELECT 'items', 'secret', 'UPDATE'"
			}
		case strings.Contains(q, "obj_description"):
			answer = "SELECT '" + grantStamp(minimalManifest("fleet")) + "'"
		case strings.HasPrefix(q, "SELECT has_schema_privilege"):
			answer = "SELECT true"
		case strings.Contains(q, "server_version_num"):
			answer = "SELECT 160000"
		}
		tx.Statement.SQL.Reset()
		tx.Statement.SQL.WriteString(answer)
		tx.Statement.Vars = nil
	}))
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("record", func(tx *gorm.DB) {
		g.sql = append(g.sql, tx.Statement.SQL.String())
		tx.Statement.SQL.Reset()
		tx.Statement.SQL.WriteString("SELECT 1")
	}))
	return db
}

var readerGrants = []Grant{{Table: "items", Columns: map[Priv][]string{PrivUpdate: {"name"}}}}

func TestRuntimeGrantStatements(t *testing.T) {
	trace := grantTrace{runtime: true}
	db := trace.open(t)
	ctx := context.Background()
	m := minimalManifest("fleet")
	require.NoError(t, ApplyRuntimeGrants(ctx, db, "fleet", "reader", m))
	_, err := VerifyRuntimePrivileges(ctx, db, "fleet", m)
	require.NoError(t, err)
	// SQL and order from the pre-split implementation, including catalog reads.
	require.Equal(t, "e8dbb0be69d78b70a756ec75e2158a73ce2db753248386a3a22cdc4365481323", fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(trace.sql, "\n")))))
}

func TestAuxiliaryPreservesStamp(t *testing.T) {
	var trace grantTrace
	db := trace.open(t)
	ctx := context.Background()
	require.Error(t, ApplyAuxiliaryGrants(ctx, db, "fleet", AreaRoleName("db", "fleet"), readerGrants))
	require.NoError(t, ApplyAuxiliaryGrants(ctx, db, "fleet", "reader", readerGrants))
	for _, q := range trace.sql {
		require.NotContains(t, q, "COMMENT ON SCHEMA")
		require.NotContains(t, q, "PUBLIC")
	}
	require.Contains(t, trace.sql, `GRANT UPDATE ("name") ON TABLE "fleet"."items" TO "reader"`)
	require.Error(t, ValidateManifest("fleet", readerGrants))
	bad := []Grant{{Table: "items", Columns: map[Priv][]string{PrivDelete: {"name"}}}}
	require.Error(t, ApplyAuxiliaryGrants(context.Background(), nil, "fleet", "reader", bad))
	require.Error(t, VerifyAuxiliaryPrivileges(context.Background(), nil, "fleet", "reader", bad))
}

// Run the serving queries' predicates on small catalog fixtures. PostgreSQL
// integration tests cover the real ACL expansion and effective EXECUTE.
func TestAuxiliaryCatalogScope(t *testing.T) {
	var trace grantTrace
	require.NoError(t, VerifyAuxiliaryPrivileges(t.Context(), trace.open(t), "fleet", "reader", readerGrants))
	db, err := gorm.Open(sqlite.Open(":memory:"))
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { pool.Close() })
	check := func(t *testing.T, catalog, rows string, want bool, args ...any) {
		t.Helper()
		for _, q := range trace.sql {
			_, from, match := strings.Cut(q, catalog)
			if !match {
				continue
			}
			_, predicate, ok := strings.Cut(from, "WHERE ")
			require.True(t, ok)
			predicate, _, _ = strings.Cut(predicate, "ORDER BY")
			if strings.HasPrefix(q, "SELECT EXISTS") {
				predicate = strings.TrimSuffix(predicate, ")")
			}
			predicate = strings.ReplaceAll(predicate, "?::oid", "?")
			predicate = strings.ReplaceAll(predicate, "has_function_privilege(?, p.oid, 'EXECUTE')", "?")
			var got bool
			stmt := "SELECT EXISTS (SELECT 1 FROM " + rows + " WHERE " + predicate + ")"
			require.NoError(t, pool.QueryRowContext(t.Context(), stmt, args...).Scan(&got))
			require.Equal(t, want, got)
			return
		}
		t.Fatal("missing catalog query", catalog)
	}
	t.Run("outside definer", func(t *testing.T) {
		const catalog = "SELECT EXISTS (SELECT FROM pg_proc"
		const rows = "(SELECT 'dc_rollout_fence' AS nspname) n, (SELECT true AS prosecdef) p"
		check(t, catalog, rows, true, "fleet", true)
		check(t, catalog, rows, false, "fleet", false)
	})
	t.Run("outside defaults", func(t *testing.T) {
		const rows = "(SELECT 1 AS oid, 2 AS nspowner) s, (SELECT 3 AS defaclnamespace, 4 AS defaclrole, 'r' AS defaclobjtype) d, "
		const catalog = "FROM pg_default_acl d CROSS JOIN"
		check(t, catalog, rows+"(SELECT 42 AS grantee) a", true, 42, 42)
		check(t, catalog, rows+"(SELECT 0 AS grantee) a", false, 42, 42)
	})
	t.Run("large object read", func(t *testing.T) {
		for _, grantee := range []int{42, 0, 43} {
			check(t, "FROM pg_largeobject_metadata l CROSS JOIN",
				"(SELECT ? AS grantee, 'SELECT' AS privilege_type, false AS is_grantable) a", grantee != 43, grantee, 42)
		}
	})
}

func TestAuxiliaryInheritedRight(t *testing.T) {
	trace := grantTrace{membership: true}
	err := VerifyAuxiliaryPrivileges(context.Background(), trace.open(t), "fleet", "reader", readerGrants)
	require.ErrorContains(t, err, "writers")
}

func TestAuxiliaryExtraColumnUpdate(t *testing.T) {
	var trace grantTrace
	db := trace.open(t)
	verify := func() error {
		return VerifyAuxiliaryPrivileges(context.Background(), db, "fleet", "reader", readerGrants)
	}
	require.NoError(t, verify())
	require.ErrorContains(t, VerifyAuxiliaryPrivileges(context.Background(), db, "fleet", "other", readerGrants), "expected auxiliary login")
	trace.extra = true
	require.ErrorContains(t, verify(), "items.secret UPDATE")
}
