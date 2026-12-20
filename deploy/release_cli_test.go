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
	Timeout                string `yaml:"timeout-minutes"`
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

func TestReleaseAcceptanceBoundaries(t *testing.T) {
	jobs := releaseJobs(t, "release")
	var final, restored, writer, verified bool
	for _, s := range jobs["guard"].Steps {
		if s.If == "github.ref_name == 'v2.0.0'" && s.Waiver == "" && s.Env["GH_TOKEN"] == "${{ github.token }}" &&
			strings.Contains(s.Run, `go run ./internal/candidateverdict final "$GITHUB_SHA"`) {
			final = true
		}
	}
	if !final {
		t.Error("final release can bypass exact-commit candidate acceptance")
	}
	for _, s := range jobs["chart-package"].Steps {
		if strings.HasPrefix(s.Uses, "actions/download-artifact@") && s.If == "needs.guard.outputs.candidate == 'true' && github.run_attempt > 1" &&
			s.With["pattern"] == "chart-package-${{ matrix.item.artifact }}" && s.With["path"] == "${{ runner.temp }}/chart" && s.With["merge-multiple"] == "true" {
			restored = true
		}
		if strings.Contains(s.Run, "helm package") && (!restored || !strings.Contains(s.Run, `-s "$RUNNER_TEMP/chart/${chart}-${chart_version}.tgz"`)) {
			t.Error("candidate rerun repackages the chart")
		}
	}
	if !restored {
		t.Error("no retained chart lookup")
	}
	for _, s := range jobs["images"].Steps {
		if strings.Contains(s.Run, "matrix.module") {
			t.Error("image module interpolated into shell source")
		}
	}
	if jobs["candidate-rigs"].Permissions["attestations"] != "" || jobs["candidate-refusal"].Permissions["attestations"] != "read" {
		t.Error("only the refusal rig needs attestations")
	}
	for _, s := range jobs["verify-signatures"].Steps {
		if s.ID == "session" && strings.Contains(s.Run, "ref-device-management/ref.txt") && strings.Contains(s.If, "steps.verify.outcome == 'success'") {
			verified = true
		}
	}
	for _, s := range releaseJobs(t, "bulk-change-nightly")["measure"].Steps {
		if s.Env["WRITER_REF"] == "${{ inputs.writer_ref }}" &&
			s.Env["BRIDGE_WRITER_REF"] == "${{ inputs.bridge_writer_ref }}" &&
			strings.Contains(s.Run, "F6L_WRITER_REF=") && strings.Contains(s.Run, "F6L_BRIDGE_WRITER_REF=") {
			writer = true
		}
	}
	nightly := jobs["candidate-bulk-nightly"].With
	f6l := releaseSource(t, "hack/bulk-change-f6l.sh")
	if !verified || !writer || nightly["writer_ref"] != "${{ needs.verify-signatures.outputs.writer_ref }}" ||
		nightly["bridge_writer_ref"] != "${{ needs.candidate-intake.outputs.bridge_writer_ref }}" ||
		!strings.Contains(f6l, "writer \"${F6L_WRITER_REF:?}\" \"$F6L_IMAGE_DIGEST\"") ||
		!strings.Contains(f6l, "writer \"${F6L_BRIDGE_WRITER_REF:?}\" \"$F6L_PREVIOUS_DIGEST\"") {
		t.Error("F6L accepts a fixture's unverified digest")
	}
}

func TestHarborPulseCandidateBudget(t *testing.T) {
	rig := releaseSource(t, "hack/stamped-candidate-rig.sh")
	timeout := releaseJobs(t, "release")["candidate-rigs"].Timeout
	const allControls = "DC_HPRIG_CONTROLS=all"
	const fullBudget = "${{ (matrix.phase == 'harborpulse' || matrix.phase == 'snapshot-roll') && 360 || 150 }}"
	for _, tc := range []struct {
		name, timeout, rig string
		want               bool
	}{
		{"full qualification", timeout, rig, true},
		{"old timeout", "150", rig, false},
		{"clean day only", timeout, strings.Replace(rig, allControls, "DC_HPRIG_CONTROLS=none", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.timeout == fullBudget &&
				strings.Contains(tc.rig, allControls+" DC_HPRIG_BATCH=4 bash hack/harborpulse-rig.sh all")
			if got != tc.want {
				t.Fatalf("HarborPulse timeout or control plan: accepted=%t, want %t", got, tc.want)
			}
		})
	}
}

func TestProviderConsoleBlocksReceiptWhileCLIInstallIsUnavailable(t *testing.T) {
	const blocker = "dcctl fleet-manager install cannot configure or deploy the provider console"
	const run = `kind() { [[ "$*" == 'get clusters' ]]; }
git() { [[ "$*" == 'rev-parse HEAD' ]] && printf '%s\n' "$GITHUB_SHA"; }
export -f kind git
export DC_UPGRADE_CANDIDATE=1 DC_TARGET_CLI="$BASH" DC_BASELINE_CLI="$BASH"
export GITHUB_RUN_ID=1 GITHUB_RUN_ATTEMPT=1 GITHUB_REF_NAME=v2.0.0-rc.1
export GITHUB_SHA=0123456789012345678901234567890123456789
bash "$1" provider-console
`
	rig := releaseSource(t, "hack/stamped-candidate-rig.sh")
	for _, tc := range []struct {
		name, source string
		blocked      bool
	}{
		{"customer install unavailable", rig, true},
		{"false green", strings.Replace(rig, "qualified\" >&2\n    exit 1", "qualified\" >&2\n    :", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			script := filepath.Join(dir, "rig.sh")
			if err := os.WriteFile(script, []byte(tc.source), 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "bash", "-c", run, "provider-console-fixture", filepath.ToSlash(script))
			cmd.Dir = ".."
			cmd.Env = append(os.Environ(), "RUNNER_TEMP="+filepath.ToSlash(dir))
			out, err := cmd.CombinedOutput()
			_, receipt := os.Stat(filepath.Join(dir, "rc-receipts", "provider-console.receipt"))
			blocked := err != nil && strings.Contains(string(out), blocker) && os.IsNotExist(receipt)
			if blocked != tc.blocked || (!tc.blocked && (err != nil || receipt != nil)) {
				t.Fatalf("provider console result: %v, receipt: %v, output: %s", err, receipt, out)
			}
		})
	}
}

func TestCandidateWriter(t *testing.T) {
	const fixture = `
docker() {
  [[ "$*" == "buildx imagetools inspect --raw $REF" ]] || return 1
  printf '{"manifests":[{"platform":{"os":"linux","architecture":"amd64"},"digest":"%s"}]}\n' "$CHILD"
}
export -f docker
bash ../hack/stamped-candidate.sh writer "$REF" "$DIGEST"
`
	index, child := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	ref := "ghcr.io/devicechain-io/device-management@" + index
	for _, tc := range []struct {
		ref, digest string
		want        bool
	}{
		{ref, index, true},
		{ref, child, true},
		{ref, "sha256:" + strings.Repeat("c", 64), false},
		{"", child, false},
		{"other/writer@" + index, index, false},
	} {
		cmd := exec.CommandContext(t.Context(), "bash", "-ec", fixture)
		cmd.Env = append(os.Environ(), "REF="+tc.ref, "DIGEST="+tc.digest, "CHILD="+child)
		if log, err := cmd.CombinedOutput(); (err == nil) != tc.want {
			t.Errorf("writer %q runtime %q: %v %s", tc.ref, tc.digest, err, log)
		}
	}
}

func TestChartRerun(t *testing.T) {
	for _, step := range releaseJobs(t, "release")["chart-package"].Steps {
		if !strings.Contains(step.Run, "helm package") {
			continue
		}
		for _, chart := range []string{"devicechain", "devicechain-fleet"} {
			dir := t.TempDir()
			cmd := exec.CommandContext(t.Context(), "bash", "-ec", `
mkdir "$RUNNER_TEMP/chart"
echo original > "$RUNNER_TEMP/chart/${CHART_PATH#charts/}-${VERSION#v}.tgz"
helm() { exit 1; }
`+step.Run)
			cmd.Env = append(os.Environ(), "CHART_PATH=charts/"+chart, "VERSION=v2.0.0-rc.1",
				"CANDIDATE=true", "GITHUB_RUN_ATTEMPT=2", "RUNNER_TEMP="+filepath.ToSlash(dir))
			if log, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("repackaged %s: %v %s", chart, err, log)
			}
		}
		return
	}
	t.Fatal("no chart packaging step")
}

func TestCandidateRouting(t *testing.T) {
	jobs := releaseJobs(t, "release")
	// The release-tag script's valid and invalid inputs are replayed by
	// hack/stamped-candidate-selftest.py before the workflow runs any build.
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
			if dep == "candidate-verdict" {
				want += " && ((needs.guard.outputs.candidate == 'false' && needs.candidate-verdict.result == 'skipped') || " +
					"(needs.guard.outputs.candidate == 'true' && needs.candidate-verdict.result == 'success'))"
				continue
			}
			want += " && needs." + dep + ".result == 'success'"
		}
		if name == "edge-agent" || name == "simulator" {
			want = strings.Replace(want, "needs.loadtest-gate.result == 'success'", "(needs.loadtest-gate.result == 'success' || needs.guard.outputs.candidate == 'true')", 1)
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
		"upgrade-gate":           {"contents": "read", "pull-requests": "read", "actions": "read"},
		"candidate-upgrade-gate": {"contents": "read", "pull-requests": "read", "actions": "read"},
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
