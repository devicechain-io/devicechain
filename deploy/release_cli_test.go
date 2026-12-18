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
	Timeout                string `yaml:"timeout-minutes"`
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
	// Each of these jobs routes the ordinary and candidate paths in an
	// expression of its own, written out whole so a stray OR, a dropped
	// parenthesis or a waived skip fails here.
	const (
		base    = "!cancelled() && needs.guard.result == 'success' && needs.images.result == 'success'"
		ordGate = "needs.loadtest-gate.result == 'success' && needs.upgrade-gate.result == 'success'"
		ordSkip = "needs.cli-package.result == 'skipped' && needs.cli-check.result == 'skipped' && needs.candidate-verdict.result == 'skipped'"
		candOK  = "needs.cli-package.result == 'success' && needs.cli-check.result == 'success' && needs.candidate-verdict.result == 'success'"
		ordPub  = "!cancelled() && needs.guard.result == 'success' && needs.verify-signatures.result == 'success' && needs.release-indexes.result == 'success' && " +
			"((needs.guard.outputs.candidate == 'false' && needs.loadtest-gate.result == 'success' && needs.upgrade-gate.result == 'success' && needs.candidate-verdict.result == 'skipped') || " +
			"(needs.guard.outputs.candidate == 'true' && needs.candidate-verdict.result == 'success'))"
	)
	for name, route := range map[string]struct {
		needs []string
		cond  string
	}{
		"cli-package": {[]string{"guard", "images", "frontend", "chart", "release-indexes"}, ""},
		"cli-attest":  {[]string{"guard", "cli-package"}, ""},
		"cli-check":   {[]string{"guard", "cli-package", "cli-attest"}, ""},
		// The ordinary gates keep their original needs: a skipped job still
		// waits for everything it needs, so nothing here may reach signing.
		"loadtest-gate": {[]string{"guard", "images", "frontend"}, "needs.guard.outputs.candidate == 'false'"},
		"upgrade-gate": {[]string{"guard", "images", "frontend", "cli-check"},
			base + " && needs.frontend.result == 'success' && needs.guard.outputs.candidate == 'false' && needs.cli-check.result == 'skipped'"},
		"candidate-loadtest-gate": {[]string{"guard", "images", "frontend", "candidate-intake", "cli-check"}, "needs.guard.outputs.candidate == 'true'"},
		"candidate-upgrade-gate": {[]string{"guard", "images", "frontend", "cli-check", "candidate-intake"},
			base + " && needs.frontend.result == 'success' && needs.guard.outputs.candidate == 'true' && needs.cli-check.result == 'success' && needs.candidate-intake.result == 'success'"},
		"cli": {[]string{"guard", "images", "loadtest-gate", "upgrade-gate", "verify-signatures", "release-indexes", "cli-package", "cli-check", "candidate-verdict"},
			base + " && needs.verify-signatures.result == 'success' && needs.release-indexes.result == 'success' && " +
				"((needs.guard.outputs.candidate == 'false' && " + ordGate + " && " + ordSkip + ") || " +
				"(needs.guard.outputs.candidate == 'true' && " + candOK + "))"},
		"npm-packages": {[]string{"guard", "loadtest-gate", "upgrade-gate", "verify-signatures", "release-indexes", "candidate-verdict"}, ordPub},
		"nuget":        {[]string{"guard", "loadtest-gate", "upgrade-gate", "verify-signatures", "release-indexes", "candidate-verdict"}, ordPub},
	} {
		job := jobs[name]
		var deps []string
		if job.Needs.Decode(&deps) != nil || !slices.Equal(deps, route.needs) || job.Waiver != "" {
			t.Errorf("%s needs %v without a waiver, got %v", name, route.needs, deps)
		}
		if route.cond != "" {
			if got := strings.Join(strings.Fields(job.If), " "); got != route.cond {
				t.Errorf("%s unsafe skip/failure handling:\n got: %s\nwant: %s", name, got, route.cond)
			}
		} else if strings.HasPrefix(name, "cli-") && job.If != "needs.guard.outputs.candidate == 'true'" {
			t.Errorf("%s is not candidate-only", name)
		}
		// The conditions of the other jobs downstream of cli-check are checked by
		// TestCandidateSkipDoesNotSkipTheRelease.
	}
}

// A tag that is not a v2.0 candidate (v1.18.0-rc.N, v1.18.0, every ordinary
// release) must schedule exactly the gates it always did, and they must not
// wait for signing or for any candidate-only job: a job skipped by its `if`
// still waits for every job it needs, so one extra need on the ordinary gates
// delays their start behind the whole signing chain.
func TestOrdinaryGatesDoNotWaitForCandidateWork(t *testing.T) {
	jobs := releaseJobs(t, "release")
	closure := func(root string) map[string]bool {
		seen := map[string]bool{}
		var walk func(string)
		walk = func(name string) {
			for _, dep := range jobNeeds(t, name, jobs[name]) {
				if !seen[dep] {
					seen[dep] = true
					walk(dep)
				}
			}
		}
		walk(root)
		return seen
	}
	for _, gate := range []string{"loadtest-gate", "upgrade-gate"} {
		seen := closure(gate)
		for dep := range seen {
			if dep == "verify-signatures" || dep == "sign" || strings.HasPrefix(dep, "candidate-") {
				t.Errorf("%s transitively waits for %s on an ordinary tag", gate, dep)
			}
		}
		for _, dep := range []string{"guard", "images", "frontend"} {
			if !seen[dep] {
				t.Errorf("%s lost its need on %s", gate, dep)
			}
		}
		if _, ok := jobs[gate].With["artifact_session"]; ok {
			t.Errorf("%s passes a candidate session on the ordinary path", gate)
		}
	}
	// The candidate gates are the ones that wait for intake, and only they get a session.
	for _, gate := range []string{"candidate-loadtest-gate", "candidate-upgrade-gate"} {
		if !closure(gate)["candidate-intake"] || jobs[gate].With["artifact_session"] != "${{ needs.candidate-intake.outputs.session }}" {
			t.Errorf("%s must wait for candidate-intake and carry its session", gate)
		}
	}
	// Every candidate-* job is candidate-only.
	for name, job := range jobs {
		if strings.HasPrefix(name, "candidate-") && !strings.Contains(job.If, "needs.guard.outputs.candidate == 'true'") {
			t.Errorf("%s is not candidate-only: %q", name, job.If)
		}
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
		switch name {
		case "cli", "upgrade-gate", "npm-packages", "nuget":
			continue // their candidate routing is checked in full by TestCandidateRouting
		}
		if strings.HasPrefix(name, "candidate-") {
			continue // candidate-only by TestOrdinaryGatesDoNotWaitForCandidateWork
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
		"cli-package":            {"contents": "read"},
		"cli-attest":             {"contents": "read", "id-token": "write", "attestations": "write"},
		"cli-check":              {"contents": "read", "attestations": "read"},
		"upgrade-gate":           {"contents": "read", "pull-requests": "read", "actions": "read", "attestations": "read"},
		"candidate-upgrade-gate": {"contents": "read", "pull-requests": "read", "actions": "read", "attestations": "read"},
		"cli":                    {"contents": "write"},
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
			if strings.Contains(s.Run, "hack/stamped-candidate.sh upgrade up up\n") {
				phases = append(phases, "up")
			}
			if strings.Contains(s.Run, "hack/stamped-candidate.sh upgrade claims-complete ranwhat\n") {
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

// GitHub refuses the whole release run when a called workflow's job asks for a
// permission its caller does not hold, and it refuses before any job starts.
// The ordinary caller is checked too: it calls the same jobs.
func TestUpgradeGateCallersHoldEveryPermission(t *testing.T) {
	callers := releaseJobs(t, "release")
	for id, job := range releaseJobs(t, "upgrade-gate") {
		for _, caller := range []string{"upgrade-gate", "candidate-upgrade-gate"} {
			for scope, want := range job.Permissions {
				if got := callers[caller].Permissions[scope]; got != want && got != "write" {
					t.Errorf("%s asks for %s: %s but %s grants %q", id, scope, want, caller, got)
				}
			}
		}
	}
}

// The claims qualification runs in the claims job of a candidate run and
// nowhere else, before the job's own cluster, and the drill's claims phase
// reads its verdict. An ordinary run keeps its steps and its time budgets.
func TestClaimsQualificationIsCandidateOnly(t *testing.T) {
	jobs := releaseJobs(t, "upgrade-gate")
	const only = "github.job == 'claims' && inputs.candidate"
	for _, name := range []string{"drill", "claims"} {
		var order []string
		for _, s := range jobs[name].Steps {
			candidate := strings.Contains(s.Run, "claim-bridge-qualification.py") || strings.Contains(s.Run, "DC_CLAIMS_RC_VERDICT") ||
				strings.HasPrefix(s.Uses, "sigstore/") || strings.HasPrefix(s.Uses, "oras-project/") ||
				strings.HasPrefix(s.With["name"], "cli-candidate-provenance") || strings.HasPrefix(s.With["name"], "claims-rc-")
			if candidate && (strings.TrimPrefix(s.If, "always() && ") != only || s.Waiver != "") {
				t.Errorf("%s: a claims qualification step runs when %q, waiver %q", name, s.If, s.Waiver)
			}
			switch {
			case strings.Contains(s.Run, "claim-bridge-qualification.py run"):
				if !strings.Contains(s.Run, "set -euo pipefail") || !strings.Contains(s.Run, `.enforced==true`) {
					t.Errorf("%s: the qualification step does not check its verdict", name)
				}
				order = append(order, "qualify")
			case strings.Contains(s.Run, "hack/stamped-candidate.sh upgrade up up\n"):
				order = append(order, "up")
			case strings.Contains(s.Run, "hack/stamped-candidate.sh upgrade claims claims"):
				order = append(order, "claims")
			}
		}
		if !slices.Equal(order, []string{"qualify", "up", "claims"}) {
			t.Errorf("%s: claims phases out of order: %v", name, order)
		}
	}
	for name, want := range map[string]string{
		"drill":  "${{ inputs.build == false && inputs.candidate == false && 90 || 120 }}",
		"claims": "${{ inputs.candidate && 300 || inputs.build == false && 90 || 120 }}",
	} {
		if jobs[name].Timeout != want {
			t.Errorf("%s budget changed: %s", name, jobs[name].Timeout)
		}
	}
	// The provenance bundle is found by name, so both ends must agree on it.
	var uploads, downloads []string
	for _, s := range releaseJobs(t, "release")["cli-attest"].Steps {
		if strings.HasPrefix(s.Uses, "actions/upload-artifact@") {
			uploads = append(uploads, s.With["name"])
		}
	}
	for _, s := range jobs["claims"].Steps {
		if strings.HasPrefix(s.Uses, "actions/download-artifact@") && strings.HasPrefix(s.With["name"], "cli-candidate-") {
			downloads = append(downloads, s.With["name"])
		}
	}
	if len(downloads) != 1 || !slices.Contains(uploads, downloads[0]) {
		t.Errorf("claims downloads %v, cli-attest uploads %v", downloads, uploads)
	}
}

func TestCandidateOffline(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hack")
	if err := os.MkdirAll(filepath.Join(dir, "lib"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"release-cli-candidate.sh", "release-cli-candidate-test.sh", "upgrade-rig.sh",
		"lib/sso-stub-idp.sh", "lib/instance-storage-receipt.sh", "lib/upgrade-v118.sh", "lib/bulk-change-roll.sh",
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
