// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"database/sql"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"gorm.io/gorm"
)

func entry(schema, name string, class tenantpurge.Class) tenantpurge.Entry {
	return tenantpurge.Entry{
		Table: tenantpurge.Table{Schema: schema, Name: name},
		Class: class,
	}
}

// The state projection can be present before the control observer flushes.
// Use the real exemptions: a hand-written map would miss the stale entry.
func TestTableSweepDeviceProjections(t *testing.T) {
	tables := []tenantpurge.Entry{
		entry("device-management", "control_claim_events", tenantpurge.ClassDirect),
		entry("device-state", "device_states", tenantpurge.ClassDirect),
		entry("device-state", "latest_measurements", tenantpurge.ClassDirect),
	}
	rows := map[string]int64{"device-state.device_states": 1}
	early := reconcileTableCoverage(tables, rows, tableSweepExemptions)
	if len(early.Stale) != 0 || len(early.Uncovered) != 2 {
		t.Errorf("before the reading and control flush: %+v", early)
	}
	rows["device-state.latest_measurements"] = 1
	rows["device-management.control_claim_events"] = 1
	if rep := reconcileTableCoverage(tables, rows, tableSweepExemptions); !rep.ok() || len(rep.Covered) != len(tables) {
		t.Fatalf("settled seed: %+v", rep)
	}
	for name := range rows {
		rows[name] = 0
		rep := reconcileTableCoverage(tables, rows, tableSweepExemptions)
		if rep.ok() || len(rep.Uncovered) != 1 || rep.Uncovered[0].Table != name {
			t.Errorf("missing %s: %+v", name, rep)
		}
		rows[name] = 1
	}
}

func TestTableSweepWaitsForControlFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tables := []tenantpurge.Entry{
			entry("device-management", "control_claim_events", tenantpurge.ClassDirect),
			entry("device-state", "device_states", tenantpurge.ClassDirect),
		}
		start := time.Now()
		rep, err := awaitTableCoverage(t.Context(), func(opts *sql.TxOptions) (tableSweepReport, error) {
			if opts == nil || !opts.ReadOnly || opts.Isolation != sql.LevelRepeatableRead {
				t.Fatalf("expected one read-only snapshot per scan, got %+v", opts)
			}
			rows := map[string]int64{"device-state.device_states": 1}
			if time.Since(start) >= 30*time.Second {
				rows["device-management.control_claim_events"] = 1
			}
			return reconcileTableCoverage(tables, rows, tableSweepExemptions), nil
		})
		if err != nil || !rep.ok() || len(rep.Covered) != 2 || time.Since(start) != 30*time.Second {
			t.Fatalf("after %s: %+v, %v", time.Since(start), rep, err)
		}
	})
}

func TestTableSweepRequiresOneCompleteScan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tables := []tenantpurge.Entry{
			entry("device-management", "control_claim_events", tenantpurge.ClassDirect),
			entry("device-management", "new_table", tenantpurge.ClassDirect),
			entry("device-state", "latest_locations", tenantpurge.ClassDirect),
		}
		start := time.Now()
		rep, err := awaitTableCoverage(t.Context(), func(*sql.TxOptions) (tableSweepReport, error) {
			rows := map[string]int64{"device-management.new_table": 1}
			if time.Since(start) >= 30*time.Second {
				rows = map[string]int64{"device-management.control_claim_events": 1, "device-state.latest_locations": 1}
			}
			return reconcileTableCoverage(tables, rows, tableSweepExemptions), nil
		})
		if err != nil || rep.ok() || time.Since(start) != 3*time.Minute ||
			len(rep.Uncovered) != 1 || rep.Uncovered[0].Table != "device-management.new_table" ||
			len(rep.Stale) != 1 || rep.Stale[0].Table != "device-state.latest_locations" {
			t.Fatalf("after %s: %+v, %v", time.Since(start), rep, err)
		}
	})
}

func TestTableSweepStopsOnScanErrorOrCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	missing := tableSweepReport{Uncovered: []tableCoverage{{Table: "device-management.new_table"}}}
	scanErr := errors.New("count failed")
	_, err := awaitTableCoverage(ctx, func(*sql.TxOptions) (tableSweepReport, error) {
		cancel()
		return missing, scanErr
	})
	if !errors.Is(err, scanErr) {
		t.Fatalf("scan failure lost: %v", err)
	}
	_, err = awaitTableCoverage(ctx, func(*sql.TxOptions) (tableSweepReport, error) { return missing, nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

// The four buckets have to be disjoint AND exhaustive, because the report states a
// total and a reader is entitled to add the four numbers up and get it. A table
// counted twice, or dropped, makes every subsequent claim arithmetic nobody checked.
func TestReconcileSortsEveryTableIntoExactlyOneBucket(t *testing.T) {
	actionable := []tenantpurge.Entry{
		entry("device-management", "devices", tenantpurge.ClassDirect),
		entry("device-management", "device_relationships", tenantpurge.ClassTransitive),
		entry("device-state", "device_states", tenantpurge.ClassDirect),
		entry("event-management", "events", tenantpurge.ClassDirect),
	}
	rows := map[string]int64{
		"device-management.devices": 3,
		"event-management.events":   17,
	}
	exempt := map[string]string{
		"device-state.device_states": "the load harness owns the device plane",
		"event-management.events":    "this reason is now false",
	}

	rep := reconcileTableCoverage(actionable, rows, exempt)

	if rep.Total != 4 {
		t.Fatalf("Total = %d, want 4", rep.Total)
	}
	sum := len(rep.Covered) + len(rep.Uncovered) + len(rep.Exempt) + len(rep.Stale)
	if sum != rep.Total {
		t.Fatalf("buckets hold %d tables, Total says %d — they are not exhaustive and disjoint",
			sum, rep.Total)
	}

	seen := map[string]int{}
	for _, b := range [][]tableCoverage{rep.Covered, rep.Uncovered, rep.Exempt, rep.Stale} {
		for _, tc := range b {
			seen[tc.Table]++
		}
	}
	for _, e := range actionable {
		if n := seen[e.Table.String()]; n != 1 {
			t.Errorf("%s appears in %d buckets, want exactly 1", e.Table, n)
		}
	}
}

// The finding. A tenant-scoped table with no rows and no exemption is the thing this
// whole subcommand exists to report.
func TestReconcileFindsAnUncoveredTable(t *testing.T) {
	rep := reconcileTableCoverage(
		[]tenantpurge.Entry{entry("device-management", "facet_keys", tenantpurge.ClassDirect)},
		map[string]int64{},
		map[string]string{},
	)
	if len(rep.Uncovered) != 1 || rep.Uncovered[0].Table != "device-management.facet_keys" {
		t.Fatalf("an empty, unexempted table was not reported: %+v", rep)
	}
	if rep.ok() {
		t.Error("the report says ok() with an uncovered table in it")
	}
	if rep.Uncovered[0].Class != "direct" {
		t.Errorf("class = %q; the finding must carry it, so a reader can tell a table the "+
			"seed could write from one reached only through a join", rep.Uncovered[0].Class)
	}
}

// THE COUNTERWEIGHT for the case above. Without this, a reconciler that reported every
// table as uncovered would pass the finding test perfectly, and an exemption would buy
// nothing.
func TestReconcileAcceptsAnExemptedEmptyTable(t *testing.T) {
	rep := reconcileTableCoverage(
		[]tenantpurge.Entry{entry("device-state", "latest_measurements", tenantpurge.ClassDirect)},
		map[string]int64{},
		map[string]string{"device-state.latest_measurements": "the load harness owns the device plane"},
	)
	if len(rep.Uncovered) != 0 {
		t.Fatalf("an exempted table was still reported as a finding: %+v", rep.Uncovered)
	}
	if len(rep.Exempt) != 1 {
		t.Fatalf("Exempt = %v, want the one exempted table", rep.Exempt)
	}
	if rep.Exempt[0].Reason == "" {
		t.Error("the exemption's reason was dropped; the report would name a table nobody can judge")
	}
	if !rep.ok() {
		t.Error("a fully exempted instance did not report ok()")
	}
}

// THE OTHER COUNTERWEIGHT, and the one that makes exemptions safe to grant at all. An
// exemption states that a table SHOULD be empty. Once it is not, that statement is
// false and nobody is watching it — so it has to fail, in the opposite direction from
// a missing exemption.
func TestReconcileRejectsAStaleExemption(t *testing.T) {
	rep := reconcileTableCoverage(
		[]tenantpurge.Entry{entry("device-management", "geo_fences", tenantpurge.ClassDirect)},
		map[string]int64{"device-management.geo_fences": 2},
		map[string]string{"device-management.geo_fences": "the baseline cannot express geofences"},
	)
	if len(rep.Stale) != 1 {
		t.Fatalf("an exemption on a table with rows was not reported stale: %+v", rep)
	}
	if len(rep.Covered) != 0 {
		t.Error("a stale exemption was ALSO counted as covered; it must be one bucket, not two")
	}
	if rep.ok() {
		t.Error("the report says ok() with a stale exemption in it")
	}
	if rep.Stale[0].Rows != 2 {
		t.Errorf("Rows = %d, want 2 — the count is what shows the exemption is false", rep.Stale[0].Rows)
	}
}

// A covered table on its own must not be enough. This is the vacuity guard for ok():
// an implementation that returned true whenever anything was covered would satisfy
// every other test here.
func TestReportIsNotOKMerelyBecauseSomethingIsCovered(t *testing.T) {
	rep := reconcileTableCoverage(
		[]tenantpurge.Entry{
			entry("device-management", "devices", tenantpurge.ClassDirect),
			entry("device-management", "facet_keys", tenantpurge.ClassDirect),
		},
		map[string]int64{"device-management.devices": 1},
		map[string]string{},
	)
	if rep.ok() {
		t.Fatal("one covered table made the whole report ok() while another was uncovered")
	}
}

// The message is the deliverable. A finding that names the table but not what to do
// about it gets read as "the drill is broken" rather than "the seed is narrower than
// it claims", and the two lead to opposite work.
func TestTableSweepFailureNamesTheTableAndBothWaysOut(t *testing.T) {
	rep := reconcileTableCoverage(
		[]tenantpurge.Entry{entry("device-management", "facet_keys", tenantpurge.ClassDirect)},
		map[string]int64{},
		map[string]string{},
	)
	msg := tableSweepFailure(rep)
	for _, want := range []string{"device-management.facet_keys", "entities.go", "tableSweepExemptions"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the failure message never mentions %q:\n%s", want, msg)
		}
	}
}

func TestTableSweepFailureNamesAStaleExemptionAndItsReason(t *testing.T) {
	rep := reconcileTableCoverage(
		[]tenantpurge.Entry{entry("device-management", "geo_fences", tenantpurge.ClassDirect)},
		map[string]int64{"device-management.geo_fences": 2},
		map[string]string{"device-management.geo_fences": "the baseline cannot express geofences"},
	)
	msg := tableSweepFailure(rep)
	for _, want := range []string{"device-management.geo_fences", "the baseline cannot express geofences"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the failure message never mentions %q:\n%s", want, msg)
		}
	}
	// The reason has to be quoted back, not just the table: an exemption is deleted by
	// a person who has to judge whether it was ever right, and the reason is the only
	// thing that lets them.
	if strings.Contains(msg, "hold no row for the seeded tenant") {
		t.Error("a stale-exemption-only report also printed the uncovered-table prose")
	}
}

// Every exemption must carry a reason that says something. The empty-map case passes
// vacuously today, which is correct and temporary — the table is populated from a live
// measurement, and this is the gate that stops it being populated with shrugs.
func TestEveryExemptionExplainsItself(t *testing.T) {
	for table, reason := range tableSweepExemptions {
		if len(strings.TrimSpace(reason)) < 20 {
			t.Errorf("%s: reason %q is too short to be reviewable", table, reason)
		}
		if !strings.Contains(table, ".") {
			t.Errorf("%q is not schema-qualified; two areas may hold a table of the same name", table)
		}
		low := strings.ToLower(reason)
		for _, shrug := range []string{"the seed does not write", "not seeded", "no seed"} {
			if strings.Contains(low, shrug) {
				t.Errorf("%s: %q restates the finding rather than justifying it. "+
					"Why is it CORRECT for this table to be empty?", table, reason)
			}
		}
	}
}

// A password on argv is readable by any local process through /proc and survives in
// whatever log captured the command. The tool refuses one rather than redacting it,
// because redaction would address neither of those while looking like it had.
func TestDSNWithAPasswordIsRefused(t *testing.T) {
	refused := []string{
		"postgres://dcapp:hunter2@127.0.0.1:5432/upgrig?sslmode=disable",
		"postgresql://dcapp:hunter2@127.0.0.1:5432/upgrig",
		"host=127.0.0.1 user=dcapp password=hunter2 dbname=upgrig",
	}
	for _, dsn := range refused {
		err := checkDSNCarriesNoPassword(dsn)
		if err == nil {
			t.Errorf("a DSN carrying a password was accepted: %q", dsn)
			continue
		}
		if !strings.Contains(err.Error(), "PGPASSWORD") {
			t.Errorf("the refusal does not say what to do instead: %v", err)
		}
		if codeOf(err) != exitSetup {
			t.Errorf("a bad flag exited %d; it is not a verdict about the data", codeOf(err))
		}
		// The refusal must not quote the thing it is refusing to let be quoted.
		if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the refusal printed the password it was rejecting: %v", err)
		}
	}
}

// THE COUNTERWEIGHT. A check that refused every DSN would satisfy the test above and
// make the subcommand unusable — including the `user=` form, whose substring 'password'
// does not appear but whose shape is closest to the one being rejected.
func TestDSNWithoutAPasswordIsAccepted(t *testing.T) {
	accepted := []string{
		"postgres://dcapp@127.0.0.1:5432/upgrig?sslmode=disable",
		"postgresql://dcapp@db:5432/upgrig",
		"host=127.0.0.1 user=dcapp dbname=upgrig sslmode=disable",
		"postgres://127.0.0.1:5432/upgrig",
	}
	for _, dsn := range accepted {
		if err := checkDSNCarriesNoPassword(dsn); err != nil {
			t.Errorf("a password-free DSN was refused: %q -> %v", dsn, err)
		}
	}
}

// ai-inference's secret store can only ever hold instance-scoped rows, so the
// exemption has to accept the table empty for a tenant and refuse it the moment a
// tenant owns a row. Both directions are asserted against the REAL exemption entry,
// not a stand-in: deleting or rewording the entry must turn this red.
func TestAiInferenceSecretsExemptionBothDirections(t *testing.T) {
	assertTableExemptionBothDirections(t, "ai-inference", "secrets")
}

// device-management's secret store holds only the instance evidence-signing key
// and its registry, so its exemption must hold the same two ways.
func TestDeviceManagementSecretsExemptionBothDirections(t *testing.T) {
	assertTableExemptionBothDirections(t, "device-management", "secrets")
}

// The purge drill seeds the building tables even when the upgrade probe
// leaves Preview off. Check its inventory against the real sweep in both directions.
func TestBuildingsPreviewOffTableExemptions(t *testing.T) {
	seeds, err := os.ReadFile(filepath.Join("..", "migrationdiff", "purge_coverage_area_device_management_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, line := range strings.Split(string(seeds), "\n") {
		name, _, ok := strings.Cut(strings.TrimSpace(line), `",`)
		if !ok || !strings.HasPrefix(name, `{"device-management.`) {
			continue
		}
		table := strings.TrimPrefix(name, `{"device-management.`)
		if strings.HasPrefix(table, "building") || table == "placements" || table == "room_fences" {
			assertTableExemptionBothDirections(t, "device-management", table)
			found++
		}
	}
	if found < 7 {
		t.Fatalf("found only %d building tables in the purge drill", found)
	}
}

// The probe never opts in or publishes a draft. Retire each exemption as
// soon as the probe starts writing the corresponding table.
func TestIntentReviewTableExemptions(t *testing.T) {
	for _, name := range []string{"intent_actuation_policies", "intent_promotions",
		"outcome_runtime", "outcome_versions", "outcome_decisions", "outcome_approvals"} {
		assertTableExemptionBothDirections(t, "automation", name)
	}
}

func assertTableExemptionBothDirections(t *testing.T, area, name string) {
	t.Helper()
	table := area + "." + name
	reason, ok := tableSweepExemptions[table]
	if !ok {
		t.Fatalf("%s has no exemption for the current seed", table)
	}
	actionable := []tenantpurge.Entry{entry(area, name, tenantpurge.ClassDirect)}
	exempt := map[string]string{table: reason}

	empty := reconcileTableCoverage(actionable, map[string]int64{}, exempt)
	if len(empty.Exempt) != 1 || len(empty.Uncovered) != 0 || len(empty.Stale) != 0 || !empty.ok() {
		t.Errorf("an empty %s for the tenant must be exempt and ok: %+v", table, empty)
	}
	owned := reconcileTableCoverage(actionable, map[string]int64{table: 1}, exempt)
	if len(owned.Stale) != 1 || len(owned.Covered) != 0 || owned.ok() {
		t.Errorf("a tenant-owned %s row must make the exemption stale: %+v", table, owned)
	}
}

// The exemption's premise is that ai-inference never builds a tenant-scoped
// SecretRef. The stale rule only fires once a row exists in the seeded tenant, which
// a drill may never produce, so this pins the premise at the source: every SecretRef
// literal in the service is keyed and instance-scoped, nothing names another Scope
// constant (under any import alias), nothing aliases SecretRef, and nothing assigns a
// Scope after the fact. Residual: a ref built by a helper in ANOTHER package is not
// followed; the service builds none today and a reviewer must keep it that way.
func TestAiInferenceBuildsOnlyInstanceScopedSecretRefs(t *testing.T) {
	assertOnlyInstanceScopedSecretRefs(t, "ai-inference", "")
}

// The same premise for device-management.secrets: the evidence keyring builds its
// registry and seed refs at instance scope. The only tenant-scoped ref is the key of a device
// log or crash file, built in one place and only while a diagnostics Preview is on.
func TestDeviceManagementBuildsOnlyInstanceScopedSecretRefs(t *testing.T) {
	assertOnlyInstanceScopedSecretRefs(t, "device-management", "model/diagnostic_quota.go")
}

// tenantRef names the one file that may build one tenant-scoped ref, or is empty.
func assertOnlyInstanceScopedSecretRefs(t *testing.T, area, tenantRef string) {
	t.Helper()
	root := filepath.Join("..", "..", "services", area)
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("cannot find %s to check the exemption's premise: %v", area, err)
	}
	fset := token.NewFileSet()
	literals, tenantRefs := 0, 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			return perr
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return rerr
		}
		allowed := tenantRef != "" && filepath.ToSlash(rel) == tenantRef
		// The local name of secrets package in this file, whatever it is imported as.
		local := ""
		for _, imp := range file.Imports {
			if strings.HasSuffix(strings.Trim(imp.Path.Value, `"`), "/secrets") {
				local = "secrets"
				if imp.Name != nil {
					local = imp.Name.Name
				}
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.TypeSpec:
				// An alias or defined type over SecretRef would hide literals from this scan.
				if isSecretRefType(x.Type) {
					t.Errorf("%s: type %s redefines SecretRef; the %s.secrets guard cannot follow it", fset.Position(x.Pos()), x.Name.Name, area)
				}
			case *ast.CompositeLit:
				if !isSecretRefType(x.Type) {
					return true
				}
				literals++
				if allowed && hasScope(x, "ScopeTenant") {
					tenantRefs++
				} else if !hasScope(x, "ScopeInstance") {
					t.Errorf("%s: SecretRef literal is not keyed Scope: secrets.ScopeInstance", fset.Position(x.Pos()))
				}
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok && local != "" && id.Name == local &&
					strings.HasPrefix(x.Sel.Name, "Scope") && x.Sel.Name != "ScopeInstance" &&
					!(allowed && x.Sel.Name == "ScopeTenant") {
					t.Errorf("%s: %s — the %s.secrets exemption assumes instance scope only",
						fset.Position(x.Pos()), "secrets."+x.Sel.Name, area)
				}
			case *ast.AssignStmt:
				// Only where the secrets package is in reach: device-management has other
				// types with a Scope field (control holds), which are not secret refs.
				if local == "" {
					return true
				}
				for _, lhs := range x.Lhs {
					if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "Scope" {
						t.Errorf("%s: a Scope is assigned after construction", fset.Position(x.Pos()))
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := len(strings.Fields(tenantRef)); tenantRefs != want {
		t.Errorf("%s builds %d tenant-scoped SecretRef literals in %q, want %d", area, tenantRefs, tenantRef, want)
	}
	// Vacuity guard: the scan must have seen the area's own SecretRef literals.
	if literals == 0 {
		t.Fatalf("no SecretRef literal found in %s; the scan is not looking at what it claims to", area)
	}
}

func isSecretRefType(e ast.Expr) bool {
	switch t := e.(type) {
	case *ast.SelectorExpr:
		return t.Sel.Name == "SecretRef"
	case *ast.Ident:
		return t.Name == "SecretRef"
	}
	return false
}

func hasScope(lit *ast.CompositeLit, scope string) bool {
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			return false // an unkeyed literal hides which field is the scope
		}
		if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Scope" {
			sel, ok := kv.Value.(*ast.SelectorExpr)
			return ok && sel.Sel.Name == scope
		}
	}
	return false
}

// The usage-inventory exemption must be exact in both directions: it holds while no sealed
// day covers the tenant's devices and is lifted once one does. The condition is injected,
// the real entry's reason and the real effective-map logic are used.
func TestUsageInventoryExemptionIsConditional(t *testing.T) {
	testUsageExemptionIsConditional(t, "device-management", "tenant_usage_inventory")
}

// The accepted-command totals follow the same rule: exempt until a sealed day covers a
// command the tenant admitted, then they must hold a row.
func TestUsageCommandsExemptionIsConditional(t *testing.T) {
	testUsageExemptionIsConditional(t, "command-delivery", "tenant_usage_commands")
	testUsageExemptionIsConditional(t, "command-delivery", "tenant_usage_command_stripes")
}

func testUsageExemptionIsConditional(t *testing.T, area, table string) {
	t.Helper()
	real := area + "." + table
	if _, ok := tableSweepExemptUnless[real]; !ok {
		t.Fatalf("%s has no exemption condition", real)
	}
	reason := tableSweepExemptions[real]
	if reason == "" {
		t.Fatalf("%s has no exemption reason", real)
	}
	actionable := []tenantpurge.Entry{entry(area, table, tenantpurge.ClassDirect)}
	run := func(expected bool, n int64) tableSweepReport {
		cond := map[string]func(context.Context, *gorm.DB, string) (bool, string, error){
			real: func(context.Context, *gorm.DB, string) (bool, string, error) {
				return expected, "sealed day 2026-01-01 covers the tenant", nil
			},
		}
		eff, lifted, err := effectiveExemptions(context.Background(), nil, "t",
			map[string]bool{real: true}, map[string]string{real: reason}, cond)
		if err != nil {
			t.Fatal(err)
		}
		rep := reconcileTableCoverage(actionable, map[string]int64{real: n}, eff)
		if expected && len(lifted) != 1 || !expected && len(lifted) != 0 {
			t.Errorf("lifted = %v for expected=%v", lifted, expected)
		}
		return rep
	}
	// No covering seal: exempt when empty, STALE with rows.
	if r := run(false, 0); len(r.Exempt) != 1 || !r.ok() {
		t.Errorf("no seal, 0 rows must be exempt and ok: %+v", r)
	}
	if r := run(false, 3); len(r.Stale) != 1 || r.ok() {
		t.Errorf("no seal, rows must be STALE: %+v", r)
	}
	// A sealed day covers the devices: rows are Covered, none is UNCOVERED.
	if r := run(true, 3); len(r.Covered) != 1 || !r.ok() {
		t.Errorf("seal, rows must be covered: %+v", r)
	}
	if r := run(true, 0); len(r.Uncovered) != 1 || r.ok() {
		t.Errorf("seal, 0 rows must be UNCOVERED: %+v", r)
	}
}

// A condition that cannot be evaluated fails the sweep rather than defaulting to exempt.
func TestExemptionConditionErrorFailsTheSweep(t *testing.T) {
	const real = "device-management.tenant_usage_inventory"
	cond := map[string]func(context.Context, *gorm.DB, string) (bool, string, error){
		real: func(context.Context, *gorm.DB, string) (bool, string, error) {
			return false, "", errors.New("boom")
		},
	}
	_, _, err := effectiveExemptions(context.Background(), nil, "t",
		map[string]bool{real: true}, map[string]string{real: "x"}, cond)
	if err == nil {
		t.Fatal("a failing condition must fail the sweep")
	}
}

// The condition's SQL, exercised on SQLite stand-ins is not possible (AT TIME ZONE), so
// the comparison direction is pinned here on the query text.
func TestUsageInventoryConditionComparesCutoffToEarliestLiveDevice(t *testing.T) {
	src, err := os.ReadFile("tablesweep.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "AT TIME ZONE 'UTC' > (") {
		t.Error("the cutoff (day + 1) must be compared as greater than the earliest live device's created_at")
	}
}

func TestCommandUsageWindow(t *testing.T) {
	mon := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	tue := mon.AddDate(0, 0, 1)
	for _, tc := range []struct {
		name            string
		window          commandUsageWindow
		totals, stripes bool
	}{
		{"before seal", commandUsageWindow{LastAdmission: &mon}, false, true},
		{"sealed boundary requires a total even if missing", commandUsageWindow{SealedThrough: &mon, FirstAdmission: &mon, LastAdmission: &mon}, true, false},
		{"new day requires stripes too", commandUsageWindow{SealedThrough: &mon, FirstAdmission: &mon, FirstTotal: &mon, LastAdmission: &tue}, true, true},
		// created_at precedes the trigger's own clock, so Monday's stamp can be Tuesday's count.
		{"midnight crossing with a later admission", commandUsageWindow{SealedThrough: &mon, FirstAdmission: &mon, LastAdmission: &tue, LastStripe: &tue}, false, true},
		{"later admission without any stripe needs the total", commandUsageWindow{SealedThrough: &mon, FirstAdmission: &mon, LastAdmission: &tue}, true, true},
		{"missing during drain", commandUsageWindow{DrainedThrough: &mon, FirstAdmission: &mon, LastAdmission: &mon}, false, true},
		{"insert crossed midnight", commandUsageWindow{SealedThrough: &mon, FirstAdmission: &mon, LastAdmission: &mon, LastStripe: &tue}, false, true},
		{"partly folded", commandUsageWindow{DrainedThrough: &mon, FirstTotal: &mon, LastStripe: &mon}, true, true},
		{"folded before publication", commandUsageWindow{DrainedThrough: &mon, FirstTotal: &mon, LastAdmission: &mon}, true, false},
		{"stale sealed stripe", commandUsageWindow{SealedThrough: &tue, FirstAdmission: &mon, LastStripe: &mon}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			totals, stripes := tc.window.expected()
			if totals != tc.totals || stripes != tc.stripes {
				t.Fatalf("totals=%v stripes=%v, want %v and %v", totals, stripes, tc.totals, tc.stripes)
			}
		})
	}
}

// Every area file must be wired into the registry.
func TestTableSweepExemptionFiles(t *testing.T) {
	files, err := filepath.Glob("tablesweep_area_*.go")
	if err != nil {
		t.Fatal(err)
	}
	want := make(map[string]bool, len(tableSweepExemptionsByArea))
	for area := range tableSweepExemptionsByArea {
		want["tablesweep_area_"+strings.ReplaceAll(area, "-", "_")+".go"] = true
	}
	for _, file := range files {
		if !want[file] {
			t.Errorf("unknown or duplicate registry file %s", file)
		}
		delete(want, file)
	}
	for file := range want {
		t.Errorf("missing registry file %s", file)
	}
}
