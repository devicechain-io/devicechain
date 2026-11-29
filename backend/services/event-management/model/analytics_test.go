// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/prometheus/client_golang/prometheus"
	"gorm.io/gorm"
)

// The unit tests here assert the SHAPE of the read surface's SQL. They cannot assert
// its BEHAVIOUR — whether a reader can actually reach another tenant's rows is a
// question about grants, view expansion and current_user, none of which sqlite has.
// That is what analytics_integration_test.go is for, and neither file substitutes for
// the other: this one fails fast on a predicate somebody deleted while editing, that
// one fails on a boundary that only a real connection can test.

// TestEveryAnalyticsViewCarriesTheTenantPredicate is the cheapest possible guard on the
// one clause the whole surface rests on.
//
// 🔴 It is worth having precisely because the clause is easy to lose and impossible to
// miss the absence of from the outside: a view without it still exists, still has the
// right columns, still returns rows, and returns EVERY tenant's.
func TestEveryAnalyticsViewCarriesTheTenantPredicate(t *testing.T) {
	if len(analyticsViews) == 0 {
		t.Fatal("no analytics views are declared, so this test would pass having checked nothing")
	}
	for _, v := range analyticsViews {
		stmt := v.createViewStmt()
		want := fmt.Sprintf(`WHERE "tenant_id" = %q.reader_tenant()`, AnalyticsSchema)
		if !strings.Contains(stmt, want) {
			t.Errorf("view %s does not filter on the reader's tenant; want %q in:\n%s", v.name, want, stmt)
		}
		if !strings.Contains(stmt, "security_barrier = true") {
			t.Errorf("view %s is not a security barrier, so a reader's own WHERE clause can be "+
				"evaluated below the tenant predicate:\n%s", v.name, stmt)
		}
		if strings.Contains(stmt, "SELECT *") {
			t.Errorf("view %s projects a star; the column list must be frozen so a fresh install "+
				"and an upgraded one build the same view:\n%s", v.name, stmt)
		}
		if len(v.columns) == 0 {
			t.Errorf("view %s declares no columns", v.name)
		}
	}
}

// TestAnalyticsGrantsNeverTouchTheAreaSchema pins the grant boundary in both directions.
//
// With row-level security unavailable (TimescaleDB refuses to combine it with
// compression — see analytics.go), the fact that a reader holds NOTHING on the area
// schema is not a nicety; it is the boundary. A GRANT written here by accident would be
// the whole leak.
func TestAnalyticsGrantsNeverTouchTheAreaSchema(t *testing.T) {
	grants := make([]string, 0)
	for _, group := range analyticsGroupRoles() {
		grants = append(grants, grantStatements(group)...)
	}
	// One USAGE and one reader_tenant() EXECUTE grant per group role, plus exactly one
	// SELECT per view. Counted across ALL groups rather than one, because the views are split
	// between them now: a per-group count would be satisfied by a view that is granted twice
	// or not at all.
	if want := len(analyticsViews) + 2*len(analyticsGroupRoles()); len(grants) != want {
		t.Fatalf("expected one USAGE and one EXECUTE grant per group role plus one grant per view (%d), got %d",
			want, len(grants))
	}
	for _, stmt := range grants {
		if strings.Contains(stmt, AnalyticsAreaSchema) {
			t.Errorf("a grant names the area schema, which the read role must never reach: %s", stmt)
		}
		if !strings.Contains(stmt, "SELECT") && !strings.Contains(stmt, "USAGE") &&
			!strings.HasPrefix(stmt, fmt.Sprintf("GRANT EXECUTE ON FUNCTION %q.reader_tenant() TO ", AnalyticsSchema)) {
			t.Errorf("a grant confers something other than read access: %s", stmt)
		}
	}

	revokes := revokeAreaStatements(AnalyticsReaderRole)
	if len(revokes) == 0 {
		t.Fatal("nothing is revoked, so an over-broad grant on the area schema would survive a boot")
	}
	for _, stmt := range revokes {
		if !strings.Contains(stmt, AnalyticsAreaSchema) {
			t.Errorf("a revoke does not name the area schema: %s", stmt)
		}
	}
}

// TestReaderTenantIsDerivedFromSessionUser pins the identity mechanism.
//
// 🔴 THIS TEST USED TO ASSERT current_user, AND THAT IS WHY IT IS WORTH READING TWICE.
// It passed, it was specific, and it pinned the wrong thing: `SET ROLE` changes
// current_user, and this design hands every reader membership in analytics_reader — so a
// reader could become the group role and read the tenant `reader`. A test that pins the
// mechanism you believe in cannot tell you the belief is wrong. What makes this version
// different is that it also names what must NOT appear.
//
// session_user is the authenticated identity: SET ROLE cannot move it, and
// SET SESSION AUTHORIZATION is refused to a non-superuser.
func TestReaderTenantIsDerivedFromSessionUser(t *testing.T) {
	fn := createReaderTenantFnStmt()
	if !strings.Contains(fn, "session_user") {
		t.Error("reader_tenant() no longer derives the tenant from session_user")
	}
	if strings.Contains(fn, "current_user") {
		t.Error("reader_tenant() reads current_user, which SET ROLE changes — and every reader " +
			"holds membership in the group role, so this is a cross-tenant read")
	}
	if strings.Contains(fn, "current_setting") {
		t.Error("reader_tenant() reads a session setting, which a reader can set to any tenant it likes")
	}
	// EVERY group role's name matches the reader prefix, so without an explicit
	// exclusion analytics_reader resolves to the tenant "reader" and
	// analytics_location_reader to "location_reader" — both legal tenant tokens. The
	// loop is over analyticsGroupRoles rather than a written-out pair, so a third group
	// role added there is checked here without anyone remembering to.
	for _, group := range analyticsGroupRoles() {
		if !strings.Contains(fn, group) {
			t.Errorf("reader_tenant() does not exclude the group role %q, which resolves to the "+
				"tenant %q:\n%s", group, strings.TrimPrefix(group, AnalyticsRolePrefix), fn)
		}
	}
	// The offset must skip exactly the prefix, or a reader named analytics_acme reads a
	// tenant called "_acme" (or "cme") and matches nothing — which fails safe but silently.
	if !strings.Contains(fn, fmt.Sprintf("from %d", len(AnalyticsRolePrefix)+1)) {
		t.Errorf("the substring offset does not skip %q exactly:\n%s", AnalyticsRolePrefix, fn)
	}
}

// TestExpectedViewPredicateMatchesWhatIsWritten keeps the integrity check's expectation
// and the DDL from drifting apart in the direction that is silent.
//
// They are deliberately not the same string — one is what we write, the other is how
// PostgreSQL renders it back — so nothing forces them to agree. If they disagree, the
// check reports a correct surface as damaged and the reconciler rebuilds on every boot.
// The exact rendering is pinned against a real server in the integration suite; this only
// asserts they refer to the same things.
func TestExpectedViewPredicateMatchesWhatIsWritten(t *testing.T) {
	want := expectedViewPredicate()
	for _, frag := range []string{"tenant_id", AnalyticsSchema + ".reader_tenant()"} {
		if !strings.Contains(want, frag) {
			t.Errorf("the expected predicate %q does not mention %q", want, frag)
		}
	}
	if !strings.HasSuffix(want, ";") {
		t.Errorf("the expected predicate must end the definition, or appending to the WHERE "+
			"clause would still match: %q", want)
	}
}

// TestAnalyticsRolePatternEscapesTheUnderscore guards a one-character defect with a
// silent blast radius: an unescaped `_` is LIKE's single-character wildcard, so
// `analytics_%` would also match a role named `analyticsX...`. The reconciler would then
// revoke privileges from roles that have nothing to do with this surface.
func TestAnalyticsRolePatternEscapesTheUnderscore(t *testing.T) {
	got := analyticsRolePattern()
	// Remove the escaped pairs first; anything left is a live wildcard.
	if bare := strings.ReplaceAll(got, "=_", ""); strings.Contains(bare, "_") {
		t.Errorf("the LIKE pattern carries an unescaped underscore wildcard: %q", got)
	}
	if want := "analytics=_%"; got != want {
		t.Errorf("analyticsRolePattern() = %q, want %q", got, want)
	}
}

// TestAnalyticsViewsOnlyNameColumnsTheModelsStillHave is the drift guard.
//
// The frozen projections are deliberately allowed to LAG the live models: a column added
// later is simply not on the read surface until somebody puts it there, which is the
// snapshot rule working as intended. What they must never do is name a column that no
// longer exists — a rename or a drop would make this migration fail on a FRESH install
// while every existing database, whose views were built before the change, stays healthy.
// That is the exact asymmetry the snapshot rule exists to prevent, and the only place it
// can bite a view.
//
// The rollup view is checked against the aggregate's own frozen output columns rather
// than a model, because a continuous aggregate has no Go type.
func TestAnalyticsViewsOnlyNameColumnsTheModelsStillHave(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	models := map[string]interface{}{
		"events":              &Event{},
		"location_events":     &LocationEvent{},
		"measurement_events":  &MeasurementEvent{},
		"alert_events":        &AlertEvent{},
		"event_anchors":       &EventAnchor{},
		"state_change_events": &StateChangeEvent{},
	}
	// The aggregate's columns, frozen alongside the aggregate's own definition in the
	// baseline. Restated rather than imported for the same reason the baseline restates
	// its bucket width: a shared symbol would let one side redefine the other's history.
	rollupColumns := map[string]bool{
		"tenant_id": true, "device_token": true, "event_type": true, "name": true,
		"bucket": true, "sum_value": true, "min_value": true, "max_value": true,
		"count_value": true,
	}

	checked := 0
	for _, v := range analyticsViews {
		if v.source == "measurement_rollups" {
			for _, c := range v.columns {
				if !rollupColumns[c] {
					t.Errorf("the rollup view names %q, which the continuous aggregate does not produce", c)
				}
			}
			checked++
			continue
		}
		m, ok := models[v.source]
		if !ok {
			t.Fatalf("view %s reads %q, which this test has no model for — add it rather than "+
				"leaving the projection unchecked", v.name, v.source)
		}
		if err := db.AutoMigrate(m); err != nil {
			t.Fatalf("automigrate %s: %v", v.source, err)
		}
		cols, err := db.Migrator().ColumnTypes(m)
		if err != nil {
			t.Fatalf("read columns of %s: %v", v.source, err)
		}
		have := map[string]bool{}
		for _, c := range cols {
			have[c.Name()] = true
		}
		for _, c := range v.columns {
			if !have[c] {
				t.Errorf("view %s names column %q, which %s no longer has — a fresh install would "+
					"fail this migration while every existing database looks healthy",
					v.name, c, v.source)
			}
		}
		checked++
	}
	// 🔴 The negative control. "No columns went missing" is also what a loop over an
	// empty slice reports, and the whole file would then be green having compared nothing.
	if checked != len(analyticsViews) || checked == 0 {
		t.Fatalf("checked %d of %d views", checked, len(analyticsViews))
	}
}

// TestAnalyticsMigrationRunsAfterTheLocationFixColumns pins the ordering the view
// bodies depend on.
//
// The location view names accuracy, speed and heading, which an earlier migration
// appends. Registered before it, this migration would fail on a fresh install with an
// error about a column — pointing at the table rather than at the ordering. (It was
// the LAST migration when this test was written, and the test asserted that; a later
// migration appended after it changes nothing the views depend on.)
func TestAnalyticsMigrationRunsAfterTheLocationFixColumns(t *testing.T) {
	position := func(id string) int {
		for i, m := range Migrations {
			if m.ID == id {
				return i
			}
		}
		return -1
	}
	analytics := position(NewAnalyticsSurfaceSchema().ID)
	location := position(NewLocationFixFieldsSchema().ID)
	if analytics < 0 || location < 0 {
		t.Fatalf("both migrations must be in the chain: analytics at %d, location fix at %d", analytics, location)
	}
	if analytics < location {
		t.Errorf("the analytics surface runs at %d, before the location-fix columns it names (%d)",
			analytics, location)
	}
	seen := map[string]bool{}
	for _, m := range Migrations {
		if seen[m.ID] {
			t.Errorf("duplicate migration id %s", m.ID)
		}
		seen[m.ID] = true
	}
}

func newTestAnalyticsMetrics() *AnalyticsMetrics {
	return &AnalyticsMetrics{PlatformCollisions: prometheus.NewCounter(prometheus.CounterOpts{
		Name: "analytics_reconcile_platform_collisions_total",
		Help: "Superuser reader-name collisions skipped during analytics reconciliation.",
	}), NewerSurfaceSkips: prometheus.NewCounter(prometheus.CounterOpts{
		Name: "analytics_reconcile_newer_surface_skips_total",
		Help: "Analytics reconciliations skipped because the database surface generation is newer than this build.",
	})}
}

func TestReconcileAnalyticsSurfaceRequiresMetrics(t *testing.T) {
	for _, metrics := range []*AnalyticsMetrics{nil, {}} {
		if err := ReconcileAnalyticsSurface(context.Background(), nil, metrics); err == nil {
			t.Error("reconciliation accepted missing metrics")
		}
	}
}
