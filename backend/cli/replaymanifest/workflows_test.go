// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replaymanifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

// The verifier pins WHO signs (PublisherWorkflow, ApprovalWorkflow at the tag); these tests pin
// that those workflows sign what the verifier reads, under the grants and gates it assumes. A
// release only discovers a mismatch at its tag, where the workflow files cannot be changed.

type workflow struct {
	On   any            `json:"on"`
	True any            `json:"true"` // YAML 1.1 reads a bare `on` key as boolean true
	Jobs map[string]job `json:"jobs"`
}

type job struct {
	Needs           any               `json:"needs"`
	If              string            `json:"if"`
	Environment     any               `json:"environment"`
	Permissions     map[string]string `json:"permissions"`
	ContinueOnError any               `json:"continue-on-error"`
	Uses            string            `json:"uses"`
	Outputs         map[string]string `json:"outputs"`
	Steps           []step            `json:"steps"`
}

type step struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	If              string            `json:"if"`
	Uses            string            `json:"uses"`
	Run             string            `json:"run"`
	With            map[string]any    `json:"with"`
	Env             map[string]string `json:"env"`
	ContinueOnError any               `json:"continue-on-error"`
}

func readWorkflow(t *testing.T, file string) workflow {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", ".github", "workflows", file))
	require.NoError(t, err)
	var w workflow
	require.NoError(t, yaml.Unmarshal(raw, &w), file)
	require.NotEmpty(t, w.Jobs, file)
	return w
}

func (j job) run() string {
	var b strings.Builder
	for _, s := range j.Steps {
		b.WriteString(s.Run)
		b.WriteString("\n")
	}
	return b.String()
}

// waivable reports why a job could pass without doing its work: continue-on-error on the job
// or a step, or a condition that reads a repository variable (RELEASE_SIGNING=warn is one).
func waivable(j job) []string {
	var why []string
	if j.ContinueOnError != nil {
		why = append(why, "job continue-on-error")
	}
	if strings.Contains(j.If, "vars.") {
		why = append(why, "job if: "+j.If)
	}
	for _, s := range j.Steps {
		if s.ContinueOnError != nil {
			why = append(why, "step "+s.Name+" continue-on-error")
		}
		if strings.Contains(s.If, "vars.") || strings.Contains(s.Run, "RELEASE_SIGNING") {
			why = append(why, "step "+s.Name+" reads a repository variable")
		}
	}
	return why
}

func idTokenJobs(w workflow) []string {
	var out []string
	for name, j := range w.Jobs {
		if j.Permissions["id-token"] == "write" {
			out = append(out, name)
		}
	}
	return out
}

func needsOf(j job) []string {
	switch n := j.Needs.(type) {
	case string:
		return []string{n}
	case []any:
		var out []string
		for _, v := range n {
			s, _ := v.(string)
			out = append(out, s)
		}
		return out
	}
	return nil
}

// requireBoundHandoff: consumer takes file from producer by the artifact ID producer recorded in
// its own outputs, never by a name another job of the run could upload under, and refuses bytes
// whose SHA-256 is not the one producer recorded beside it.
func requireBoundHandoff(t *testing.T, w workflow, producer, consumer, file string) {
	t.Helper()
	p, c := w.Jobs[producer], w.Jobs[consumer]
	require.Equal(t, "${{ steps.handoff.outputs.artifact-id }}", p.Outputs["artifact-id"], producer)
	require.Equal(t, "${{ steps.digest.outputs.sha256 }}", p.Outputs["sha256"], producer)
	var uploaded, digested bool
	for _, s := range p.Steps {
		switch s.ID {
		case "handoff":
			uploaded = strings.HasPrefix(s.Uses, "actions/upload-artifact@")
		case "digest":
			digested = strings.Contains(s.Run, "sha256sum") && strings.Contains(s.Run, file) && strings.Contains(s.Run, "$GITHUB_OUTPUT")
		}
	}
	require.True(t, uploaded, "%s: the handoff step uploads the artifact", producer)
	require.True(t, digested, "%s: the digest step records the SHA-256 of %s", producer, file)

	require.Contains(t, needsOf(c), producer, "%s reads %s's outputs", consumer, producer)
	fetched, checked := -1, -1
	for i, s := range c.Steps {
		if strings.HasPrefix(s.Uses, "actions/download-artifact@") {
			require.NotContains(t, s.With, "name", "%s fetches by a name any job could upload under", consumer)
			require.NotContains(t, s.With, "pattern", consumer)
			require.Equal(t, "${{ needs."+producer+".outputs.artifact-id }}", s.With["artifact-ids"], consumer)
			fetched = i
		}
		if s.Env["WANT"] == "${{ needs."+producer+".outputs.sha256 }}" &&
			strings.Contains(s.Run, "sha256sum "+file) && strings.Contains(s.Run, `if [ "$got" != "$WANT" ]`) {
			requireRefusalExits(t, s.Run, `if [ "$got" != "$WANT" ]; then`)
			require.Contains(t, s.Run, "set -euo pipefail", consumer)
			checked = i
		}
	}
	require.GreaterOrEqual(t, fetched, 0, "%s downloads nothing from %s", consumer, producer)
	require.Greater(t, checked, fetched, "%s checks the downloaded %s against %s's digest before using it", consumer, file, producer)
	for _, s := range c.Steps[:checked] {
		require.NotContains(t, s.Run, "cosign", "%s signs before it checks what it downloaded", consumer)
		require.NotContains(t, s.Run, "gh release upload", "%s publishes before it checks what it downloaded", consumer)
	}
}

// requireRefusalExits: in run, the if-block opened by condition ends in `exit 1` before its fi,
// so the refusal it reports is also the step's failure.
func requireRefusalExits(t *testing.T, run, condition string) {
	t.Helper()
	at := strings.Index(run, condition)
	require.GreaterOrEqual(t, at, 0, "missing refusal %q", condition)
	body := run[at+len(condition):]
	end := strings.Index(body, "\nfi")
	require.GreaterOrEqual(t, end, 0, "refusal %q has no fi", condition)
	require.Contains(t, body[:end], "exit 1", "refusal %q reports and carries on", condition)
}

func TestReleaseWorkflowCannotWaiveTheReplayManifest(t *testing.T) {
	w := readWorkflow(t, PublisherWorkflow)
	for _, name := range []string{"replay-manifest", "replay-manifest-sign", "replay-manifest-verify"} {
		j, ok := w.Jobs[name]
		require.True(t, ok, "release.yml has no %s job", name)
		require.Empty(t, waivable(j), "release.yml %s can be waived; the replay manifest has no waiver", name)
		if name != "replay-manifest-sign" {
			require.Empty(t, j.Permissions["id-token"], "only replay-manifest-sign may sign: %s", name)
		}
	}
	gen := w.Jobs["replay-manifest"]
	require.Empty(t, gen.Permissions["id-token"], "the generator runs third-party Go code: no signing identity there")
	require.NotEqual(t, "write", gen.Permissions["contents"])
	require.Contains(t, gen.run(), "replaymanifest\" generate")

	sign := w.Jobs["replay-manifest-sign"]
	require.Equal(t, "write", sign.Permissions["id-token"])
	require.Contains(t, sign.run(), "cosign sign-blob --yes --bundle "+PublicationAsset+" "+ManifestAsset,
		"the publication is a plain blob signature over the manifest's bytes")
	require.NotContains(t, sign.run(), "attest", "the publication must not be an attestation")
	require.Contains(t, sign.run(), "/.github/workflows/"+PublisherWorkflow+"@refs/tags/${TAG}")
	require.Contains(t, sign.run(), ManifestAsset+" "+PublicationAsset+" --clobber")

	verify := w.Jobs["replay-manifest-verify"]
	require.Contains(t, verify.run(), "replaymanifest\" check")
	require.Empty(t, verify.Permissions["id-token"])

	requireBoundHandoff(t, w, "replay-manifest", "replay-manifest-sign", ManifestAsset)
}

// The dry run hands the manifest to its signer as release.yml does, so a pull request runs the
// handoff a release will.
func TestDryRunHandsOverAsTheReleaseDoes(t *testing.T) {
	requireBoundHandoff(t, readWorkflow(t, "replay-manifest-dryrun.yml"), "generate", "sign", ManifestAsset)
}

func TestApprovalWorkflowIsGatedDispatchedAndAttestsTheHash(t *testing.T) {
	w := readWorkflow(t, ApprovalWorkflow)
	on := w.On
	if on == nil {
		on = w.True
	}
	triggers, ok := on.(map[string]any)
	require.True(t, ok, "on: %v", on)
	require.Len(t, triggers, 1, "dispatched by hand and nothing else: %v", triggers)
	require.Contains(t, triggers, "workflow_dispatch")

	require.Equal(t, []string{"approve"}, idTokenJobs(w), "only the gated job may sign")
	approve := w.Jobs["approve"]
	require.Equal(t, ApprovalEnvironment, approve.Environment, "the approval is behind the reviewer gate")
	require.Equal(t, "check", approve.Needs)

	// The gate's settings are read by the signing job itself, first, on every attempt: a re-run
	// of approve alone cannot reuse an earlier attempt's answer. Every refusal exits non-zero.
	gate := approve.Steps[0]
	require.Equal(t, ApprovalEnvironment, gate.Env["ENVIRONMENT"])
	require.Equal(t, "read", approve.Permissions["actions"])
	for _, refusal := range []string{
		`if ! settings="$(gh api "$api")"; then`,
		`if [ "$reviewers" -lt 1 ]; then`,
		`if [ "$(jq -r '.can_admins_bypass' <<<"$settings")" != false ]; then`,
		`if [ "$(jq -r '.deployment_branch_policy.custom_branch_policies // false' <<<"$settings")" != true ]; then`,
		`if [ "$policies" != "tag:v*" ]; then`,
	} {
		requireRefusalExits(t, gate.Run, refusal)
	}
	require.Contains(t, gate.Run, `select(.type == "required_reviewers")`)
	require.Contains(t, gate.Run, "set -euo pipefail")
	require.NotEqual(t, "write", approve.Permissions["contents"])
	run := approve.run()
	require.Contains(t, run, "cosign attest-blob")
	require.Contains(t, run, "--type "+ApprovalPredicateType)
	require.Contains(t, run, "--bundle "+ApprovalAsset)
	require.Contains(t, run, "{release: $release, commit: $commit, manifest: $manifest}")
	require.Contains(t, run, `if [ "$got" != "$SHA" ]`, "the attested bytes are compared to the reviewed hash after the gate")

	check := w.Jobs["check"]
	require.Contains(t, check.run(), `"$REF_TYPE" != "tag"`, "an approval made off the tag is refused before the gate")
	require.Contains(t, check.run(), "--sha256 \"$SHA\"")

	require.Equal(t, "write", w.Jobs["attach"].Permissions["contents"])
	require.Contains(t, needsOf(w.Jobs["attach"]), "verify", "nothing is published that did not verify")
	requireBoundHandoff(t, w, "approve", "verify", ApprovalAsset)
	requireBoundHandoff(t, w, "approve", "attach", ApprovalAsset)
	require.Contains(t, w.Jobs["attach"].run(), ApprovalAsset+" --clobber")
	for name, j := range w.Jobs {
		require.Empty(t, waivable(j), "%s can be waived", name)
	}
}

// The dry run attests as a second workflow file so that it has a second identity; it must
// make the attestation as the approval workflow does, or it proves nothing about it.
func TestDryRunAttestsAsTheApprovalWorkflowDoes(t *testing.T) {
	approval := readWorkflow(t, ApprovalWorkflow).Jobs["approve"].run()
	dry := readWorkflow(t, "replay-manifest-dryrun-attest.yml").Jobs["attest"].run()
	for _, line := range []string{
		"jq -cn --arg release \"$", "'{release: $release, commit: $commit, manifest: $manifest}' > predicate.json",
		"cosign attest-blob --yes", "--type " + ApprovalPredicateType, "--predicate predicate.json",
		"--bundle " + ApprovalAsset, "replay-manifest.json",
	} {
		require.Contains(t, approval, line)
		require.Contains(t, dry, line)
	}
	sign := readWorkflow(t, "replay-manifest-dryrun.yml").Jobs["sign"].run()
	require.Contains(t, sign, "cosign sign-blob --yes --bundle "+PublicationAsset+" "+ManifestAsset)
}
