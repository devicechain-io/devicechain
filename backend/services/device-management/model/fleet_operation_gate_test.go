// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/ledger"
)

var fleetReleaseVersion = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)(?:[-+].*)?$`)
var fleetStableTag = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

// TestNoExecutableKindWithoutARolledFoundation is conditional: the foundation
// needs no tags. Scanning every non-test schema source conservatively includes
// migrations registered in Migrations and helpers they call; an unregistered
// enforcing migration also closes the gate. The readiness constants are excluded.
//
// The build version is DC_UPGRADE_TAG, the release/upgrade workflow's target,
// or an exact version tag on HEAD. An untagged development build has no release
// version to classify. The release workflow must supply its target through
// DC_UPGRADE_TAG (or test the tagged commit) to enforce patch refusal there.
func TestNoExecutableKindWithoutARolledFoundation(t *testing.T) {
	files, err := filepath.Glob("../schema/*.go")
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		sources[file] = string(data)
	}
	// An empty or misdirected glob must not read as "no enforcing migration".
	if _, ok := sources[filepath.Join("..", "schema", "baseline.go")]; !ok {
		t.Fatalf("the gate did not read the schema package (got %d files)", len(sources))
	}
	trigger := fleetEnforcementInSources(sources)
	kinds := ledger.ExecutableKinds()
	version := ""
	if len(kinds) != 0 || trigger {
		version = os.Getenv("DC_UPGRADE_TAG")
		if version == "" {
			// No exact tag is normal on a developer build. Baseline git failures
			// are independently fatal in the active gate below.
			version, _ = fleetGit("describe", "--tags", "--exact-match", "HEAD")
		}
	}
	err = checkFleetOperationFoundation(kinds, trigger, strings.TrimSpace(version), func() (string, error) {
		if tag := strings.TrimSpace(os.Getenv("DC_BASELINE_TAG")); tag != "" {
			return tag, nil
		}
		// The baseline is the newest stable release BEHIND this build: a tag that points at HEAD is
		// the release under test, and it must never witness its own foundation.
		tags, err := fleetGit("tag", "--merged", "HEAD", "-l", "v[0-9]*.[0-9]*.[0-9]*")
		if err != nil {
			return "", err
		}
		self, err := fleetGit("tag", "--points-at", "HEAD")
		if err != nil {
			return "", err
		}
		return newestFleetStableTag(withoutFleetTags(tags, self)), nil
	}, func(tag string) error {
		_, err := fleetGit("show", tag+":backend/services/device-management/schema/migration_device_attribute_lock.go")
		return err
	}, fleetBaselineActivation)
	if err != nil {
		t.Fatal(err)
	}
}

// fleetBaselineActivation reports what activation the release at tag already carried: whether its
// device-management model registered an executable kind, and whether its schema sources name the
// enforcing trigger or function. Any git failure, or a listing that did not reach the schema
// package, is an error: an unreadable baseline never reads as one that already shipped activation.
func fleetBaselineActivation(tag string) (kinds, trigger bool, err error) {
	read := func(dir string) (map[string]string, error) {
		listing, err := fleetGit("ls-tree", "-r", "--name-only", "--full-tree", tag, "--", dir)
		if err != nil {
			return nil, err
		}
		var names []string
		var request strings.Builder
		for _, name := range strings.Fields(listing) {
			if strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
				names = append(names, name)
				request.WriteString(tag + ":" + name + "\n")
			}
		}
		// One process for every blob: a git per file costs minutes on a slow process spawn.
		cmd := exec.Command("git", "cat-file", "--batch")
		cmd.Stdin = strings.NewReader(request.String())
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("git cat-file at %s: %w", tag, err)
		}
		rest, sources := string(out), map[string]string{}
		for _, name := range names {
			header, body, ok := strings.Cut(rest, "\n")
			fields := strings.Fields(header)
			if !ok || len(fields) != 3 || fields[1] != "blob" {
				return nil, fmt.Errorf("git cat-file at %s: unreadable %s: %q", tag, name, header)
			}
			size, err := strconv.Atoi(fields[2])
			if err != nil || size < 0 || size+1 > len(body) || body[size] != '\n' {
				return nil, fmt.Errorf("git cat-file at %s: truncated %s", tag, name)
			}
			sources[name] = body[:size]
			rest = body[size+1:]
		}
		if rest != "" {
			return nil, fmt.Errorf("git cat-file at %s: %d unexpected trailing bytes", tag, len(rest))
		}
		return sources, nil
	}
	schema, err := read("backend/services/device-management/schema/")
	if err != nil {
		return false, false, err
	}
	if _, ok := schema["backend/services/device-management/schema/baseline.go"]; !ok {
		return false, false, fmt.Errorf("baseline %s: the probe did not read the schema package (got %d files)", tag, len(schema))
	}
	model, err := read("backend/services/device-management/model/")
	if err != nil {
		return false, false, err
	}
	if len(model) == 0 {
		return false, false, fmt.Errorf("baseline %s: the probe did not read the model package", tag)
	}
	for _, source := range model {
		if strings.Contains(source, "ledger.Register(") {
			kinds = true
			break
		}
	}
	return kinds, fleetEnforcementInSources(schema), nil
}

func fleetGit(args ...string) (string, error) {
	data, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %w: %s", args, err, data)
	}
	return strings.TrimSpace(string(data)), nil
}

func fleetEnforcementInSources(sources map[string]string) bool {
	for name, source := range sources {
		if strings.HasSuffix(name, "_test.go") || filepath.Base(name) == "fleet_operation_readiness_constants.go" {
			continue
		}
		if strings.Contains(source, FleetOperationEnforcementTrigger) || strings.Contains(source, FleetOperationEnforcementFunction) ||
			strings.Contains(source, "FleetOperationEnforcementTrigger") || strings.Contains(source, "FleetOperationEnforcementFunction") {
			return true
		}
	}
	return false
}

func newestFleetStableTag(output string) string {
	var tags []string
	for _, tag := range strings.Fields(output) {
		if fleetStableTag.MatchString(tag) {
			tags = append(tags, tag)
		}
	}
	sort.Slice(tags, func(i, j int) bool {
		a, b := fleetReleaseVersion.FindStringSubmatch(tags[i]), fleetReleaseVersion.FindStringSubmatch(tags[j])
		for n := 1; n <= 3; n++ {
			x, _ := strconv.Atoi(a[n])
			y, _ := strconv.Atoi(b[n])
			if x != y {
				return x < y
			}
		}
		return false
	})
	if len(tags) == 0 {
		return ""
	}
	return tags[len(tags)-1]
}

// checkFleetOperationFoundation admits activation (an executable kind, or an enforcing migration)
// only on a rolled foundation: the release the upgrade starts from must carry the device attribute
// writer protocol. Activation must also first ship in a minor, never be introduced by a patch, so a
// patch release is admitted only when its baseline already carried each part of the activation it
// carries (baselineActivation). A patch of a minor that shipped activation (a security fix to it,
// say) is not an introduction. Every unknown refuses: an unreadable version, baseline or probe.
func checkFleetOperationFoundation(kinds []string, trigger bool, version string, baseline func() (string, error), witness func(string) error, baselineActivation func(string) (bool, bool, error)) error {
	if len(kinds) == 0 && !trigger {
		return nil
	}
	patch := false
	if v := fleetReleaseVersion.FindStringSubmatch(version); v != nil {
		n, err := strconv.Atoi(v[3])
		if err != nil {
			return err
		}
		patch = n > 0
	}
	tag, err := baseline()
	if err != nil {
		return fmt.Errorf("resolve fleet operation upgrade baseline: %w", err)
	}
	if tag == "" {
		return errors.New("fleet operation activation requires a baseline tag; fetch stable tags or set DC_BASELINE_TAG")
	}
	if err := witness(tag); err != nil {
		return fmt.Errorf("baseline %s lacks the device attribute writer protocol: %w", tag, err)
	}
	if !patch {
		return nil
	}
	baseKinds, baseTrigger, err := baselineActivation(tag)
	if err != nil {
		return fmt.Errorf("fleet operation activation cannot ship in patch release %s: cannot read activation at baseline %s: %w", version, tag, err)
	}
	if (len(kinds) != 0 && !baseKinds) || (trigger && !baseTrigger) {
		return fmt.Errorf("fleet operation activation cannot ship in patch release %s: baseline %s did not carry it (executable kinds %v, enforcing migration %v)", version, tag, baseKinds, baseTrigger)
	}
	return nil
}

func TestFleetOperationFoundationSourcesAndTags(t *testing.T) {
	if fleetEnforcementInSources(map[string]string{
		"fleet_operation_readiness_constants.go": FleetOperationEnforcementFunction,
		"trigger_test.go":                        FleetOperationEnforcementTrigger,
	}) {
		t.Fatal("constants or tests activated enforcement")
	}
	for _, name := range []string{FleetOperationEnforcementTrigger, FleetOperationEnforcementFunction, "FleetOperationEnforcementTrigger", "FleetOperationEnforcementFunction"} {
		if !fleetEnforcementInSources(map[string]string{"migration_enforce.go": name}) {
			t.Fatal("enforcing migration did not activate the gate")
		}
	}
	if got := newestFleetStableTag("v1.9.2 v1.10.0 v1.11.0-rc.1 v1.8.0 nonsense"); got != "v1.10.0" {
		t.Fatalf("newest stable = %q", got)
	}
	if got := newestFleetStableTag("v1.11.0-rc.1"); got != "" {
		t.Fatalf("candidate used as baseline: %q", got)
	}
	err := checkFleetOperationFoundation([]string{"fake"}, false, "", func() (string, error) {
		return "", errors.New("git failed")
	}, func(string) error { t.Fatal("witness called after git failure"); return nil }, func(string) (bool, bool, error) {
		t.Fatal("baseline activation probed after git failure")
		return true, true, nil
	})
	if err == nil {
		t.Fatal("git failure passed activation")
	}
}

// A patch may carry activation only when its baseline already did: activation is never INTRODUCED
// by a patch, but a patch of the minor that shipped it (a security fix, say) is not refused.
func TestFleetActivationPatchRefusedOnlyWhenItIntroducesActivation(t *testing.T) {
	base := func() (string, error) { return "v1.10.0", nil }
	rolled := func(string) error { return nil }
	missing := func(string) error { return errors.New("missing") }
	carried := func(kinds, trigger bool, err error) func(string) (bool, bool, error) {
		return func(tag string) (bool, bool, error) {
			if tag != "v1.10.0" {
				t.Fatalf("probed %q, want the baseline v1.10.0", tag)
			}
			return kinds, trigger, err
		}
	}
	unprobed := func(string) (bool, bool, error) {
		t.Fatal("a non-patch build probed its baseline's activation")
		return true, true, nil
	}
	kinds := []string{"config.set"}
	for _, tc := range []struct {
		name     string
		kinds    []string
		trigger  bool
		version  string
		probe    func(string) (bool, bool, error)
		witness  func(string) error
		accepted bool
	}{
		{"patch, baseline lacks activation", kinds, true, "v1.10.1", carried(false, false, nil), rolled, false},
		{"patch candidate, baseline lacks activation", kinds, true, "v1.10.1-rc.3", carried(false, false, nil), rolled, false},
		{"patch, baseline has activation", kinds, true, "v1.10.1", carried(true, true, nil), rolled, true},
		{"patch candidate, baseline has activation", kinds, true, "v1.10.1-rc.3", carried(true, true, nil), rolled, true},
		{"patch adds kinds to a baseline with only the trigger", kinds, true, "v1.10.1", carried(false, true, nil), rolled, false},
		{"patch adds the trigger to a baseline with only kinds", kinds, true, "v1.10.1", carried(true, false, nil), rolled, false},
		{"patch with only the trigger, baseline has it", nil, true, "v1.10.2", carried(false, true, nil), rolled, true},
		{"patch, baseline probe fails", kinds, true, "v1.10.1", carried(true, true, errors.New("git failed")), rolled, false},
		{"patch, baseline has activation but no writer protocol", kinds, true, "v1.10.1", carried(true, true, nil), missing, false},
		{"minor, baseline rolled the writer protocol", kinds, true, "v1.10.0", unprobed, rolled, true},
		{"minor candidate, baseline rolled the writer protocol", kinds, true, "v1.10.0-rc.1", unprobed, rolled, true},
		{"minor, baseline lacks the writer protocol", kinds, true, "v1.10.0", unprobed, missing, false},
		{"untagged build", kinds, true, "", unprobed, rolled, true},
	} {
		err := checkFleetOperationFoundation(tc.kinds, tc.trigger, tc.version, base, tc.witness, tc.probe)
		if (err == nil) != tc.accepted {
			t.Errorf("%s: err = %v, want accepted=%v", tc.name, err, tc.accepted)
		}
	}
	if err := checkFleetOperationFoundation(nil, false, "v1.10.1", func() (string, error) {
		t.Fatal("inert gate resolved a baseline")
		return "", nil
	}, rolled, unprobed); err != nil {
		t.Fatalf("inert gate refused: %v", err)
	}
}

// The real probe reads activation from git at a tag: v1.9.0 predates it and v1.10.0 shipped it.
// Skipped only when those tags are not fetched; a probe error on a fetched tag fails.
func TestFleetBaselineActivationProbe(t *testing.T) {
	for _, tc := range []struct {
		tag            string
		kinds, trigger bool
	}{{"v1.9.0", false, false}, {"v1.10.0", true, true}} {
		if _, err := fleetGit("rev-parse", "--verify", "--quiet", tc.tag+"^{commit}"); err != nil {
			t.Skipf("tag %s not fetched", tc.tag)
		}
		kinds, trigger, err := fleetBaselineActivation(tc.tag)
		if err != nil {
			t.Fatalf("%s: %v", tc.tag, err)
		}
		if kinds != tc.kinds || trigger != tc.trigger {
			t.Fatalf("%s: kinds=%v trigger=%v, want %v %v", tc.tag, kinds, trigger, tc.kinds, tc.trigger)
		}
	}
	if _, _, err := fleetBaselineActivation("v0.0.0-no-such-tag"); err == nil {
		t.Fatal("an unknown tag read as a baseline")
	}
}

// withoutFleetTags drops the tags in exclude from the whitespace-separated list in tags.
func withoutFleetTags(tags, exclude string) string {
	drop := map[string]bool{}
	for _, t := range strings.Fields(exclude) {
		drop[t] = true
	}
	kept := []string{}
	for _, t := range strings.Fields(tags) {
		if !drop[t] {
			kept = append(kept, t)
		}
	}
	return strings.Join(kept, " ")
}

// A release under test is never its own baseline.
func TestFleetBaselineExcludesTheReleaseUnderTest(t *testing.T) {
	if got := newestFleetStableTag(withoutFleetTags("v1.8.0 v1.9.0 v1.10.0", "v1.10.0")); got != "v1.9.0" {
		t.Fatalf("baseline = %q, want v1.9.0: the tag at HEAD must not be its own baseline", got)
	}
}
