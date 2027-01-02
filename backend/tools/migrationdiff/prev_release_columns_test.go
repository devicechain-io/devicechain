// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const prevRelease = "v2.2.0"

// prevReleaseDatabase is the database the tenant areas are migrated into. A fleet area goes
// into its own, a.database(prevReleaseDatabase), exactly as `verify` lays them out.
const prevReleaseDatabase = "dcprevreleasewriters"

var (
	prevMigrateOnce sync.Once
	prevMigrateErr  error
)

// Separate from the purge drill: its rows and triggers must never affect these replays.
func prevReleaseConn(t *testing.T) *gorm.DB {
	t.Helper()
	return prevReleaseConnTo(t, prevReleaseDatabase)
}

// prevReleaseConnTo opens database once every area's chain, tenant and fleet, is migrated.
func prevReleaseConnTo(t *testing.T, database string) *gorm.DB {
	t.Helper()
	port := 5432
	if raw := os.Getenv("DC_IT_PGPORT"); raw != "" {
		var err error
		port, err = strconv.Atoi(raw)
		require.NoError(t, err, "DC_IT_PGPORT must be a port number")
	}
	host := "localhost"
	if h := os.Getenv("DC_IT_PGHOST"); h != "" {
		host = h
	}
	// Every area's chain is migrated ONCE per test binary: it is the slowest step here
	// (well over a minute), and every test in this file reads the same migrated schema.
	prevMigrateOnce.Do(func() {
		for _, a := range allAreas() {
			if err := migrateChain(context.Background(), a, host, port, "postgres", "postgres", a.database(prevReleaseDatabase)); err != nil {
				prevMigrateErr = fmt.Errorf("migrating %s: %w", a.name, err)
				return
			}
		}
	})
	require.NoError(t, prevMigrateErr)
	db, err := openDatabase(host, port, "postgres", "postgres", database)
	require.NoError(t, err)
	t.Cleanup(func() { closeDatabase(db) })
	return db
}

type prevColumn struct {
	typeText                       string
	notNull, hasDefault, generated bool
	// stored is a STORED generated column (pg_attribute.attgenerated = 's'), the only generated
	// form this release's dump uses. It is narrower than generated, which also covers identity.
	stored bool
}
type prevTable struct{ schema, table string }
type prevCatalog map[prevTable]map[string]prevColumn

// pg_dump quotes a schema name only when it must: the tenant areas' hyphenated names
// are quoted, the fleet schema is not.
var prevTableStart = regexp.MustCompile(`^CREATE TABLE ("(?:[^"]|"")+"|[a-z_][a-z_0-9]*)\.("(?:[^"]|"")+"|[a-z_][a-z_0-9]*) \($`)
var prevCollation = regexp.MustCompile(` COLLATE (?:"(?:[^"]|"")+"|[a-z_][a-z_0-9]*)(?:\.(?:"(?:[^"]|"")+"|[a-z_][a-z_0-9]*))?$`)

// prevStoredGenerated is exactly pg_dump's spelling of a stored generated column. The expression
// must be present; any other GENERATED form (identity, VIRTUAL, BY DEFAULT) stays unrecognized.
var prevStoredGenerated = regexp.MustCompile(`^(.+) GENERATED ALWAYS AS \((.+)\) STORED$`)
var prevColumnLine = regexp.MustCompile(`^\s+("(?:[^"]|"")+"|[a-z_][a-z_0-9]*)\s+(.+)$`)

// This is deliberately an allowlist of pg_dump's type grammar in this release.
// A new/unrecognized spelling must fail, never be silently mistaken for a column.
var prevType = regexp.MustCompile(`^(?:bigint|integer|smallint|boolean|bytea|jsonb|date|text|uuid|name|oid|character(?: varying)?(?:\([0-9]+\))?|numeric(?:\([0-9]+,\s*[0-9]+\))?|double precision|timestamp with time zone)(?:\[\])?$`)

func prevIdent(s string) string {
	if strings.HasPrefix(s, `"`) {
		return strings.ReplaceAll(s[1:len(s)-1], `""`, `"`)
	}
	return s
}
func prevWhitespace(s string) string { return strings.Join(strings.Fields(s), " ") }

// parsePrevColumn reads the part of a pg_dump column line after the name. It reports false for any
// spelling outside the allowlist.
func parsePrevColumn(text string) (prevColumn, bool) {
	rest := prevCollation.ReplaceAllString(text, "")
	col := prevColumn{}
	if strings.HasSuffix(rest, " NOT NULL") {
		col.notNull = true
		rest = strings.TrimSuffix(rest, " NOT NULL")
	}
	if g := prevStoredGenerated.FindStringSubmatch(rest); g != nil {
		col.generated, col.stored = true, true
		rest = g[1]
	}
	if at := strings.Index(rest, " DEFAULT "); at >= 0 {
		if rest[at+len(" DEFAULT "):] == "" {
			return col, false
		}
		col.hasDefault = true
		rest = rest[:at]
	}
	col.typeText = prevWhitespace(rest)
	return col, prevType.MatchString(col.typeText)
}

func prevReleaseFixture(t *testing.T) prevCatalog {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", "prev-release", prevRelease, "*.sql"))
	require.NoError(t, err)
	fixtureAreas, err := prevReleaseFixtureAreas(filepath.Join("testdata", "prev-release", prevRelease))
	require.NoError(t, err)
	if problems := prevReleaseCoverageProblems(fixtureAreas, allAreas(), areasNewSincePrevRelease); len(problems) > 0 {
		t.Fatalf("previous-release fixture coverage:\n  %s", strings.Join(problems, "\n  "))
	}
	result := prevCatalog{}
	seen := map[string]bool{}
	for _, file := range files {
		b, err := os.ReadFile(file)
		require.NoError(t, err)
		var current prevTable
		inTable, found := false, 0
		for i, line := range strings.Split(string(b), "\n") {
			fail := func() { t.Fatalf("%s:%d: unrecognized CREATE TABLE/column line: %q", file, i+1, line) }
			if !inTable {
				if !strings.HasPrefix(line, "CREATE TABLE ") {
					continue
				}
				m := prevTableStart.FindStringSubmatch(line)
				if m == nil {
					fail()
				}
				current = prevTable{prevIdent(m[1]), prevIdent(m[2])}
				require.Equal(t, strings.TrimSuffix(filepath.Base(file), ".sql"), current.schema)
				require.NotContains(t, result, current, "duplicate fixture table")
				result[current] = map[string]prevColumn{}
				seen[current.schema] = true
				inTable = true
				found++
				continue
			}
			// pg_dump may follow ')' with a separate WITH (storage parameters) line.
			if line == ");" || line == ")" {
				require.NotEmpty(t, result[current], "empty fixture table %v", current)
				inTable = false
				continue
			}
			if strings.HasPrefix(strings.TrimSpace(line), "CONSTRAINT ") {
				continue
			}
			m := prevColumnLine.FindStringSubmatch(strings.TrimSuffix(line, ","))
			if m == nil {
				fail()
			}
			// pg_dump prints COLLATE after NOT NULL in the event store. It is
			// column metadata, not part of format_type's type text. Recognize
			// its full identifier grammar; do not discard an arbitrary suffix.
			col, ok := parsePrevColumn(m[2])
			if !ok {
				fail()
			}
			name := prevIdent(m[1])
			require.NotContains(t, result[current], name)
			result[current][name] = col
		}
		require.False(t, inTable, "%s: unterminated table", file)
		require.GreaterOrEqual(t, found, 1, "%s: no tables parsed", file)
	}
	for _, a := range allAreas() {
		if _, isNew := areasNewSincePrevRelease[a.name]; isNew {
			continue
		}
		require.True(t, seen[a.name], "missing fixture for %s", a.name)
	}
	require.Contains(t, result[prevTable{"notification-management", "notification_states"}], "cycle_raised_at")
	require.Contains(t, result[prevTable{"fleet", "cloud_identities"}], "cluster_uid")
	return result
}

// prevColumnViolations compares one column of the previous release with the same column now.
func prevColumnViolations(where string, before, after prevColumn) []string {
	var violations []string
	if prevWhitespace(before.typeText) != prevWhitespace(after.typeText) {
		violations = append(violations, fmt.Sprintf("%s: type changed from %q to %q", where, before.typeText, after.typeText))
	}
	if before.stored != after.stored {
		violations = append(violations, fmt.Sprintf("%s: stored generated column changed (was %t, now %t)", where, before.stored, after.stored))
	}
	// A default does not rescue this one: a default fills an OMITTED column, and a
	// previous-release writer that knows the column binds NULL to it explicitly (absent
	// coordinates, absent measurement metadata), which NOT NULL then refuses.
	if !before.notNull && after.notNull {
		violations = append(violations, where+": nullable column became NOT NULL (an old writer may bind NULL explicitly; a default does not apply)")
	}
	return violations
}

func TestPrevReleaseColumns(t *testing.T) {
	old := prevReleaseFixture(t)
	// Each fixture schema is read from the database its area is migrated into: the fleet
	// schema lives in a database of its own, so reading it from the tenant one would find
	// every fleet table "missing".
	databaseOf := map[string]string{}
	for _, a := range allAreas() {
		databaseOf[a.name] = a.database(prevReleaseDatabase)
	}
	schemas := map[string]bool{}
	for key := range old {
		schemas[key.schema] = true
	}
	live := prevCatalog{}
	for schema := range schemas {
		database, ok := databaseOf[schema]
		require.True(t, ok, "fixture schema %s names no area", schema)
		db := prevReleaseConnTo(t, database)
		rows, err := db.Raw(`SELECT n.nspname, c.relname, a.attname,
   pg_catalog.format_type(a.atttypid, a.atttypmod), a.attnotnull, a.atthasdef,
   (a.attidentity <> '' OR a.attgenerated <> ''), a.attgenerated = 's'
   FROM pg_catalog.pg_attribute a
   JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
   JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
   WHERE n.nspname = ? AND c.relkind IN ('r','p')
   AND a.attnum > 0 AND NOT a.attisdropped`, schema).Rows()
		require.NoError(t, err)
		for rows.Next() {
			var key prevTable
			var name string
			var col prevColumn
			require.NoError(t, rows.Scan(&key.schema, &key.table, &name, &col.typeText, &col.notNull, &col.hasDefault, &col.generated, &col.stored))
			if live[key] == nil {
				live[key] = map[string]prevColumn{}
			}
			live[key][name] = col
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
	}
	var violations []string
	for key, columns := range old {
		now, exists := live[key]
		label := key.schema + "." + key.table
		if !exists {
			violations = append(violations, label+": "+prevRelease+" table missing")
			continue
		}
		for name, before := range columns {
			after, exists := now[name]
			if !exists {
				violations = append(violations, label+"."+name+": "+prevRelease+" column missing (drop/rename)")
				continue
			}
			violations = append(violations, prevColumnViolations(label+"."+name, before, after)...)
		}
		for name, col := range now {
			if _, existed := columns[name]; !existed && col.notNull && !col.hasDefault && !col.generated {
				violations = append(violations, label+"."+name+": added NOT NULL column has no default/identity/generated value")
			}
		}
	}
	sort.Strings(violations)
	if len(violations) > 0 {
		t.Fatalf("%s rolling-writer incompatibilities:\n  %s\nA %s pod's INSERT omits columns it does not know; additions must accept omitted values. Old tables, columns and types must survive the overlap.", prevRelease, strings.Join(violations, "\n  "), prevRelease)
	}
}

// A stored generated column is read from pg_dump's own spelling and nothing looser, and a column
// that gains or loses the generation is a violation both ways.
func TestParsePrevColumnStoredGenerated(t *testing.T) {
	col, ok := parsePrevColumn("boolean GENERATED ALWAYS AS (true) STORED")
	require.True(t, ok)
	require.Equal(t, prevColumn{typeText: "boolean", generated: true, stored: true}, col)
	col, ok = parsePrevColumn("boolean GENERATED ALWAYS AS (true) STORED NOT NULL")
	require.True(t, ok)
	require.True(t, col.notNull && col.stored)
	for _, bad := range []string{
		"boolean GENERATED ALWAYS AS () STORED",
		"boolean GENERATED ALWAYS AS (true) VIRTUAL",
		"boolean GENERATED ALWAYS AS IDENTITY",
		"boolean GENERATED BY DEFAULT AS (true) STORED",
		"geometry GENERATED ALWAYS AS (true) STORED",
		"boolean DEFAULT ",
	} {
		_, ok := parsePrevColumn(bad)
		require.False(t, ok, bad)
	}
}

func TestPrevColumnViolationsCatchStoredGenerationBothWays(t *testing.T) {
	gen := prevColumn{typeText: "boolean", generated: true, stored: true}
	plain := prevColumn{typeText: "boolean"}
	require.Empty(t, prevColumnViolations("t.c", gen, gen))
	require.Empty(t, prevColumnViolations("t.c", plain, plain))
	require.Contains(t, strings.Join(prevColumnViolations("t.c", gen, plain), "\n"), "stored generated column changed")
	require.Contains(t, strings.Join(prevColumnViolations("t.c", plain, gen), "\n"), "stored generated column changed")
	retyped := prevColumn{typeText: "text", generated: true, stored: true}
	require.Contains(t, strings.Join(prevColumnViolations("t.c", gen, retyped), "\n"), "type changed")
}
