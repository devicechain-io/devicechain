// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// seededLocation is one place seedTenant writes, with how many rows it puts there.
type seededLocation struct {
	label, table, where string
	rows                int64
}

// tenantRowCounts is every seeded location. The row count is carried per location rather
// than assumed to be one, so a location seeded with several rows cannot quietly pass an
// assertion written for a single one.
func tenantRowCounts() []seededLocation {
	return slices.Clone(purgeSeedRows)
}

// Drill exemptions never change what the purge erases. Keep the limits of the
// seeded proof explicit. New tables need a seeded assertion or an individually
// reviewed reason here. Published versions must always be seeded.
const (
	migrationTable             = "Migration bookkeeping has no tenant rows."
	purgeTombstone             = "Erasure tombstone intentionally survives; exercised by the purge fence tests."
	sharedJournal              = "Shared redaction mechanism; the drill asserts user-management and device-management journals separately."
	separateDrillAssertion     = "Seeded and asserted separately by the drill as shared identity/role or transitive join data."
	indirectTable              = "No direct tenant column; catalog classification and its exemption/FK rules remain the coverage gate."
	representedTenantPredicate = "Not seeded in this drill: ordinary tenant-column erasure is represented by devices; catalog classification remains enforced."
)

type purgeCoverageArea struct {
	seeds      []seededLocation
	exemptions map[string]string
}

var purgeCoverageByArea = map[string]purgeCoverageArea{
	"ai-inference":            purgeCoverageAiInference,
	"automation":              purgeCoverageAutomation,
	"command-delivery":        purgeCoverageCommandDelivery,
	"dashboard-management":    purgeCoverageDashboardManagement,
	"device-management":       purgeCoverageDeviceManagement,
	"device-state":            purgeCoverageDeviceState,
	"event-management":        purgeCoverageEventManagement,
	"event-processing":        purgeCoverageEventProcessing,
	"notification-management": purgeCoverageNotificationManagement,
	"outbound-connectors":     purgeCoverageOutboundConnectors,
	"update-management":       purgeCoverageUpdateManagement,
	"user-management":         purgeCoverageUserManagement,
}

var purgeSeedRows, purgeSeedExemptions = joinPurgeCoverage()

func joinPurgeCoverage() ([]seededLocation, map[string]string) {
	known := make(map[string]bool, len(areas))
	for _, area := range areas {
		known[area.name] = true
		if _, ok := purgeCoverageByArea[area.name]; !ok {
			panic(fmt.Sprintf("missing purge coverage for %q", area.name))
		}
	}
	var seeds []seededLocation
	exemptions := make(map[string]string)
	for _, area := range areas {
		fragment := purgeCoverageByArea[area.name]
		if len(fragment.seeds)+len(fragment.exemptions) == 0 {
			panic(fmt.Sprintf("empty purge coverage for %q", area.name))
		}
		for _, seed := range fragment.seeds {
			if !strings.HasPrefix(seed.label, area.name+".") {
				panic(fmt.Sprintf("seeded assertion %q belongs outside area %q", seed.label, area.name))
			}
		}
		seeds = append(seeds, fragment.seeds...)
		for table, reason := range fragment.exemptions {
			if !strings.HasPrefix(table, area.name+".") {
				panic(fmt.Sprintf("purge drill exemption %q belongs outside area %q", table, area.name))
			}
			exemptions[table] = reason
		}
	}
	for area := range purgeCoverageByArea {
		if !known[area] {
			panic(fmt.Sprintf("unknown purge coverage area %q", area))
		}
	}
	return seeds, exemptions
}

// Every area file must be wired into the registry.
func TestPurgeCoverageFiles(t *testing.T) {
	files, err := filepath.Glob("purge_coverage_area_*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	want := make(map[string]bool, len(purgeCoverageByArea))
	for area := range purgeCoverageByArea {
		want["purge_coverage_area_"+strings.ReplaceAll(area, "-", "_")+"_test.go"] = true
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

func checkPurgeSeedCoverage(tables []string, seeds []seededLocation, exemptions map[string]string) error {
	catalog := map[string]bool{}
	for _, name := range tables {
		catalog[name] = true
	}
	covered := map[string]bool{}
	for _, seed := range seeds {
		if !catalog[seed.label] || covered[seed.label] || seed.rows <= 0 || strings.TrimSpace(seed.where) == "" {
			return fmt.Errorf("invalid or stale seeded assertion for %s", seed.label)
		}
		covered[seed.label] = true
	}
	for name, reason := range exemptions {
		if !catalog[name] || covered[name] || strings.TrimSpace(reason) == "" {
			return fmt.Errorf("invalid, stale or overlapping drill exemption for %s", name)
		}
		if strings.HasSuffix(name, "_versions") {
			return fmt.Errorf("published versions must be seeded: %s", name)
		}
		covered[name] = true
	}
	var missing []string
	for name := range catalog {
		if !covered[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	if len(missing) != 0 {
		return fmt.Errorf("tables lack seeded purge assertions or reasoned drill exemptions: %s", strings.Join(missing, ", "))
	}
	return nil
}

func TestPurgeDrillSeedCoverage(t *testing.T) {
	all, err := filepath.Glob("golden/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	// The purge is about TENANT data. A non-tenant area (fleet) has a golden of its own that this
	// drill neither seeds nor sweeps, so it is excluded here by name rather than counted.
	var files []string
	for _, f := range all {
		isFleet := false
		for _, fa := range fleetAreas {
			if strings.TrimSuffix(filepath.Base(f), ".sql") == fa.name {
				isFleet = true
			}
		}
		if !isFleet {
			files = append(files, f)
		}
	}
	if len(all)-len(files) != len(fleetAreas) {
		t.Fatalf("expected a golden for each of the %d non-tenant area(s), got %d", len(fleetAreas), len(all)-len(files))
	}
	if len(files) != len(areas) {
		t.Fatalf("got %d golden schemas for %d areas", len(files), len(areas))
	}
	// pg_dump quotes a schema only when it must: "update-management" is quoted, automation is not.
	tableStart := regexp.MustCompile(`(?m)^CREATE TABLE (?:"([^"]+)"|([a-z_][a-z_0-9]*))\.([a-z_][a-z_0-9]*) \(`)
	var tables []string
	seenSchemas := map[string]bool{}
	for _, file := range files {
		seenSchemas[strings.TrimSuffix(filepath.Base(file), ".sql")] = true
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		matches := tableStart.FindAllStringSubmatch(string(data), -1)
		if len(matches) == 0 || len(matches) != strings.Count(string(data), "CREATE TABLE ") {
			t.Fatalf("unrecognized or empty table catalog: %s", file)
		}
		for _, m := range matches {
			tables = append(tables, m[1]+m[2]+"."+m[3])
		}
	}
	for _, area := range areas {
		if !seenSchemas[area.name] {
			t.Fatalf("missing golden schema %s", area.name)
		}
	}
	if err := checkPurgeSeedCoverage(tables, tenantRowCounts(), purgeSeedExemptions); err != nil {
		t.Fatal(err)
	}
}

func TestPurgeSeedCoverageRefusals(t *testing.T) {
	seed := seededLocation{"area.devices", `"area".devices`, "tenant_id = ?", 1}
	tests := []struct {
		name       string
		tables     []string
		seeds      []seededLocation
		exemptions map[string]string
		want       string
	}{
		{"new table", []string{"area.devices", "area.new"}, []seededLocation{seed}, nil, "area.new"},
		{"removed seed", []string{"area.devices"}, nil, nil, "area.devices"},
		{"empty reason", []string{"area.other"}, nil, map[string]string{"area.other": " "}, "area.other"},
		{"stale exemption", []string{"area.devices"}, []seededLocation{seed}, map[string]string{"area.gone": "removed"}, "area.gone"},
		{"stale seed", nil, []seededLocation{seed}, nil, "area.devices"},
		{"duplicate seed", []string{"area.devices"}, []seededLocation{seed, seed}, nil, "area.devices"},
		{"overlap", []string{"area.devices"}, []seededLocation{seed}, map[string]string{"area.devices": "redundant"}, "area.devices"},
		{"published version", []string{"area.profile_versions"}, nil, map[string]string{"area.profile_versions": "must not excuse history"}, "published versions must be seeded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkPurgeSeedCoverage(tt.tables, tt.seeds, tt.exemptions)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v; want refusal naming %s", err, tt.want)
			}
		})
	}
	if err := checkPurgeSeedCoverage([]string{"area.devices", "area.other"}, []seededLocation{seed}, map[string]string{"area.other": "verified elsewhere"}); err != nil {
		t.Fatal(err)
	}
	seed.rows = 0
	if err := checkPurgeSeedCoverage([]string{"area.devices"}, []seededLocation{seed}, nil); err == nil {
		t.Fatal("zero-row seed must fail")
	}
}

// Listing a row assertion must not count as seeding the integration fixture.
func TestPurgeDrillAssertionsHaveInserts(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "purge_drill_test.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	inserts := map[string]bool{}
	insert := regexp.MustCompile(`^INSERT INTO "([^"]+)"\.([a-z_][a-z_0-9]*)\s`)
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "seedTenant" {
			continue
		}
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) < 3 {
				return true
			}
			name, ok := call.Fun.(*ast.Ident)
			if !ok || name.Name != "mustExec" {
				return true
			}
			literal, ok := call.Args[2].(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			sql, err := strconv.Unquote(literal.Value)
			if err != nil {
				t.Fatal(err)
			}
			if m := insert.FindStringSubmatch(sql); m != nil {
				inserts[m[1]+"."+m[2]] = true
			}
			return true
		})
	}
	for _, seed := range tenantRowCounts() {
		if !inserts[seed.label] {
			t.Errorf("%s has a row assertion but no seedTenant INSERT", seed.label)
		}
	}
}
