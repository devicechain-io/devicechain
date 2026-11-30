// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// areasNewSincePrevRelease names each area whose migration chain first ships AFTER
// prevReleaseTag, mapped to the reason it has no previous-release fixture. Such an area has
// no old pods, so there is nothing for the rolling-writer checks to compare it against;
// without this entry the fixture-coverage check would refuse it until the next refresh.
//
// It is an allowance, not an exemption list, and it is checked in both directions:
//   - an entry naming an area that is not in areas or fleetAreas fails (a typo must not excuse anything);
//   - an entry for an area whose fixture EXISTS fails ("delete this entry"), so the refresh
//     that copies the new area's golden into testdata/prev-release cannot leave it behind;
//   - an entry with an empty reason fails.
//
// Ship it EMPTY on every release refresh (testdata/prev-release/README).
var areasNewSincePrevRelease = map[string]string{
	"automation": "the automation area first ships in v1.11; no earlier release has its schema or its pods",
}

// prevReleaseFixtureAreas lists the areas a previous-release fixture directory holds, one
// per <area>.sql file.
func prevReleaseFixtureAreas(dir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, strings.TrimSuffix(filepath.Base(f), ".sql"))
	}
	return names, nil
}

// prevReleaseCoverageProblems answers whether the fixture covers every area except the
// ones allowed as new since the previous release. It returns every problem, sorted, so a
// maintainer sees the whole list at once; none means covered.
func prevReleaseCoverageProblems(fixtures []string, known []area, allowNew map[string]string) []string {
	have := map[string]bool{}
	for _, f := range fixtures {
		have[f] = true
	}
	isArea := map[string]bool{}
	for _, a := range known {
		isArea[a.name] = true
	}
	var problems []string
	for name, reason := range allowNew {
		switch {
		case !isArea[name]:
			problems = append(problems, fmt.Sprintf("areasNewSincePrevRelease names %q, which is not an area in registry.go", name))
		case have[name]:
			problems = append(problems, fmt.Sprintf("areasNewSincePrevRelease names %q but its %s fixture exists: delete this entry", name, prevReleaseTag))
		case strings.TrimSpace(reason) == "":
			problems = append(problems, fmt.Sprintf("areasNewSincePrevRelease entry %q needs a reason", name))
		}
	}
	for _, a := range known {
		if !have[a.name] {
			if _, allowed := allowNew[a.name]; !allowed {
				problems = append(problems, fmt.Sprintf("missing %s fixture for %s (an area first shipped after %s goes in areasNewSincePrevRelease)", prevReleaseTag, a.name, prevReleaseTag))
			}
		}
	}
	for _, f := range fixtures {
		if !isArea[f] {
			problems = append(problems, fmt.Sprintf("%s fixture %s.sql names no area in registry.go", prevReleaseTag, f))
		}
	}
	sort.Strings(problems)
	return problems
}

// TestPrevReleaseFixtureCoverage runs the coverage check on the shipped fixture and the
// shipped allowance without Postgres, so a stale entry fails the plain unit run too.
func TestPrevReleaseFixtureCoverage(t *testing.T) {
	fixtures, err := prevReleaseFixtureAreas(filepath.Join("testdata", "prev-release", prevReleaseTag))
	if err != nil {
		t.Fatal(err)
	}
	if len(fixtures) == 0 {
		t.Fatalf("no %s fixtures found; the coverage check would be vacuous", prevReleaseTag)
	}
	if p := prevReleaseCoverageProblems(fixtures, allAreas(), areasNewSincePrevRelease); len(p) > 0 {
		t.Fatalf("previous-release fixture coverage:\n  %s", strings.Join(p, "\n  "))
	}
}

func coverageTestAreas(names ...string) []area {
	out := make([]area, 0, len(names))
	for _, n := range names {
		out = append(out, area{name: n})
	}
	return out
}

func TestPrevReleaseCoverageAllowance(t *testing.T) {
	known := coverageTestAreas("alpha", "beta", "gamma")
	cases := []struct {
		name     string
		fixtures []string
		allow    map[string]string
		want     []string // substrings, one per expected problem; empty means covered
	}{
		{name: "every area has a fixture", fixtures: []string{"alpha", "beta", "gamma"}},
		{name: "a new area is allowed", fixtures: []string{"alpha", "beta"},
			allow: map[string]string{"gamma": "first ships in the next minor"}},
		// Negative controls: each must fail, and with its own message.
		{name: "a new area without an entry fails", fixtures: []string{"alpha", "beta"},
			want: []string{"missing " + prevReleaseTag + " fixture for gamma"}},
		{name: "an entry whose fixture exists fails", fixtures: []string{"alpha", "beta", "gamma"},
			allow: map[string]string{"gamma": "first ships in the next minor"},
			want:  []string{`"gamma" but its ` + prevReleaseTag + " fixture exists: delete this entry"}},
		{name: "an entry naming an unknown area fails", fixtures: []string{"alpha", "beta"},
			allow: map[string]string{"gamma": "new", "gama": "typo"},
			want:  []string{`names "gama", which is not an area`}},
		{name: "a typo entry does not excuse the real area", fixtures: []string{"alpha", "beta"},
			allow: map[string]string{"gama": "typo"},
			want:  []string{`names "gama", which is not an area`, "missing " + prevReleaseTag + " fixture for gamma"}},
		{name: "an entry with no reason fails", fixtures: []string{"alpha", "beta"},
			allow: map[string]string{"gamma": "  "},
			want:  []string{`entry "gamma" needs a reason`}},
		{name: "a fixture for no area fails", fixtures: []string{"alpha", "beta", "gamma", "delta"},
			want: []string{"fixture delta.sql names no area"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := prevReleaseCoverageProblems(tc.fixtures, known, tc.allow)
			if len(got) != len(tc.want) {
				t.Fatalf("got %d problems %q, want %d matching %q", len(got), got, len(tc.want), tc.want)
			}
			for _, w := range tc.want {
				found := false
				for _, g := range got {
					found = found || strings.Contains(g, w)
				}
				if !found {
					t.Errorf("no problem matches %q; got %q", w, got)
				}
			}
		})
	}
}

// TestPrevReleaseAllowanceCannotExcuseEveryArea plants an entry for every area against the
// REAL shipped fixture: each one whose fixture exists must be refused, so the allowance
// cannot be used to switch the previous-release checks off.
func TestPrevReleaseAllowanceCannotExcuseEveryArea(t *testing.T) {
	allow := map[string]string{}
	for _, a := range allAreas() {
		allow[a.name] = "planted"
	}
	fixtures, err := prevReleaseFixtureAreas(filepath.Join("testdata", "prev-release", prevReleaseTag))
	if err != nil {
		t.Fatal(err)
	}
	if p := prevReleaseCoverageProblems(fixtures, allAreas(), allow); len(p) != len(fixtures) {
		t.Fatalf("planting every area must fail once per existing fixture (%d); got %d: %q", len(fixtures), len(p), p)
	}
}
