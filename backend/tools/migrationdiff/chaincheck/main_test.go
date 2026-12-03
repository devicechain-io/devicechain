// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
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
