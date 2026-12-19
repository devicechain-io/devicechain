// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package assets

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// Read the same files the tag will run. The deploy gate can exercise the
// workflow and the offline archive fixtures without building dcctl or envtest.
func releaseSource(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type candidateStep struct {
	ID, If, Run, Uses string
	With, Env         map[string]string
	Waiver            string `yaml:"continue-on-error"`
}

type candidateJob struct {
	If                     string
	Needs                  yaml.Node
	Permissions, With, Env map[string]string
	Steps                  []candidateStep
	Waiver                 string `yaml:"continue-on-error"`
}

func releaseJobs(t *testing.T, name string) map[string]candidateJob {
	t.Helper()
	var wf struct {
		Jobs map[string]candidateJob
	}
	if err := yaml.Unmarshal([]byte(releaseSource(t, ".github/workflows/"+name+".yml")), &wf); err != nil {
		t.Fatal(err)
	}
	return wf.Jobs
}

func TestCandidateRouting(t *testing.T) {
	jobs := releaseJobs(t, "release")
	var route string
	for _, s := range jobs["guard"].Steps {
		if s.ID == "route" {
			route = s.Run
		}
	}
	for tag, want := range map[string]string{
		"v2.0.0-rc.10": "true", "v2.0.0": "false", "v2.0.1-rc.1": "false",
		"v1.18.1": "false", "v2.0.0-rc.1.extra": "false", "v2.0.0-rc.x": "false",
	} {
		out := filepath.Join(t.TempDir(), "out")
		cmd := exec.CommandContext(t.Context(), "bash", "-ec", route)
		cmd.Env = append(os.Environ(), "GITHUB_REF_NAME="+tag, "GITHUB_OUTPUT="+filepath.ToSlash(out))
		if log, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(log))
		}
		got, err := os.ReadFile(out)
		if err != nil || strings.TrimSpace(string(got)) != "candidate="+want {
			t.Fatalf("%s: %q, %v", tag, got, err)
		}
	}
	for name, needs := range map[string][]string{
		"cli-package":   {"guard", "images", "frontend", "chart", "release-indexes"},
		"cli-attest":    {"guard", "cli-package"},
		"cli-check":     {"guard", "cli-package", "cli-attest"},
		"loadtest-gate": {"guard", "images", "frontend"},
		"upgrade-gate":  {"guard", "images", "frontend", "cli-check"},
		"cli":           {"guard", "images", "loadtest-gate", "upgrade-gate", "verify-signatures", "release-indexes", "cli-package", "cli-check"},
		"npm-packages":  {"guard", "loadtest-gate", "upgrade-gate", "verify-signatures", "release-indexes"},
		"nuget":         {"guard", "loadtest-gate", "upgrade-gate", "verify-signatures", "release-indexes"},
	} {
		job := jobs[name]
		var deps []string
		if job.Needs.Decode(&deps) != nil || !slices.Equal(deps, needs) || job.Waiver != "" {
			t.Errorf("%s needs %v without a waiver, got %v", name, needs, deps)
		}
		if name == "cli" || name == "upgrade-gate" {
			// Check the entire expression, including parentheses. A bare OR
			// could let a skipped or failed check bypass the other gates.
			want := "!cancelled()"
			var ordinary, candidate []string
			for _, dep := range needs {
				if strings.HasPrefix(dep, "cli-") {
					ordinary = append(ordinary, "needs."+dep+".result == 'skipped'")
					candidate = append(candidate, "needs."+dep+".result == 'success'")
				} else {
					want += " && needs." + dep + ".result == 'success'"
				}
			}
			want += " && ((needs.guard.outputs.candidate == 'false' && " + strings.Join(ordinary, " && ") +
				") || (needs.guard.outputs.candidate == 'true' && " + strings.Join(candidate, " && ") + "))"
			if strings.Join(strings.Fields(job.If), " ") != want {
				t.Errorf("%s unsafe skip/failure handling: %s", name, job.If)
			}
		} else if strings.HasPrefix(name, "cli-") {
			if job.If != "needs.guard.outputs.candidate == 'true'" {
				t.Errorf("%s is not candidate-only", name)
			}
		}
		// The conditions of the jobs downstream of cli-check are checked by
		// TestCandidateSkipDoesNotSkipTheRelease.
	}
}

// jobNeeds decodes a job's needs, written as one name or as a list.
func jobNeeds(t *testing.T, name string, job candidateJob) []string {
	t.Helper()
	if job.Needs.Kind == 0 {
		return nil
	}
	var one string
	if job.Needs.Decode(&one) == nil {
		return []string{one}
	}
	var deps []string
	if err := job.Needs.Decode(&deps); err != nil {
		t.Fatalf("%s needs: %v", name, err)
	}
	return deps
}

// On an ordinary tag the candidate-only cli-* jobs are skipped, and GitHub
// skips every job downstream of a skipped one that keeps the implicit
// success() check, even when its direct needs all succeeded. v1.16.0-rc.1
// published its images and its GitHub release but skipped npm, NuGet, the
// edge agent, the simulator, the replay manifest, provenance and the release
// manifest. Every job downstream of a candidate-only job must therefore
// name each of its needs itself.
func TestCandidateSkipDoesNotSkipTheRelease(t *testing.T) {
	jobs := releaseJobs(t, "release")
	skipped := map[string]bool{}
	for name, job := range jobs {
		if job.If == "needs.guard.outputs.candidate == 'true'" {
			skipped[name] = true
		}
	}
	if len(skipped) == 0 {
		t.Fatal("no candidate-only job found; the check below would pass over nothing")
	}
	downstream := map[string]bool{}
	for changed := true; changed; {
		changed = false
		for name, job := range jobs {
			if downstream[name] || skipped[name] {
				continue
			}
			for _, dep := range jobNeeds(t, name, job) {
				if skipped[dep] || downstream[dep] {
					downstream[name], changed = true, true
					break
				}
			}
		}
	}
	for _, name := range []string{"cli", "upgrade-gate", "npm-packages", "nuget", "edge-agent", "simulator",
		"replay-manifest", "replay-manifest-sign", "replay-manifest-verify", "provenance", "publish-manifest"} {
		if !downstream[name] {
			t.Errorf("%s is not downstream of a candidate-only job; the graph changed under this test", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(downstream)) {
		if name == "cli" || name == "upgrade-gate" {
			continue // their candidate routing is checked in full by TestCandidateRouting
		}
		want := "!cancelled()"
		for _, dep := range jobNeeds(t, name, jobs[name]) {
			want += " && needs." + dep + ".result == 'success'"
		}
		if got := strings.Join(strings.Fields(jobs[name].If), " "); got != want {
			t.Errorf("%s is downstream of a skipped candidate job and would be skipped with it:\n got: %s\nwant: %s", name, got, want)
		}
	}
}

func TestCandidateHandoff(t *testing.T) {
	jobs := releaseJobs(t, "release")
	for id, want := range map[string]map[string]string{
		"cli-package":  {"contents": "read"},
		"cli-attest":   {"contents": "read", "id-token": "write", "attestations": "write"},
		"cli-check":    {"contents": "read", "attestations": "read"},
		"upgrade-gate": {"contents": "read", "pull-requests": "read", "actions": "read"},
		"cli":          {"contents": "write"},
	} {
		if !maps.Equal(jobs[id].Permissions, want) {
			t.Errorf("%s permissions changed", id)
		}
	}
	for _, id := range []string{"sign", "verify-signatures", "cli-package", "cli-attest", "cli-check", "cli"} {
		for _, s := range jobs[id].Steps {
			if s.Waiver != "" && !strings.Contains(s.Waiver, "&& needs.guard.outputs.candidate == 'false'") {
				t.Errorf("%s can waive candidate verification", id)
			}
		}
	}
	var builds, downloads, order []string
	for _, id := range []string{"cli-package", "cli-attest", "cli-check", "cli"} {
		for _, s := range jobs[id].Steps {
			if strings.HasPrefix(s.Uses, "goreleaser/") {
				builds = append(builds, id+":"+s.With["args"])
				if id == "cli" && s.If != "needs.guard.outputs.candidate == 'false'" {
					t.Error("publisher can rebuild candidate")
				}
			}
			if strings.HasPrefix(s.Uses, "actions/download-artifact@") && s.With["artifact-ids"] != "" {
				downloads = append(downloads, id+":"+s.With["artifact-ids"])
			}
			if strings.HasPrefix(s.Run, "bash hack/release-cli-candidate.sh ") {
				order = append(order, id+":"+strings.TrimPrefix(s.Run, "bash hack/release-cli-candidate.sh "))
			}
			if strings.HasPrefix(s.Uses, "actions/attest-build-provenance@") {
				order = append(order, id+":"+s.With["subject-path"])
			}
		}
	}
	if !slices.Equal(builds, []string{
		"cli-package:release --clean --skip=publish --release-header=${{ runner.temp }}/release-header.md",
		"cli:build --clean --single-target", "cli:release --clean --release-header=${{ runner.temp }}/release-header.md",
	}) || jobs["cli"].Env["BUILD_CLI"] != "${{ needs.guard.outputs.candidate == 'false' }}" {
		t.Errorf("unexpected release builds: %v", builds)
	}
	if !slices.Equal(downloads, []string{
		"cli-attest:${{ needs.cli-package.outputs.artifact_id }}", "cli-check:${{ needs.cli-package.outputs.artifact_id }}",
		"cli-check:${{ needs.cli-attest.outputs.bundle_id }}", "cli:${{ needs.cli-package.outputs.artifact_id }}",
	}) || !slices.Equal(order, []string{
		"cli-package:stage", "cli-package:record", "cli-attest:inventory", "cli-attest:${{ runner.temp }}/candidate/assets/dcctl_*",
		"cli-check:check", "cli:publish",
	}) {
		t.Errorf("unverified publication path: %v %v", downloads, order)
	}
	// Both runners upgrade a cluster, so both must use the verified CLIs and enforce their verdict.
	for _, job := range []string{"drill", "claims"} {
		var phases []string
		for _, s := range releaseJobs(t, "upgrade-gate")[job].Steps {
			if s.With["artifact-ids"] == "${{ inputs.cli_pair_id }}" || s.Run == "bash hack/release-cli-candidate.sh handoff" {
				if s.If != "inputs.candidate" {
					t.Fatalf("%s can miss the handoff", job)
				}
				phases = append(phases, s.Run)
			}
			if strings.Contains(s.Run, "hack/upgrade-rig.sh up\n") {
				phases = append(phases, "up")
			}
			if strings.Contains(s.Run, "hack/upgrade-rig.sh ranwhat\n") {
				if s.If != "" {
					t.Errorf("%s can skip its verdict", job)
				}
				phases = append(phases, "ranwhat")
			}
		}
		if !slices.Equal(phases, []string{"", "bash hack/release-cli-candidate.sh handoff", "up", "ranwhat"}) {
			t.Errorf("%s must recheck before up and enforce the verdict: %q", job, phases)
		}
	}
}

func TestCandidateOffline(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hack")
	if err := os.MkdirAll(filepath.Join(dir, "lib"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"release-cli-candidate.sh", "release-cli-candidate-test.sh", "upgrade-rig.sh",
		"lib/sso-stub-idp.sh", "lib/instance-storage-receipt.sh", "lib/upgrade-v118.sh", "lib/upgrade-v20.sh", "lib/bulk-change-roll.sh", "lib/upgrade-image.jq",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(releaseSource(t, "hack/"+name)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "bash", filepath.ToSlash(filepath.Join(dir, "release-cli-candidate.sh")), "--self-test")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("offline handoff: %v\n%s", err, out)
	}
	cmd = exec.CommandContext(t.Context(), "bash", filepath.ToSlash(filepath.Join(dir, "upgrade-rig.sh")), "selftest", "clis")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("offline rig: %v\n%s", err, out)
	}
}

// Run the workflow's actual registry probes and stamp comparisons against
// a fake CLI and local responses. No credentials or network leave the test.
func TestCandidateStamps(t *testing.T) {
	var script string
	for _, s := range releaseJobs(t, "release")["cli-check"].Steps {
		if strings.Contains(s.Run, "DC_VERIFIED_CLI") {
			script = s.Run
		}
	}
	const fixture = `
DC_VERIFIED_CLI=fixture
REGISTRY=local
DC_BROKER_IMAGE_DIGEST=broker
DC_AUTOMATION_IMAGE_DIGEST=automation
DC_RELEASE_MANIFEST_DIGEST=manifest
fixture() {
  echo images: v2.0.0-rc.1
  for stamp in broker automation manifest; do
    if [[ "$stamp" != "$defect" ]]; then echo "$stamp: $stamp"; fi
  done
}
curl() {
  case "$*" in
    *token?scope=*) echo fixture ;;
    *device-management/manifests/v2.0.0-rc.1) if [[ $defect == image ]]; then echo 404; else echo 200; fi ;;
    *dc-nats-server/manifests/broker) if [[ $defect == pull ]]; then echo 403; else echo 200; fi ;;
    *) return 1 ;;
  esac
}
jq() { cat; }
`
	for _, defect := range []string{"", "image", "pull", "broker", "automation", "manifest"} {
		cmd := exec.CommandContext(t.Context(), "bash", "-ec", fixture+script)
		cmd.Env = append(os.Environ(), "defect="+defect)
		if log, err := cmd.CombinedOutput(); (err == nil) != (defect == "") {
			t.Errorf("defect %q: %v\n%s", defect, err, log)
		}
	}
}
