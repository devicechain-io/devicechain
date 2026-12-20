// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replaymanifest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The gates in these workflows are shell scripts, and what decides whether a refusal stops the
// job is how the script runs, not what its text contains: `# exit 1` reads like a refusal and
// lets the job carry on. So the scripts are RUN here, as the runner runs a step (bash -e), with
// the GitHub API answered by a stub gh, and judged by their exit status.

// stepBash is the bash the scripts run under. On Windows `bash` on PATH may be WSL's, which
// sees neither these paths nor this environment, so it is used only when named by DC_TEST_BASH
// (Git Bash, for instance); CI runs these on Linux.
func stepBash(t *testing.T) string {
	t.Helper()
	if b := os.Getenv("DC_TEST_BASH"); b != "" {
		return b
	}
	if runtime.GOOS == "windows" {
		t.Skip("set DC_TEST_BASH to a Git Bash to run the workflow scripts on Windows; CI runs them on Linux")
	}
	b, err := exec.LookPath("bash")
	require.NoError(t, err, "the workflow scripts need bash")
	_, err = exec.LookPath("jq")
	require.NoError(t, err, "the workflow scripts need jq")
	return b
}

// stubGH answers `gh api <path> [--jq <filter>]` from <dir>/<path with / as _>.json, and a path
// it has no file for as gh does a 404: an error and a non-zero exit.
const stubGH = `#!/usr/bin/env bash
set -euo pipefail
[ "$1" = api ] || { echo "stub gh: unexpected: $*" >&2; exit 2; }
path="$2"; shift 2
filter=""
while [ $# -gt 0 ]; do
  case "$1" in
    --jq) filter="$2"; shift 2 ;;
    *) echo "stub gh: unexpected flag $1" >&2; exit 2 ;;
  esac
done
f="$GH_STUB/$(printf %s "$path" | tr / _).json"
[ -f "$f" ] || { echo "gh: Not Found (HTTP 404)" >&2; exit 1; }
if [ -n "$filter" ]; then jq -r "$filter" "$f"; else cat "$f"; fi
`

// runStep runs script in dir with env, a stub gh first on PATH answering from api (path to
// JSON value), and GITHUB_STEP_SUMMARY set; it returns the exit status and combined output.
func runStep(t *testing.T, script, dir string, env map[string]string, api map[string]any) (int, string) {
	t.Helper()
	bash := stepBash(t)
	tmp := t.TempDir()
	stubs := filepath.Join(tmp, "api")
	bin := filepath.Join(tmp, "bin")
	require.NoError(t, os.MkdirAll(stubs, 0o755))
	require.NoError(t, os.MkdirAll(bin, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte(stubGH), 0o755))
	for path, v := range api {
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(stubs, strings.ReplaceAll(path, "/", "_")+".json"), raw, 0o644))
	}
	file := filepath.Join(tmp, "step.sh")
	require.NoError(t, os.WriteFile(file, []byte(script), 0o644))

	cmd := exec.Command(bash, "-e", filepath.ToSlash(file))
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GH_STUB="+filepath.ToSlash(stubs),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GITHUB_STEP_SUMMARY="+filepath.ToSlash(filepath.Join(tmp, "summary.md")),
	)
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), string(out)
	}
	require.NoError(t, err, "running the step")
	return 0, string(out)
}

// requireStepRuns: a step that gates is not skippable, so no condition can leave it out (a
// re-run attempt, for instance), and its refusal stops the job: no step after it carries a
// status-check function that runs it once an earlier step has failed. Without the second half,
// an `if: always()` on the step that signs or publishes would act on bytes the gate refused.
func requireStepRuns(t *testing.T, j job, i int) {
	t.Helper()
	if j.If != "" {
		require.Equal(t, everyNeedSucceeded(j), strings.Join(strings.Fields(j.If), " "),
			"a condition on the job can leave out its gate")
	}
	for _, s := range j.Steps[:i+1] {
		if s.Uses == "./.github/actions/stamped-publication" || (strings.HasPrefix(s.Uses, "actions/checkout@") && s.If != "") {
			// The conditional steps allowed before a gate (the checkout that fetches the action, and the action): it demands a stamped verdict on a
			// candidate and on the final tag, and by design does nothing on an ordinary release.
			require.Equal(t, "needs.guard.outputs.candidate == 'true' || github.ref_name == 'v2.0.0'", s.If)
			require.Nil(t, s.ContinueOnError, "the stamp check can fail and the job carry on")
			continue
		}
		require.Empty(t, s.If, "a condition on step %q can leave out the gate", s.Name)
		require.Nil(t, s.ContinueOnError, "step %q can fail and the job carry on", s.Name)
	}
	for _, s := range j.Steps[i+1:] {
		require.False(t, runsAfterFailure(s.If), "step %q (if: %s) runs after the gate refused", s.Name, s.If)
	}
}

// everyNeedSucceeded is the one job condition a gate may carry: run unless the run was
// cancelled, and only when every direct need succeeded. It is the implied success() check
// written out, which a job downstream of a job skipped by design needs, because GitHub skips a
// job with the implied check whenever any job upstream of it was skipped.
func everyNeedSucceeded(j job) string {
	var needs []string
	switch n := j.Needs.(type) {
	case string:
		needs = []string{n}
	case []any:
		for _, v := range n {
			s, _ := v.(string)
			needs = append(needs, s)
		}
	}
	if len(needs) == 0 {
		return "a job with no needs takes no condition"
	}
	cond := "!cancelled()"
	candidate := false
	for _, n := range needs {
		if n == "candidate-verdict" {
			// Present only on a v2.0.0 candidate: skipped by design on the ordinary path, and
			// required to have succeeded on a candidate.
			candidate = true
			continue
		}
		cond += " && needs." + n + ".result == 'success'"
	}
	if candidate {
		cond += " && ((needs.guard.outputs.candidate == 'false' && needs.candidate-verdict.result == 'skipped') ||" +
			" (needs.guard.outputs.candidate == 'true' && needs.candidate-verdict.result == 'success'))"
	}
	return cond
}

// runsAfterFailure reports whether a step condition may run the step after an earlier step
// failed. A condition with no status-check function implies success(); any status-check
// function in it replaces that implied check, so the condition then decides alone:
// always(), failure(), cancelled() and !cancelled() run after a failure, and so does
// !success(). Only a bare success() is known not to, so every other condition that names a
// status-check function is reported, rather than parsed.
func runsAfterFailure(cond string) bool {
	c := strings.ToLower(strings.Join(strings.Fields(cond), ""))
	if strings.HasPrefix(c, "${{") && strings.HasSuffix(c, "}}") {
		c = strings.TrimSuffix(strings.TrimPrefix(c, "${{"), "}}")
	}
	if c == "success()" {
		return false
	}
	for _, f := range []string{"always(", "failure(", "cancelled(", "success("} {
		if strings.Contains(c, f) {
			return true
		}
	}
	return false
}

func TestRequireStepRunsCatchesALaterStepThatRunsAfterFailure(t *testing.T) {
	for _, c := range []struct {
		cond string
		runs bool
	}{
		{"", false}, {"success()", false}, {"${{ success() }}", false}, {"github.event_name == 'push'", false},
		{"always()", true}, {"${{ always() }}", true}, {"failure()", true},
		{"!cancelled()", true}, {"cancelled()", true}, {"success() || failure()", true}, {"Always ( )", true},
		{"!success()", true}, {"${{ !success() }}", true}, {"success() || true", true},
	} {
		require.Equal(t, c.runs, runsAfterFailure(c.cond), "if: %q", c.cond)
	}
}

// The approval's gate step, run against every way its environment or its run's review record
// can be wrong. Each refusal is told apart by its own message, so a case cannot pass on another
// check's failure; the good case is the control.
func TestApprovalGateRefusesWhatItShould(t *testing.T) {
	w := readWorkflow(t, ApprovalWorkflow)
	approve := w.Jobs["approve"]
	gate := approve.Steps[0]
	requireStepRuns(t, approve, 0)

	const repo, runID = "acme/devicechain", "4242"
	envPath := "repos/" + repo + "/environments/" + ApprovalEnvironment
	recordPath := "repos/" + repo + "/actions/runs/" + runID + "/approvals"
	approval := func(login, env, state string) map[string]any {
		return map[string]any{"state": state, "comment": "", "user": map[string]any{"login": login},
			"environments": []any{map[string]any{"name": env}}}
	}
	good := func() (map[string]any, string) {
		return map[string]any{
			envPath: map[string]any{
				"can_admins_bypass": false,
				"protection_rules": []any{map[string]any{"type": "required_reviewers", "reviewers": []any{
					map[string]any{"type": "User", "reviewer": map[string]any{"login": "maintainer"}},
				}}},
				"deployment_branch_policy": map[string]any{"custom_branch_policies": true},
			},
			envPath + "/deployment-branch-policies": map[string]any{"branch_policies": []any{
				map[string]any{"type": "tag", "name": "v*"},
			}},
			recordPath: []any{approval("maintainer", ApprovalEnvironment, "approved")},
		}, "1"
	}
	env := func(m map[string]any) map[string]any { return m[envPath].(map[string]any) }

	for _, c := range []struct {
		name   string
		mutate func(api map[string]any) string // returns the run attempt
		refuse string                          // "" = passes
	}{
		{"control: a reviewed attempt in a gate configured as required", func(map[string]any) string { return "1" }, ""},
		{"the environment cannot be read", func(api map[string]any) string { delete(api, envPath); return "1" }, "cannot be read"},
		{"no required reviewer", func(api map[string]any) string {
			env(api)["protection_rules"] = []any{}
			return "1"
		}, "has no required reviewer"},
		{"administrators may bypass", func(api map[string]any) string {
			env(api)["can_admins_bypass"] = true
			return "1"
		}, "lets administrators bypass"},
		{"the bypass setting is not reported", func(api map[string]any) string {
			delete(env(api), "can_admins_bypass")
			return "1"
		}, "lets administrators bypass"},
		{"deployments not limited to chosen refs", func(api map[string]any) string {
			env(api)["deployment_branch_policy"] = nil
			return "1"
		}, "does not limit its deployments"},
		{"a branch admitted beside the tags", func(api map[string]any) string {
			api[envPath+"/deployment-branch-policies"] = map[string]any{"branch_policies": []any{
				map[string]any{"type": "tag", "name": "v*"}, map[string]any{"type": "branch", "name": "main"},
			}}
			return "1"
		}, "not exactly the tags v*"},
		{"the review record cannot be read", func(api map[string]any) string { delete(api, recordPath); return "1" }, "review record cannot be read"},
		{"no review: admitted by a bypass", func(api map[string]any) string { api[recordPath] = []any{}; return "1" }, "was not admitted by a review"},
		{"approved by someone not a required reviewer", func(api map[string]any) string {
			api[recordPath] = []any{approval("admin", ApprovalEnvironment, "approved")}
			return "1"
		}, "was not admitted by a review"},
		{"approved for another environment", func(api map[string]any) string {
			api[recordPath] = []any{approval("maintainer", "staging", "approved")}
			return "1"
		}, "was not admitted by a review"},
		{"rejected", func(api map[string]any) string {
			api[recordPath] = []any{approval("maintainer", ApprovalEnvironment, "rejected")}
			return "1"
		}, "was not admitted by a review"},
		{"a re-run admitted on the first attempt's approval", func(map[string]any) string { return "2" }, "was not admitted by a review"},
		{"a team as the required reviewer", func(api map[string]any) string {
			env(api)["protection_rules"] = []any{map[string]any{"type": "required_reviewers", "reviewers": []any{
				map[string]any{"type": "Team", "reviewer": map[string]any{"slug": "release"}},
			}}}
			return "1"
		}, "names Team:release as a required reviewer"},
		{"a team beside the individual reviewer", func(api map[string]any) string {
			rules := env(api)["protection_rules"].([]any)
			rule := rules[0].(map[string]any)
			rule["reviewers"] = append(rule["reviewers"].([]any),
				map[string]any{"type": "Team", "reviewer": map[string]any{"slug": "release"}})
			return "1"
		}, "names Team:release as a required reviewer"},
		{"the required reviewer replaced since an approved earlier attempt", func(api map[string]any) string {
			// The record does not say which attempt an approval belongs to, so the earlier
			// reviewer's approval is not counted: refused, and told to dispatch a fresh run.
			env(api)["protection_rules"] = []any{map[string]any{"type": "required_reviewers", "reviewers": []any{
				map[string]any{"type": "User", "reviewer": map[string]any{"login": "successor"}},
			}}}
			api[recordPath] = []any{approval("maintainer", ApprovalEnvironment, "approved"),
				approval("successor", ApprovalEnvironment, "approved")}
			return "2"
		}, "the required reviewer changed since an earlier attempt was approved, dispatch a fresh run"},
		{"control: a re-run reviewed again", func(api map[string]any) string {
			api[recordPath] = append(api[recordPath].([]any), approval("maintainer", ApprovalEnvironment, "approved"))
			return "2"
		}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			api, _ := good()
			attempt := c.mutate(api)
			envs := map[string]string{"GITHUB_REPOSITORY": repo, "GITHUB_RUN_ID": runID, "GITHUB_RUN_ATTEMPT": attempt}
			for k, v := range gate.Env {
				if !strings.Contains(v, "${{") {
					envs[k] = v
				}
			}
			code, out := runStep(t, gate.Run, t.TempDir(), envs, api)
			if c.refuse == "" {
				require.Zero(t, code, out)
				return
			}
			require.NotZero(t, code, "the gate let it through:\n%s", out)
			require.Contains(t, out, "::error::", out)
			require.Contains(t, out, c.refuse, out)
		})
	}
}

// requireDigestCheckRefuses runs a handoff's digest check: the bytes the producer recorded pass,
// other bytes and a missing digest stop the job.
func requireDigestCheckRefuses(t *testing.T, s step, file string) {
	t.Helper()
	dir := t.TempDir()
	body := []byte("handed over")
	require.NoError(t, os.WriteFile(filepath.Join(dir, file), body, 0o644))
	for name, want := range map[string]string{"other bytes": strings.Repeat("ab", 32), "no digest recorded": ""} {
		code, out := runStep(t, s.Run, dir, map[string]string{"WANT": want}, nil)
		require.NotZero(t, code, "%s: %s passed the digest check:\n%s", s.Name, name, out)
		require.Contains(t, out, "::error::", out)
	}
	// Control: the digest of the bytes on disk passes.
	sum := sha256.Sum256(body)
	code, out := runStep(t, s.Run, dir, map[string]string{"WANT": hex.EncodeToString(sum[:])}, nil)
	require.Zero(t, code, "%s refused the bytes it was handed:\n%s", s.Name, out)
}
