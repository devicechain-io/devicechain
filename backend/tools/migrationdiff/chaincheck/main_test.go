// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	oldCommit = "1111111111111111111111111111111111111111"
	cutover   = "2222222222222222222222222222222222222222"
	landing   = "3333333333333333333333333333333333333333"
)

var markerRow = "100644 blob 1234567890\t" + marker + "\x00"

func TestCutoverComparesLegacyToTheActualBase(t *testing.T) {
	git := func(args ...string) (string, error) {
		if args[3] == oldCommit {
			return "", nil
		}
		return markerRow, nil
	}
	before := map[string]areaIDs{"area": {chain: []string{"30", "10"}}, "other": {chain: []string{"40"}}}
	after := map[string]areaIDs{"area": {chain: []string{"30", "10"}, legacy: []string{"30", "10"}},
		"other": {chain: []string{"40"}, legacy: []string{"40"}}}
	read := func(sha string, registered bool) (map[string]areaIDs, error) {
		if sha == oldCommit && !registered {
			return before, nil
		}
		if sha == cutover && registered {
			return after, nil
		}
		return nil, fmt.Errorf("unexpected listing request %s registered=%t", sha, registered)
	}
	commits := []string{oldCommit, cutover}
	if got, _, err := checkLandings(git, read, commits); err != nil || len(got) != 0 {
		t.Fatalf("faithful cutover: %v, %v", got, err)
	}
	delete(after, "other")
	after["area"] = areaIDs{chain: []string{"30"}, legacy: []string{"30"}}
	got, _, err := checkLandings(git, read, commits)
	if err != nil || len(got) != 3 || !strings.Contains(strings.Join(got, "\n"), "area other") {
		t.Fatalf("cutover omitted an ID and an area: %v, %v", got, err)
	}
}

func TestMarkerGitErrorsAreNotMissingPaths(t *testing.T) {
	broken := errors.New("corrupt tree")
	git := func(...string) (string, error) { return "", broken }
	read := func(string, bool) (map[string]areaIDs, error) {
		return nil, errors.New("should never read the listing")
	}
	if _, _, err := checkLandings(git, read, []string{oldCommit, cutover}); !errors.Is(err, broken) {
		t.Fatalf("git error lost: %v", err)
	}
}

func TestRegistryCannotDisappearAfterCutover(t *testing.T) {
	git := func(args ...string) (string, error) {
		if args[3] == cutover {
			return markerRow, nil
		}
		return "", nil
	}
	read := func(_ string, registered bool) (map[string]areaIDs, error) {
		a := areaIDs{chain: []string{"10"}}
		if registered {
			a.legacy = []string{"10"}
		}
		return map[string]areaIDs{"area": a}, nil
	}
	_, _, err := checkLandings(git, read, []string{oldCommit, cutover, landing})
	if err == nil || !strings.Contains(err.Error(), "registry marker disappeared") {
		t.Fatalf("missing marker: %v", err)
	}
}

func TestTailCannotBeInsertedBeforeLandedTail(t *testing.T) {
	legacy := []string{"30", "10"}
	before := map[string]areaIDs{"area": {chain: []string{"30", "10", "50"}, legacy: legacy}}
	for _, chain := range [][]string{{"30", "10", "40", "50"}, {"30", "10", "50", "40"}} {
		after := map[string]areaIDs{"area": {chain: chain, legacy: legacy}}
		if got := compare(before, after, true, true, "test"); len(got) != 1 || !strings.Contains(got[0], "50") {
			t.Errorf("accepted tail ID 40 below landed 50: %v", got)
		}
	}
	after := map[string]areaIDs{"area": {chain: []string{"30", "10", "50", "60"}, legacy: legacy}}
	if got := compare(before, after, true, true, "test"); len(got) != 0 {
		t.Errorf("refused an append: %v", got)
	}
}

func TestRegisteredTailAllocationUsesTheIntroducingCommitTime(t *testing.T) {
	const legacyID = "20240102000000"
	const onLimit = "20250101000000"
	const beyondLimit = "20250101000001"
	for _, tc := range []struct {
		id   string
		want bool
	}{
		{onLimit, true},
		{beyondLimit, false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			var timed []string
			git := func(args ...string) (string, error) {
				if args[0] == "show" {
					timed = append(timed, args[len(args)-1])
					return "1704067200\n", nil // 2024-01-01T00:00:00Z
				}
				return markerRow, nil
			}
			read := func(sha string, _ bool) (map[string]areaIDs, error) {
				legacy := []string{legacyID}
				a := areaIDs{chain: legacy, legacy: legacy}
				if sha != oldCommit {
					a.chain = []string{legacyID, tc.id}
				}
				return map[string]areaIDs{"area": a}, nil
			}
			problems, _, err := checkLandings(git, read, []string{oldCommit, cutover, landing})
			if err != nil || !slices.Equal(timed, []string{cutover}) || (len(problems) == 0) != tc.want {
				t.Fatalf("allocation of %s: timestamp reads %v, problems %v, error %v", tc.id, timed, problems, err)
			}
			if !tc.want && (len(problems) != 1 || !strings.Contains(problems[0], tc.id) ||
				!strings.Contains(problems[0], onLimit)) {
				t.Fatalf("expected the ID and allocation limit in the refusal: %v", problems)
			}
		})
	}
}

func TestCoordinatedLegacyEditIsComparedWithRegisteredPredecessor(t *testing.T) {
	old := areaIDs{chain: []string{"30", "10"}, legacy: []string{"30", "10"}}
	next := areaIDs{chain: []string{"30", "10", "40"}, legacy: []string{"30", "10", "40"}}
	got := compare(map[string]areaIDs{"area": old}, map[string]areaIDs{"area": next}, true, true, "test")
	if len(got) != 1 || !strings.Contains(got[0], "frozen legacy prefix changed") {
		t.Fatalf("accepted an append to both the chain and its frozen legacy prefix: %v", got)
	}
}

func TestServiceWiringRequiresAProductionEntrypoint(t *testing.T) {
	tree := t.TempDir()
	areas := []areaSource{{name: "area", path: "example.invalid/area"}}
	entry := "backend/services/area/main.go"
	const valid = `package main
import a "example.invalid/area"
func main() { _ = struct{ Migrations []int }{Migrations: a.Migrations} }
`
	writeFixture(t, tree, "backend/services/area/cmd/main.go", valid)
	if err := checkServiceWiring(tree, areas); err == nil || !strings.Contains(err.Error(), "main.go") {
		t.Fatalf("a relocated service must fail without a wiring witness: %v", err)
	}
	writeFixture(t, tree, entry, valid)
	if err := checkServiceWiring(tree, areas); err != nil {
		t.Fatalf("valid service wiring: %v", err)
	}
	writeFixture(t, tree, entry, strings.Replace(valid, "a.Migrations}", "a.Migrations[:1]}", 1))
	if err := checkServiceWiring(tree, areas); err == nil || !strings.Contains(err.Error(), "production migration wiring") {
		t.Fatalf("accepted a shortened service chain: %v", err)
	}
	writeFixture(t, tree, entry, "//go:build custom\n\n"+valid)
	if err := checkServiceWiring(tree, areas); err == nil || !strings.Contains(err.Error(), "unconditional") {
		t.Fatalf("accepted a build-tagged wiring witness: %v", err)
	}
}

func TestOnlyTheFleetSchemaCanLackAServiceEntrypoint(t *testing.T) {
	tree := t.TempDir()
	fleet := areaSource{name: "fleet", path: "github.com/devicechain-io/dc-fleet/schema"}
	if err := checkServiceWiring(tree, []areaSource{fleet}); err != nil {
		t.Fatalf("Fleet has no service executable: %v", err)
	}
	for _, a := range []areaSource{
		{name: "fleet", path: "example.invalid/fleet/schema"},
		{name: "area", path: fleet.path},
	} {
		if err := checkServiceWiring(tree, []areaSource{a}); err == nil {
			t.Errorf("accepted a missing wiring witness for %+v", a)
		}
	}
	writeFixture(t, tree, "backend/services/fleet/main.go", "package main\nfunc main() {}\n")
	if err := checkServiceWiring(tree, []areaSource{fleet}); err == nil {
		t.Fatal("accepted unwired Fleet service code")
	}
}

func TestProbeRejectsDifferentMigrationObjectsWithSameIDs(t *testing.T) {
	t.Setenv("GOWORK", "off")
	tree := t.TempDir()
	writeFixture(t, tree, "go.mod", "module example.invalid/fixture\ngo 1.21.0\n")
	const schema = `package area
type migration struct { ID string }
type chain struct{}
var MigrationChain chain
var assembled = []*migration{{ID: "20240101000000"}}
func (chain) Area() string { return "area" }
func (chain) Legacy() []*migration { return assembled }
func (chain) Assemble() ([]*migration, error) { return assembled, nil }
var Migrations = append([]*migration(nil), assembled...)
`
	areas := []areaSource{{name: "area", path: "example.invalid/fixture/area"}}
	writeFixture(t, tree, "main.go", string(probeSource(areas, true)))
	writeFixture(t, tree, "area/area.go", schema)
	if _, err := command(tree, "go", "run", "-buildvcs=false", "."); err != nil {
		t.Fatalf("separate slices of the same migrations: %v", err)
	}
	writeFixture(t, tree, "area/area.go", strings.Replace(schema,
		"append([]*migration(nil), assembled...)", `[]*migration{{ID: "20240101000000"}}`, 1))
	if _, err := command(tree, "go", "run", "-buildvcs=false", "."); err == nil ||
		!strings.Contains(err.Error(), "Migrations differs from assembly") {
		t.Fatalf("accepted different objects sharing the same migration IDs: %v", err)
	}
}

func writeFixture(t *testing.T, root, name, code string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestListingExplicitlyRepresentsEmptyLegacy(t *testing.T) {
	sources := []areaSource{{name: "area", path: "example.invalid/area"}}
	chainRow := "chain\tarea\t20240102000000\n"
	listing, err := parseListing(chainRow+"legacy\tarea\t\n", sources, true)
	if err != nil || listing["area"].legacy == nil || len(listing["area"].legacy) != 0 ||
		!slices.Equal(listing["area"].chain, []string{"20240102000000"}) {
		t.Fatalf("explicit empty prefix: %v, %v", listing, err)
	}
	for _, bad := range []string{"", chainRow, chainRow + "legacy\tarea\t\nlegacy\tarea\t20240102000000\n", chainRow + "legacy\tother\t\n"} {
		if got, err := parseListing(bad, sources, true); err == nil {
			t.Errorf("accepted invalid listing %q: %v", bad, got)
		}
	}
}

func TestRegistrationOnlyInUnconditionalOwningPackageVariables(t *testing.T) {
	for _, tc := range []struct {
		name, path, code, owner string
		ok                      bool
	}{
		{"initializer", "migration.go", "package schema\nvar _ = MigrationChain.Register(NewMigration())", "schema", true},
		{"same package test", "migration_test.go", "package schema\nvar _ = MigrationChain.Register(NewMigration())", "schema", false},
		{"build tag", "migration.go", "//go:build custom\n\npackage schema\nvar _ = MigrationChain.Register(NewMigration())", "schema", false},
		{"build tag with tab", "migration.go", "//go:build\tcustom\n\npackage schema\nvar _ = MigrationChain.Register(NewMigration())", "schema", false},
		{"old build tag", "migration.go", "// +build custom\n\npackage schema\nvar _ = MigrationChain.Register(NewMigration())", "schema", false},
		{"platform", "migration_windows.go", "package schema\nvar _ = MigrationChain.Register(NewMigration())", "schema", false},
		{"architecture", "migration_arm64.go", "package schema\nvar _ = MigrationChain.Register(NewMigration())", "schema", false},
		{"no filename suffix", "linux.go", "package schema\nvar _ = MigrationChain.Register(NewMigration())", "schema", true},
		{"cgo", "migration.go", "package schema\nimport \"C\"\nvar _ = MigrationChain.Register(NewMigration())", "schema", false},
		{"external test", "migration_test.go", "package schema_test\nvar _ = schema.MigrationChain.Register(NewMigration())", "schema", false},
		{"external package", "migration.go", "package other\nvar _ = schema.MigrationChain.Register(NewMigration())", "", false},
		{"other area", "migration.go", "package schema\nvar _ = other.MigrationChain.Register(NewMigration())", "schema", false},
		{"init function", "migration.go", "package schema\nfunc init() { MigrationChain.Register(NewMigration()) }", "schema", false},
		{"method alias", "migration.go", "package schema\nvar register = MigrationChain.Register", "schema", false},
		{"registrar escape", "migration.go", "package schema\nvar Registrar = MigrationChain", "schema", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkRegistration(tc.path, []byte(tc.code), tc.owner); (err == nil) != tc.ok {
				t.Fatalf("unexpected registration verdict: %v", err)
			}
		})
	}
}
