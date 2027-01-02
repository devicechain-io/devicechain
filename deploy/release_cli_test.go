// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package assets

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	ID, Name, If, Run, Uses string
	With, Env               map[string]string
	Waiver                  string `yaml:"continue-on-error"`
	WorkingDirectory        string `yaml:"working-directory"`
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
		t.Error("only the refusal and claims rigs need attestations")
	}
	claims := jobs["candidate-claims"]
	if len(claims.Permissions) != 2 || claims.Permissions["contents"] != "read" || claims.Permissions["attestations"] != "read" {
		t.Errorf("the claims rig may only read contents and attestations: %v", claims.Permissions)
	}
	tokens := 0
	for _, s := range claims.Steps {
		if s.Waiver != "" {
			t.Errorf("a claims step may fail unnoticed: %s %s", s.Uses, s.Run)
		}
		if strings.Contains(s.Env["GH_TOKEN"], "env.PHASE == 'claims-qualification' && github.token || ''") {
			tokens++
		}
	}
	if tokens != 1 {
		t.Errorf("the claims token is on %d steps, want 1", tokens)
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
	f6l := releaseSource(t, "hack/bulk-change-f6l.sh")
	if !verified || !writer ||
		!strings.Contains(f6l, "writer \"${F6L_WRITER_REF:?}\" \"$F6L_IMAGE_DIGEST\"") ||
		!strings.Contains(f6l, "writer \"${F6L_BRIDGE_WRITER_REF:?}\" \"$F6L_PREVIOUS_DIGEST\"") {
		t.Error("F6L accepts a fixture's unverified digest")
	}
}

func TestHarborPulseCandidateBudget(t *testing.T) {
	rig := releaseSource(t, "hack/stamped-candidate-rig.sh")
	timeout := releaseJobs(t, "release")["candidate-rigs"].Timeout
	const allControls = "DC_HPRIG_CONTROLS=all"
	const fullBudget = "${{ startsWith(matrix.phase, 'harborpulse') && 360 || 150 }}"
	for _, tc := range []struct {
		name, timeout, rig string
		want               bool
	}{
		{"full qualification", timeout, rig, true},
		{"old timeout", "150", rig, false},
		{"clean day only", timeout, strings.Replace(rig, allControls, "DC_HPRIG_CONTROLS=none", 1), false},
		{"one half twice", timeout, strings.Replace(rig, "harborpulse 2/2", "harborpulse 1/2", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.timeout == fullBudget &&
				strings.Contains(tc.rig, "\n  harborpulse) harborpulse 1/2 ;;\n  harborpulse-2) harborpulse 2/2 ;;\n") &&
				strings.Contains(tc.rig, `DC_HPRIG_PART="$1" `+allControls+" DC_HPRIG_BATCH=4 bash hack/harborpulse-rig.sh all")
			if got != tc.want {
				t.Fatalf("HarborPulse timeout or control plan: accepted=%t, want %t", got, tc.want)
			}
		})
	}
}

// The provider-console receipt is written only when the rig's companion proves a full run of
// this candidate: this session, this archive and manifest, every check and judge passed, every
// planted control rejected, every image the release pins. The real receipt filter judges each
// companion below; the mutants show the cases can tell a gate that stopped judging.
func TestProviderConsoleReceiptNeedsAFullRun(t *testing.T) {
	const sha = "0123456789012345678901234567890123456789"
	const session = "1.1 v2.0.0-rc.1 " + sha
	var index, child, archive = "sha256:" + strings.Repeat("b0", 32), "sha256:" + strings.Repeat("c1", 32), strings.Repeat("d2", 32)
	repos := []string{"dc-nats-server", "fleet-provider", "frontend", "operator", "user-management"}
	refs := map[string]string{}
	for _, r := range repos {
		refs[r] = "ghcr.io/devicechain-io/" + r + "@" + index
	}
	all := func(status string, names ...string) map[string]string {
		m := map[string]string{}
		for _, n := range names {
			m[n] = status
		}
		return m
	}
	companion := func() map[string]any {
		images := map[string]any{}
		for _, r := range repos {
			images[r] = map[string]string{"index": index, "platform": child, "runtime": child}
		}
		return map[string]any{"session": session, "archive": "sha256:" + archive, "manifest": index, "retries": 0,
			"checks": all("passed", "networkPolicy", "backendTLS", "ordinary", "interrupt", "retry", "publication"),
			"judges": all("passed", "exposure", "certificates", "signin", "isolation", "revocation", "observer", "databases", "clusters"),
			"controls": all("rejected", "early-console", "early-issuer", "wrong-leaf", "bad-callback", "extra-grant",
				"surviving-grant", "changed-spec", "skip-empty", "owner-login", "missing-bundle"),
			"images": images}
	}
	with := func(edit func(m map[string]any)) map[string]any {
		m := companion()
		edit(m)
		return m
	}
	skipped := func(group, name string) map[string]any {
		return with(func(m map[string]any) { m[group].(map[string]string)[name] = "skipped" })
	}
	const run = `git() { [[ "$*" == 'rev-parse HEAD' ]] && printf '%s\n' "$GITHUB_SHA"; }
export -f git
export DC_UPGRADE_CANDIDATE=1 DC_TARGET_CLI="$BASH" DC_RIG_STAMPED_CLI="$BASH" PROVIDER_SESSION="$SESSION"
export GITHUB_RUN_ID=1 GITHUB_RUN_ATTEMPT=1 GITHUB_REF_NAME=v2.0.0-rc.1
bash hack/stamped-candidate.sh provider-console
`
	real := releaseSource(t, "hack/stamped-candidate.sh")
	noFilter := regexp.MustCompile(`(?s)    jq -es -L hack/lib.*?>/dev/null\n`).ReplaceAllString(real, "")
	if noFilter == real {
		t.Fatal("the receipt filter call was not found in stamped-candidate.sh")
	}
	for _, tc := range []struct {
		name      string
		script    string
		companion map[string]any // nil: the rig writes none
		rigExit   string
		preset    bool
		receipt   bool
	}{
		{"full run", real, companion(), "0", false, true},
		{"no companion", real, nil, "0", false, false},
		{"rig failed", real, companion(), "1", false, false},
		{"companion left by an earlier run", real, companion(), "0", true, false},
		{"another session", real, with(func(m map[string]any) { m["session"] = "1.1 v2.0.0-rc.1 " + strings.Repeat("a", 40) }), "0", false, false},
		{"another archive", real, with(func(m map[string]any) { m["archive"] = "sha256:" + strings.Repeat("e", 64) }), "0", false, false},
		{"another manifest", real, with(func(m map[string]any) { m["manifest"] = "sha256:" + strings.Repeat("e", 64) }), "0", false, false},
		{"a control missing", real, with(func(m map[string]any) { delete(m["controls"].(map[string]string), "skip-empty") }), "0", false, false},
		{"a control skipped", real, skipped("controls", "wrong-leaf"), "0", false, false},
		{"a judge skipped", real, skipped("judges", "databases"), "0", false, false},
		{"the cluster stage skipped", real, skipped("judges", "clusters"), "0", false, false},
		{"a cluster control missing", real, with(func(m map[string]any) { delete(m["controls"].(map[string]string), "missing-bundle") }), "0", false, false},
		{"a check skipped", real, skipped("checks", "publication"), "0", false, false},
		{"an image missing", real, with(func(m map[string]any) { delete(m["images"].(map[string]any), "frontend") }), "0", false, false},
		{"an extra key", real, with(func(m map[string]any) { m["cookie"] = "private" }), "0", false, false},
		// The same bad companions through a gate that stopped judging: the receipt appears.
		{"mutant: no filter, another session", noFilter, with(func(m map[string]any) { m["session"] = "x" }), "0", false, true},
		{"mutant: no filter, a control skipped", noFilter, skipped("controls", "early-console"), "0", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			slash := filepath.ToSlash(dir)
			for name, content := range map[string]string{
				"hack/stamped-candidate.sh":             tc.script,
				"hack/lib/provider-console-receipt.jq":  releaseSource(t, "hack/lib/provider-console-receipt.jq"),
				"hack/lib/provider-console-evidence.jq": releaseSource(t, "hack/lib/provider-console-evidence.jq"),
				"hack/provider-console-rig.sh":          "[[ -z \"$FAKE_COMPANION\" ]] || cp \"$FAKE_COMPANION\" \"$RUNNER_TEMP/provider-console.json\"\nexit \"$FAKE_EXIT\"\n",
			} {
				path := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			runner := filepath.Join(dir, "runner")
			if err := os.Mkdir(runner, 0700); err != nil {
				t.Fatal(err)
			}
			fake := ""
			if tc.companion != nil {
				raw, err := json.Marshal(tc.companion)
				if err != nil {
					t.Fatal(err)
				}
				fake = filepath.Join(dir, "fake-companion.json")
				if err := os.WriteFile(fake, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.preset {
				if err := os.WriteFile(filepath.Join(runner, "provider-console.json"), []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			refsJSON, _ := json.Marshal(refs)
			cmd := exec.CommandContext(t.Context(), "bash", "-c", run)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "RUNNER_TEMP="+filepath.ToSlash(runner), "SESSION="+session, "GITHUB_SHA="+sha,
				"FAKE_COMPANION="+filepath.ToSlash(fake), "FAKE_EXIT="+tc.rigExit, "PROVIDER_ARCHIVE_SHA="+archive,
				"PROVIDER_MANIFEST="+index, "PROVIDER_REFS="+string(refsJSON))
			out, err := cmd.CombinedOutput()
			receipt, rerr := os.ReadFile(filepath.Join(runner, "rc-receipts", "provider-console.receipt"))
			got := rerr == nil
			if got != tc.receipt || (got && err != nil) || (!got && err == nil) {
				t.Fatalf("receipt written=%t (want %t), exit err=%v\n%s%s", got, tc.receipt, err, receipt, out)
			}
			if got {
				sum := sha256.Sum256(mustRead(t, filepath.Join(runner, "provider-console.json")))
				want := session + " provider-console passed sha256:" + hex.EncodeToString(sum[:]) + "\n"
				if string(receipt) != want {
					t.Fatalf("receipt %q does not name its companion by digest, want %q", receipt, want)
				}
			}
			_ = slash
		})
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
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

func TestDocsVersionWindowCI(t *testing.T) {
	for _, step := range releaseJobs(t, "ci")["docs"].Steps {
		if step.If == "" && step.Run == "node --test docs/scripts/version-window.test.mjs" {
			return
		}
	}
	t.Fatal("docs CI must run the version window tests")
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
		"cli-package:release --clean --skip=publish --release-notes=${{ runner.temp }}/release-notes.md",
		"cli:build --clean --single-target", "cli:release --clean --release-notes=${{ runner.temp }}/release-notes.md",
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

// Most release steps never run on a pull request. A path that is wrong for the step's own directory
// would show up only after the tag.
func TestReleaseStepsNameFilesThatExist(t *testing.T) {
	path := regexp.MustCompile(`(?:\.\./)*\bhack/[\w./-]*\w`)
	checked := 0
	for id, job := range releaseJobs(t, "release") {
		for _, s := range job.Steps {
			if strings.Contains(s.WorkingDirectory, "${{") {
				continue // known only when it runs
			}
			for _, line := range strings.Split(s.Run, "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "#") || strings.Contains(line, "echo ") || strings.Contains(line, "cd ") {
					continue
				}
				for _, name := range path.FindAllString(line, -1) {
					checked++
					if _, err := os.Stat(filepath.Join("..", s.WorkingDirectory, name)); err != nil {
						t.Errorf("%s, step %q: %v", id, s.Name, err)
					}
				}
			}
		}
	}
	if checked < 20 {
		t.Fatalf("only %d paths found; the test no longer reads the steps", checked)
	}
}

func TestCandidateOffline(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hack")
	if err := os.MkdirAll(filepath.Join(dir, "lib"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"release-cli-candidate.sh", "release-cli-candidate-test.sh", "upgrade-rig.sh",
		"lib/sso-stub-idp.sh", "lib/rig-registry.sh", "lib/instance-storage-receipt.sh", "lib/upgrade-v118.sh", "lib/upgrade-v20.sh", "lib/bulk-change-roll.sh", "lib/upgrade-image.jq",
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
