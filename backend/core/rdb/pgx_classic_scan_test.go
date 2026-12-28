// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

// The type-level half of pgx_classic_scan.go's guarantee, answerable without a server:
// the wrappers withhold driver.RowsColumnScanner and NOTHING else. The live half — real
// rows through real connections, and the scanned values compared — is in
// pgx_classic_scan_integration_test.go.

import (
	"database/sql/driver"
	"fmt"
	"reflect"
	"runtime/debug"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The interfaces the wrappers exist to keep, named so a lost one is a compile error here
// before it is a test failure below.
var (
	_ driver.Connector = classicRowsConnector{}

	_ driver.Conn                   = (*classicRowsConn)(nil)
	_ driver.ConnBeginTx            = (*classicRowsConn)(nil)
	_ driver.ConnPrepareContext     = (*classicRowsConn)(nil)
	_ driver.QueryerContext         = (*classicRowsConn)(nil)
	_ driver.ExecerContext          = (*classicRowsConn)(nil)
	_ driver.Pinger                 = (*classicRowsConn)(nil)
	_ driver.SessionResetter        = (*classicRowsConn)(nil)
	_ driver.NamedValueChecker      = (*classicRowsConn)(nil)
	_ interface{ Conn() *pgx.Conn } = (*classicRowsConn)(nil)

	_ driver.Stmt             = (*classicRowsStmt)(nil)
	_ driver.StmtExecContext  = (*classicRowsStmt)(nil)
	_ driver.StmtQueryContext = (*classicRowsStmt)(nil)

	_ driver.Rows                           = (*classicRows)(nil)
	_ driver.RowsColumnTypeDatabaseTypeName = (*classicRows)(nil)
	_ driver.RowsColumnTypeLength           = (*classicRows)(nil)
	_ driver.RowsColumnTypePrecisionScale   = (*classicRows)(nil)
	_ driver.RowsColumnTypeScanType         = (*classicRows)(nil)
)

// withheld is the ONE thing the rows wrapper drops: driver.RowsColumnScanner's methods.
var withheld = map[string]bool{"NextRow": true, "ScanColumn": true}

// methodSet renders a type's method set as name → signature with the receiver dropped,
// so a wrapper's promoted or overriding method compares equal to pgx's original.
func methodSet(t reflect.Type) map[string]string {
	out := make(map[string]string, t.NumMethod())
	for i := 0; i < t.NumMethod(); i++ {
		m := t.Method(i)
		var in, res []string
		for j := 1; j < m.Type.NumIn(); j++ { // 0 is the receiver
			in = append(in, m.Type.In(j).String())
		}
		for j := 0; j < m.Type.NumOut(); j++ {
			res = append(res, m.Type.Out(j).String())
		}
		out[m.Name] = fmt.Sprintf("(%s) (%s)", strings.Join(in, ", "), strings.Join(res, ", "))
	}
	return out
}

func names(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TestPgxClassicScanDrift is the drift guard named in pgx_classic_scan.go. It compares
// each wrapper's method set with pgx's, so a method pgx ADDS in a future version — which
// database/sql may discover by interface assertion — must reach the wrapper, and one the
// wrapper overrides must keep pgx's signature. Only NextRow/ScanColumn may differ.
func TestPgxClassicScanDrift(t *testing.T) {
	// The exclusion means something only while pgx actually has the methods; if it stops
	// implementing RowsColumnScanner (or renames it), this file may have done its job —
	// see its EXIT CONDITION. (The interface itself cannot be named here: it is Go 1.27
	// and this module's go line is 1.26, so it is checked by method name throughout.)
	for n := range withheld {
		_, ok := reflect.TypeFor[*stdlib.Rows]().MethodByName(n)
		require.True(t, ok, "pgx's rows no longer have %s: revisit pgx_classic_scan.go", n)
	}

	for _, tc := range []struct {
		name      string
		pgx, ours reflect.Type
		excluded  map[string]bool
	}{
		{"conn", reflect.TypeFor[*stdlib.Conn](), reflect.TypeFor[*classicRowsConn](), nil},
		{"stmt", reflect.TypeFor[*stdlib.Stmt](), reflect.TypeFor[*classicRowsStmt](), nil},
		{"rows", reflect.TypeFor[*stdlib.Rows](), reflect.TypeFor[*classicRows](), withheld},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := methodSet(tc.pgx)
			for n := range tc.excluded {
				require.Contains(t, want, n, "an exclusion pgx no longer has is a stale exclusion")
				delete(want, n)
			}
			got := methodSet(tc.ours)
			assert.Equal(t, names(want), names(got),
				"the wrapper's method set must be pgx's minus the exclusions %v, exactly", names2(tc.excluded))
			assert.Equal(t, want, got, "a wrapper method's signature drifted from pgx's")
		})
	}

	// pgx's connector is unexported and reached only through driver.Connector, so the
	// wrapper forwards just that interface. Were pgx to give it io.Closer (database/sql
	// calls Close on a connector that has it when the DB closes), the wrapper would drop
	// it silently; this is where that would show.
	conn := reflect.TypeOf(stdlib.GetConnector(pgx.ConnConfig{}))
	assert.Equal(t, []string{"Connect", "Driver"}, names(methodSet(conn)),
		"pgx's connector gained a method classicRowsConnector does not forward")
}

// TestPgxClassicScanInterfaces states the same thing by interface rather than by method:
// every optional database/sql/driver interface pgx implements, the wrapper implements,
// except RowsColumnScanner, which the rows wrapper must NOT. The list is the driver
// package's optional interfaces for each role; the drift test above covers the ones
// nobody has written yet.
func TestPgxClassicScanInterfaces(t *testing.T) {
	type iface struct {
		name string
		typ  reflect.Type
	}
	of := func(name string, typ reflect.Type) iface { return iface{name, typ} }

	conn := []iface{
		of("Conn", reflect.TypeFor[driver.Conn]()),
		of("ConnBeginTx", reflect.TypeFor[driver.ConnBeginTx]()),
		of("ConnPrepareContext", reflect.TypeFor[driver.ConnPrepareContext]()),
		of("QueryerContext", reflect.TypeFor[driver.QueryerContext]()),
		of("Queryer", reflect.TypeFor[driver.Queryer]()),
		of("ExecerContext", reflect.TypeFor[driver.ExecerContext]()),
		of("Execer", reflect.TypeFor[driver.Execer]()),
		of("Pinger", reflect.TypeFor[driver.Pinger]()),
		of("SessionResetter", reflect.TypeFor[driver.SessionResetter]()),
		of("Validator", reflect.TypeFor[driver.Validator]()),
		of("NamedValueChecker", reflect.TypeFor[driver.NamedValueChecker]()),
		of("Conn() *pgx.Conn", reflect.TypeFor[interface{ Conn() *pgx.Conn }]()),
	}
	stmt := []iface{
		of("Stmt", reflect.TypeFor[driver.Stmt]()),
		of("StmtExecContext", reflect.TypeFor[driver.StmtExecContext]()),
		of("StmtQueryContext", reflect.TypeFor[driver.StmtQueryContext]()),
		of("NamedValueChecker", reflect.TypeFor[driver.NamedValueChecker]()),
		of("ColumnConverter", reflect.TypeFor[driver.ColumnConverter]()),
	}
	rows := []iface{
		of("Rows", reflect.TypeFor[driver.Rows]()),
		of("RowsColumnTypeDatabaseTypeName", reflect.TypeFor[driver.RowsColumnTypeDatabaseTypeName]()),
		of("RowsColumnTypeLength", reflect.TypeFor[driver.RowsColumnTypeLength]()),
		of("RowsColumnTypeNullable", reflect.TypeFor[driver.RowsColumnTypeNullable]()),
		of("RowsColumnTypePrecisionScale", reflect.TypeFor[driver.RowsColumnTypePrecisionScale]()),
		of("RowsColumnTypeScanType", reflect.TypeFor[driver.RowsColumnTypeScanType]()),
		of("RowsNextResultSet", reflect.TypeFor[driver.RowsNextResultSet]()),
	}

	check := func(t *testing.T, list []iface, pgxT, oursT reflect.Type) {
		for _, i := range list {
			assert.Equal(t, pgxT.Implements(i.typ), oursT.Implements(i.typ),
				"%s: pgx implements it = %v, the wrapper = %v", i.name, pgxT.Implements(i.typ), oursT.Implements(i.typ))
		}
	}
	t.Run("conn", func(t *testing.T) {
		check(t, conn, reflect.TypeFor[*stdlib.Conn](), reflect.TypeFor[*classicRowsConn]())
	})
	t.Run("stmt", func(t *testing.T) {
		check(t, stmt, reflect.TypeFor[*stdlib.Stmt](), reflect.TypeFor[*classicRowsStmt]())
	})
	t.Run("rows", func(t *testing.T) {
		check(t, rows, reflect.TypeFor[*stdlib.Rows](), reflect.TypeFor[*classicRows]())
		// driver.RowsColumnScanner is {NextRow() error; ScanColumn(ScanContext, int, any)
		// error}; database/sql takes the per-column path only when BOTH are present, and
		// the wrapper must have NEITHER under any signature.
		for n := range withheld {
			_, has := reflect.TypeFor[*stdlib.Rows]().MethodByName(n)
			assert.True(t, has, "the control: pgx's rows have %s", n)
			_, has = reflect.TypeFor[*classicRows]().MethodByName(n)
			assert.False(t, has, "the wrapper has %s, so database/sql may take the per-column "+
				"reflection path again", n)
		}
	})
}

// The versions pgx_classic_scan.go was written against and checked line by line. The
// replication is only as faithful as the last time someone re-read upstream, so a bump of
// either module (Dependabot raises them weekly) must fail here until it is re-read.
const (
	pgxClassicGormPostgresVersion = "v1.6.3"
	// v5.13.0 re-read against v5.12.0: the whole stdlib package differs only in
	// Rows.ColumnTypeLength and ColumnTypePrecisionScale (unconstrained varchar/numeric,
	// time precision). sql_go1.27.go (ScanColumn, isSQLScanDestination), OpenDB and
	// GetConnector are byte-identical, so the 2026-11-13 measurement in pgx_classic_scan.go
	// still holds and the exit condition is not met.
	// v5.14.0 re-read against v5.13.0: OpenDB is unchanged; GetConnector connects as before
	// through a closure; ScanColumn now unwraps pgtype.Map.SQLScanner and is still the
	// per-column path; Rows.Next is unchanged. BenchmarkPgxScan (PostgreSQL 16, n=10): 47 ms/op
	// with this workaround, 53 ms/op without it, so the exit condition is still not met.
	pgxClassicPgxVersion = "v5.14.0"
)

// TestPgxClassicScanUpstreamPins is the drift guard for what the method-set tests cannot
// see: BEHAVIOUR. newPostgresDialector re-implements gorm.io/driver/postgres's
// Dialector.Initialize, so an upstream change to Initialize (a new Config field honoured,
// a different default, another OptionOpenDB) would silently not reach any service. And the
// file's EXIT CONDITION is a pgx change. Neither is visible by type, so the linked versions
// are pinned and a bump is a deliberate re-check.
func TestPgxClassicScanUpstreamPins(t *testing.T) {
	bi, ok := debug.ReadBuildInfo()
	require.True(t, ok, "no build info in the test binary; cannot read the linked module versions")
	linked := map[string]string{}
	for _, d := range bi.Deps {
		v := d.Version
		if d.Replace != nil {
			v = d.Replace.Version
		}
		linked[d.Path] = v
	}
	for _, pin := range []struct{ path, want, recheck string }{
		{"gorm.io/driver/postgres", pgxClassicGormPostgresVersion,
			"re-read its postgres.go Dialector.Initialize and New, diff them against " +
				"newPostgresDialector in pgx_classic_scan.go (DSN parse, PreferSimpleProtocol, the " +
				"time-zone runtime parameter and TimestampCodec, OptionOpenDB, any new Config field), " +
				"port any change, then update pgxClassicGormPostgresVersion"},
		{"github.com/jackc/pgx/v5", pgxClassicPgxVersion,
			"run BenchmarkPgxScan and follow pgx_classic_scan.go's EXIT CONDITION (v5.12.0 caches " +
				"isSQLScanDestination yet native still measured ~15% slower than classic), check that " +
				"stdlib.OpenDB is still sql.OpenDB(GetConnector(...)) and nothing more, then update " +
				"pgxClassicPgxVersion"},
	} {
		got, found := linked[pin.path]
		require.True(t, found, "%s is no longer linked into core; revisit pgx_classic_scan.go", pin.path)
		assert.Equal(t, pin.want, got, "%s moved from %s to %s: %s", pin.path, pin.want, got, pin.recheck)
	}
}

func names2(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// A password may contain what looks like a time zone setting. Taken as one, part of the password is
// sent as the session's zone and then printed by the error that refuses it.
func TestDSNTimeZoneIsNotReadFromThePassword(t *testing.T) {
	const password = "aaa timezone=SecretPart bbb&TimeZone=Other"
	for name, tc := range map[string]struct {
		extra map[string]string
		zone  string
		ok    bool
	}{
		"password only":      {nil, "", false},
		"and a real one":     {map[string]string{"timezone": "America/New_York"}, "America/New_York", true},
		"the other spelling": {map[string]string{"TimeZone": "UTC"}, "UTC", true},
	} {
		t.Run(name, func(t *testing.T) {
			for _, dsn := range []string{
				postgresKeywordDSN("u", password, "127.0.0.1", 5432, "d", "disable", tc.extra),
				postgresURL("u", password, "127.0.0.1", 5432, "d", "disable", tc.extra),
			} {
				cfg, err := pgx.ParseConfig(dsn)
				require.NoError(t, err)
				require.Equal(t, password, cfg.Password)
				zone, ok := dsnTimeZone(dsn, cfg.RuntimeParams)
				assert.Equal(t, tc.ok, ok)
				assert.Equal(t, tc.zone, zone)
			}
		})
	}
}

// PGTZ reaches the same parameter map, and never set a scan location before.
func TestDSNTimeZoneIgnoresTheEnvironment(t *testing.T) {
	t.Setenv("PGTZ", "America/New_York")
	dsn := postgresKeywordDSN("u", "p", "127.0.0.1", 5432, "d", "disable", nil)
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	require.Equal(t, "America/New_York", cfg.RuntimeParams["timezone"])
	_, ok := dsnTimeZone(dsn, cfg.RuntimeParams)
	assert.False(t, ok)
}
