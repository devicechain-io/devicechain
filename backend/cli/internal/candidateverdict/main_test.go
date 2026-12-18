// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const session = "1234.2 v2.0.0-rc.1 0123456789012345678901234567890123456789"

func writeReceipt(t *testing.T, dir, phase, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, phase+".receipt"), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCandidateReceiptControls(t *testing.T) {
	dir := t.TempDir()
	for _, phase := range requiredPhases {
		writeReceipt(t, dir, phase, session+" "+phase+" passed\n")
	}
	// The existing general PG17 integration leg remains advisory.
	writeReceipt(t, dir, "pg17-integration", session+" pg17-integration failed\n")
	if err := verify(dir, session); err != nil {
		t.Fatal(err)
	}

	for _, phase := range append(requiredPhases[:len(requiredPhases):len(requiredPhases)],
		"oci", "cli", "upgrade-bulkroll", "upgrade-shadow-verify", "v117-refusal",
		"migrations-pg16", "migrations-pg17", "provider-console") {
		t.Run("missing "+phase, func(t *testing.T) {
			if err := os.Remove(filepath.Join(dir, phase+".receipt")); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			t.Cleanup(func() { writeReceipt(t, dir, phase, session+" "+phase+" passed\n") })
			if err := verify(dir, session); err == nil || !strings.Contains(err.Error(), "missing receipt for "+phase) {
				t.Fatalf("want missing %s, got %v", phase, err)
			}
		})
	}

	for name, contents := range map[string]string{
		"previous run":     strings.Replace(session, "1234.2", "1233.2", 1) + " intent passed\n",
		"previous attempt": strings.Replace(session, "1234.2", "1234.1", 1) + " intent passed\n",
		"different commit": session[:len(session)-1] + "a intent passed\n",
		"different tag":    strings.Replace(session, "rc.1", "rc.2", 1) + " intent passed\n",
		"skipped":          session + " intent skipped\n",
		"wrong phase":      session + " dr passed\n",
	} {
		t.Run(name, func(t *testing.T) {
			writeReceipt(t, dir, "intent", contents)
			if err := verify(dir, session); err == nil || !strings.Contains(err.Error(), "stale or unsuccessful receipt for intent") {
				t.Fatalf("want rejected intent receipt, got %v", err)
			}
		})
	}
	writeReceipt(t, dir, "intent", session+" intent passed\n")
	writeReceipt(t, dir, "provider-console", session+" provider-console pending\n")
	if err := verify(dir, session); err == nil || !strings.Contains(err.Error(), "stale or unsuccessful receipt for provider-console") {
		t.Fatalf("want pending provider console refused, got %v", err)
	}
}

func TestLiveBridgeRefusalControls(t *testing.T) {
	const reason = `Instance "fixture" has not completed v1.18. Finish that rollout before v2.0:`
	const detail = `Deployment device-management in area "device-management" must pin an approved multi-platform index digest`
	if err := verifyBridgeRefusal("fixture", 1, "Error: "+reason+" "+detail); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		status int
		output string
	}{
		{"admitted", 0, reason + " " + detail},
		{"storage proof refused", 1, "Instance storage migration is incomplete"},
		{"unreachable", 1, "could not connect to Kubernetes"},
		{"unrelated bridge refusal", 1, reason + " reading the deployed Helm revision"},
		{"wrong instance", 1, strings.Replace(reason, "fixture", "other", 1) + " " + detail},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := verifyBridgeRefusal("fixture", test.status, test.output); err == nil {
				t.Fatal("accepted an inconclusive bridge refusal")
			}
		})
	}
}

// A required phase nothing records fails every candidate forever; a recorded
// phase nobody requires is a check that gates nothing. Read the files the tag
// will run and require the two to agree, with provider-console the one phase
// declared pending (nothing may record it until the console leg exists).
func TestRequiredPhasesAreRecordedByTheWorkflow(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	var workflows string
	for _, name := range []string{"release", "upgrade-gate", "loadtest-gate", "bulk-change-nightly"} {
		workflows += read(".github/workflows/"+name+".yml") + "\n"
	}
	rig := read("hack/stamped-candidate-rig.sh")
	matrix := regexp.MustCompile(`phase: \[([^\]]+)\]`).FindStringSubmatch(workflows)
	if matrix == nil {
		t.Fatal("candidate-rigs matrix not found")
	}
	rigPhases := strings.Split(strings.ReplaceAll(matrix[1], " ", ""), ",")
	recorded := map[string]bool{}
	for _, phase := range requiredPhases {
		switch {
		case strings.Contains(workflows, "stamped-candidate.sh record "+phase+"\n"):
			recorded[phase] = true
		case strings.HasPrefix(phase, "upgrade-") &&
			strings.Contains(workflows, "stamped-candidate.sh upgrade "+strings.TrimPrefix(phase, "upgrade-")+" "):
			recorded[phase] = true
		case slices.Contains(rigPhases, phase) && strings.Contains(rig, "record \"$phase\""):
			recorded[phase] = true
		case strings.HasPrefix(phase, "migrations-") && strings.Contains(workflows, `record "migrations-$PG"`) &&
			strings.Contains(workflows, "pg: [pg16, pg17]"):
			recorded[phase] = true
		case strings.HasPrefix(phase, "bulk-nightly-") && strings.Contains(workflows, `record "bulk-nightly-$PLATFORM"`) &&
			strings.Contains(workflows, `'["kind","gke"]'`):
			recorded[phase] = true
		}
	}
	for _, phase := range requiredPhases {
		if phase == "provider-console" {
			if recorded[phase] || strings.Contains(workflows, "provider-console") && strings.Contains(workflows, "record provider-console") {
				t.Errorf("provider-console is declared pending but something records it")
			}
			continue
		}
		if !recorded[phase] {
			t.Errorf("required phase %s is recorded by nothing in the workflows", phase)
		}
	}
	for _, phase := range rigPhases {
		if !slices.Contains(requiredPhases, phase) {
			t.Errorf("rig phase %s is recorded but not required", phase)
		}
	}
}
