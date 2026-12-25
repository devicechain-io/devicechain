// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/hex"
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
	if (phase == "provider-console" || phase == "claims-qualification") && contents == session+" "+phase+" passed\n" {
		// Each receipt names its own companion by digest.
		companion := `{"session":"` + session + `"}`
		sum := sha256.Sum256([]byte(companion))
		if err := os.WriteFile(filepath.Join(dir, phase+".json"), []byte(companion), 0600); err != nil {
			t.Fatal(err)
		}
		contents = session + " " + phase + " passed sha256:" + hex.EncodeToString(sum[:]) + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, phase+".receipt"), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestFinalRequiresSuccessfulCandidate(t *testing.T) {
	const sha = "0123456789012345678901234567890123456789"
	const other = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const runs = `[{"workflow_runs":[]},{"workflow_runs":[{"id":73,"run_attempt":2,"head_sha":"` + sha + `","head_branch":"v2.0.0-rc.3","event":"push","status":"completed","conclusion":"success"}]}]`
	const jobs = `[{"jobs":[]},{"jobs":[{"name":"candidate-verdict","head_sha":"` + sha + `","status":"completed","conclusion":"success","steps":[{"name":"Require every stamped candidate phase","conclusion":"success"}]}]}]`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(`#!/usr/bin/env bash
case "$*" in
  "api --paginate --slurp repos/{owner}/{repo}/actions/workflows/release.yml/runs?per_page=100&head_sha=$TARGET") echo "$RUNS" ;;
  "api --paginate --slurp repos/{owner}/{repo}/actions/runs/73/attempts/2/jobs?per_page=100") echo "$JOBS" ;;
  *) exit 1 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TARGET", sha)
	for _, tc := range []struct{ name, runs, jobs string }{
		{"accepted", runs, jobs},
		{"missing", "[]", jobs},
		{"wrong commit", strings.Replace(runs, sha, other, 1), jobs},
		{"ordinary tag", strings.Replace(runs, "v2.0.0-rc.3", "v1.18.0", 1), jobs},
		{"wrong event", strings.Replace(runs, "push", "workflow_dispatch", 1), jobs},
		{"failed run", strings.Replace(runs, "success", "failure", 1), jobs},
		{"wrong job commit", runs, strings.Replace(jobs, sha, other, 1)},
		{"unrelated job", runs, strings.Replace(jobs, "candidate-verdict", "cli", 1)},
		{"skipped job", runs, strings.Replace(jobs, "success", "skipped", 1)},
		{"missing step", runs, strings.Replace(jobs, "Require every", "Skip every", 1)},
		{"failed step", runs, strings.Replace(jobs, `phase","conclusion":"success`, `phase","conclusion":"failure`, 1)},
		{"missing jobs", runs, "[]"},
		{"api error", runs, "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RUNS", tc.runs)
			t.Setenv("JOBS", tc.jobs)
			if err := run([]string{"final", sha}); (err == nil) != (tc.name == "accepted") {
				t.Fatalf("final verdict: %v", err)
			}
		})
	}
}

func TestDuplicateUpgradeReceipt(t *testing.T) {
	dir := t.TempDir()
	for _, job := range []string{"drill", "claims"} {
		sub := filepath.Join(dir, job)
		if err := os.Mkdir(sub, 0700); err != nil {
			t.Fatal(err)
		}
		writeReceipt(t, sub, "upgrade-claims", session+" upgrade-claims passed\n")
	}
	if err := verify(dir, session); err == nil || !strings.Contains(err.Error(), "duplicate receipt") {
		t.Fatalf("duplicate phase not rejected: %v", err)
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
	for _, phase := range oldWriterPhases {
		for status, accepted := range map[string]bool{
			"skipped v1.18.0": true, "skipped v2.0.0": false, "skipped": false, "skipped v1.18": false,
			"skipped v1.18.0-rc.1": false, "skipped v10.0.0": false, "skipped v1.18.0 x": false,
			"failed v1.18.0": false, "failed": false,
		} {
			writeReceipt(t, dir, phase, session+" "+phase+" "+status+"\n")
			err := verify(dir, session)
			if accepted && err != nil {
				t.Fatalf("%s %s: %v", phase, status, err)
			}
			if !accepted && (err == nil || err.Error() != "stale or unsuccessful receipt for "+phase) {
				t.Fatalf("want rejected %s %s, got %v", phase, status, err)
			}
		}
		writeReceipt(t, dir, phase, session+" "+phase+" passed\n")
	}
	for _, phase := range requiredPhases {
		if slices.Contains(oldWriterPhases, phase) {
			continue
		}
		writeReceipt(t, dir, phase, session+" "+phase+" skipped v1.18.0\n")
		if err := verify(dir, session); err == nil || !strings.Contains(err.Error(), "stale or unsuccessful receipt for "+phase) {
			t.Fatalf("want rejected skipped %s, got %v", phase, err)
		}
		writeReceipt(t, dir, phase, session+" "+phase+" passed\n")
	}
	writeReceipt(t, dir, "provider-console", session+" provider-console pending\n")
	if err := verify(dir, session); err == nil || !strings.Contains(err.Error(), "stale or unsuccessful receipt for provider-console") {
		t.Fatalf("want pending provider console refused, got %v", err)
	}
}

func TestProviderConsoleReceiptNeedsItsCompanion(t *testing.T) {
	good := func(t *testing.T) string {
		dir := t.TempDir()
		for _, phase := range requiredPhases {
			writeReceipt(t, dir, phase, session+" "+phase+" passed\n")
		}
		if err := verify(dir, session); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	other := `{"session":"` + strings.Replace(session, "1234.2", "1233.2", 1) + `"}`
	otherSum := sha256.Sum256([]byte(other))
	for name, tc := range map[string]struct {
		change func(t *testing.T, dir string)
		want   string
	}{
		"companion missing": {func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "provider-console.json")); err != nil {
				t.Fatal(err)
			}
		}, "missing or duplicated"},
		"companion changed": {func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "provider-console.json"), []byte(`{"session":"`+session+`","x":1}`), 0600); err != nil {
				t.Fatal(err)
			}
		}, "does not match its receipt"},
		"companion of another session, digest kept in step": {func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "provider-console.json"), []byte(other), 0600); err != nil {
				t.Fatal(err)
			}
			writeRaw(t, dir, session+" provider-console passed sha256:"+hex.EncodeToString(otherSum[:])+"\n")
		}, "not the record of this session"},
		"companion twice": {func(t *testing.T, dir string) {
			sub := filepath.Join(dir, "second")
			if err := os.Mkdir(sub, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sub, "provider-console.json"), []byte(`{}`), 0600); err != nil {
				t.Fatal(err)
			}
		}, "missing or duplicated"},
		"receipt without a digest": {func(t *testing.T, dir string) {
			writeRaw(t, dir, session+" provider-console passed\n")
		}, "stale or unsuccessful"},
		"receipt with a malformed digest": {func(t *testing.T, dir string) {
			writeRaw(t, dir, session+" provider-console passed sha256:abc\n")
		}, "stale or unsuccessful"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := good(t)
			tc.change(t, dir)
			if err := verify(dir, session); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func writeRaw(t *testing.T, dir, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "provider-console.receipt"), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestV20CompatibilityReceipts(t *testing.T) {
	for _, phase := range strings.Fields("interrupted-upgrade held-replay signed-carry automation-carry instance-storage-rewrite claims-qualification") {
		for _, fault := range []string{"missing", "stale commit", "duplicate", "failed"} {
			t.Run(phase+"/"+fault, func(t *testing.T) {
				dir := t.TempDir()
				sub := filepath.Join(dir, "another-artifact")
				if err := os.Mkdir(sub, 0700); err != nil {
					t.Fatal(err)
				}
				for _, required := range requiredPhases {
					if required != phase {
						writeReceipt(t, dir, required, session+" "+required+" passed\n")
					}
				}
				var want string
				switch fault {
				case "missing":
					want = "missing receipt for "
				case "stale commit":
					writeReceipt(t, dir, phase, session[:len(session)-1]+"a "+phase+" passed\n")
					want = "stale or unsuccessful receipt for "
				case "duplicate":
					writeReceipt(t, dir, phase, session+" "+phase+" passed\n")
					writeReceipt(t, sub, phase, session+" "+phase+" passed\n")
					want = "duplicate receipt for "
				case "failed":
					writeReceipt(t, dir, phase, session+" "+phase+" failed\n")
					want = "stale or unsuccessful receipt for "
				}
				if err := verify(dir, session); err == nil || err.Error() != want+phase {
					t.Fatalf("want %s%s, got %v", want, phase, err)
				}
			})
		}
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
// will run and require every required phase to have a job and a receipt path.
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
	for _, phase := range []string{"v117-refusal", "claims-qualification"} {
		if strings.Contains(workflows, "PHASE: "+phase+"\n") {
			rigPhases = append(rigPhases, phase)
		}
	}
	recorded := map[string]bool{}
	for _, phase := range requiredPhases {
		switch {
		case strings.Contains(workflows, "stamped-candidate.sh record "+phase+"\n") ||
			slices.Contains(rigPhases, "held-replay") &&
				strings.Contains(rig, "stamped-candidate.sh record "+phase+"\n"):
			recorded[phase] = true
		case strings.HasPrefix(phase, "upgrade-") &&
			strings.Contains(workflows, "stamped-candidate.sh upgrade "+strings.TrimPrefix(phase, "upgrade-")+" "):
			recorded[phase] = true
		case slices.Contains(rigPhases, phase) && strings.Contains(rig, "record \"$phase\"") &&
			strings.Contains(rig, "\n  "+phase+")"):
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
