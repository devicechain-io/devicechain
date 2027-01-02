// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"text/template"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dcctl/releasemanifest"
	"go.yaml.in/yaml/v2"
)

// TestAnUnstampedBuildHasNoReleaseManifest: a dev build answers ErrNotStamped, never an empty
// manifest a caller could mistake for "this release published nothing".
func TestAnUnstampedBuildHasNoReleaseManifest(t *testing.T) {
	saved := DefaultReleaseManifest
	t.Cleanup(func() { DefaultReleaseManifest = saved })
	DefaultReleaseManifest = ""
	if _, err := StampedReleaseManifest(); !errors.Is(err, releasemanifest.ErrNotStamped) {
		t.Fatalf("err = %v, want ErrNotStamped", err)
	}
}

func TestTheReleaseGuardEnforcesTheTagLength(t *testing.T) {
	var route string
	for _, s := range loadReleaseWorkflow(t).Jobs["release-tag"].Steps {
		if s.ID == "route" {
			route = s.Run
		}
	}
	if !strings.Contains(route, `hack/release-tag.sh "$GITHUB_REF_NAME"`) {
		t.Fatalf("the release-tag job does not route the tag through hack/release-tag.sh: %q", route)
	}
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{64, 65} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			tag := "v1.18.0-rc." + strings.Repeat("1", n-len("v1.18.0-rc."))
			output := filepath.Join(t.TempDir(), "github-output")
			cmd := exec.CommandContext(t.Context(), "bash", "-e", "-o", "pipefail", "-c", route)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "GITHUB_REF_NAME="+tag, "GITHUB_OUTPUT="+filepath.ToSlash(output))
			log, err := cmd.CombinedOutput()
			if n == 65 {
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(log), "longer than 64 characters") {
					t.Fatalf("65-character tag: exit %v, output %s", err, log)
				}
				if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("refused tag set step outputs: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("64-character tag: exit %v, output %s", err, log)
			}
			got, err := os.ReadFile(output)
			if err != nil || string(got) != "version="+tag+"\nis_prerelease=true\ncandidate=false\n" {
				t.Fatalf("guard outputs = %q, error %v", got, err)
			}
		})
	}
}

func TestFailedStampVerificationStopsDCCtlPublication(t *testing.T) {
	jobs := loadReleaseWorkflow(t).Jobs
	for _, path := range []struct{ job, condition, after string }{
		{"cli-check", "", "upload"},
		{"cli", "needs.guard.outputs.candidate == 'false'", "release "},
	} {
		job := jobs[path.job]
		verified, handedOff := false, false
		for _, step := range job.Steps {
			if step.Name == "Verify the released dcctl deploys a tag that exists" {
				if job.ContinueOnError != "" || step.ContinueOnError != "" || step.If != path.condition {
					t.Fatalf("%s can skip or waive stamp verification", path.job)
				}
				verified = true
			}
			if step.ID == path.after || strings.HasPrefix(step.With["args"], path.after) {
				if !verified || step.If != path.condition {
					t.Fatalf("%s must verify stamps before handoff or publication", path.job)
				}
				handedOff = true
			}
		}
		if !handedOff {
			t.Errorf("%s has no verified handoff or publication", path.job)
		}
	}
	// A candidate's gates need its check to have succeeded; the ordinary path never has one, so
	// its gate demands the check was skipped and a candidate can never take that path.
	for _, name := range []string{"candidate-upgrade-gate", "cli"} {
		if !strings.Contains(jobs[name].If, "needs.cli-check.result == 'success'") {
			t.Errorf("%s does not require a successful candidate check", name)
		}
	}
	if c := jobs["upgrade-gate"].If; !strings.Contains(c, "needs.guard.outputs.candidate == 'false'") || !strings.Contains(c, "needs.cli-check.result == 'skipped'") {
		t.Errorf("upgrade-gate can run for a candidate: %q", c)
	}
}

type releaseWorkflow struct {
	Jobs map[string]struct {
		Needs           interface{}
		If              string
		ContinueOnError string `yaml:"continue-on-error"`
		Steps           []struct {
			ID              string
			Name            string
			Run             string
			Uses            string
			If              string
			With            map[string]string
			ContinueOnError string `yaml:"continue-on-error"`
		}
	}
}

func loadReleaseWorkflow(t *testing.T) releaseWorkflow {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf releaseWorkflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	return wf
}

// TestTheReleaseStampsTheReleaseManifest: goreleaser stamps DefaultReleaseManifest from the
// release's own push records, and the release refuses a dcctl that does not report its digest. A
// Go test cannot run goreleaser, so this pins the places the stamp travels through. An ldflags
// -X naming a variable that does not exist is silently ignored, which is why the path is pinned
// here next to the variable it must name.
func TestTheReleaseStampsTheReleaseManifest(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	_ = DefaultReleaseManifest // the variable the ldflags line below names
	if !strings.Contains(read("backend/cli/.goreleaser.yaml"),
		`-X github.com/devicechain-io/dcctl/bootstrap.DefaultReleaseManifest={{ index .Env "DC_RELEASE_MANIFEST" }}`) {
		t.Error(".goreleaser.yaml no longer stamps bootstrap.DefaultReleaseManifest from DC_RELEASE_MANIFEST")
	}
	// The tag script refuses a tag the manifest and the executor's fields could not hold, before
	// anything is pushed.
	if want := `if [ "${#version}" -gt ` + strconv.Itoa(releasemanifest.MaxReleaseLength) + ` ]; then`; !strings.Contains(read("hack/release-tag.sh"), want) {
		t.Errorf("hack/release-tag.sh lacks %q: a tag the release manifest cannot hold would be published", want)
	}
	wf := read(".github/workflows/release.yml")
	for _, want := range []string{
		"pattern: ref-*",
		`SIGN: ${{ needs.guard.outputs.sign }}`,
		`./releasemanifest/cmd/releasemanifest`,
		`>> "$GITHUB_ENV"`,
		`manifest="$("$binary" version | awk '$1 == "manifest:" { print $2 }')"`,
		// The comparison and its exit together: a mismatch that is only logged would publish.
		"if [ \"$manifest\" != \"$DC_RELEASE_MANIFEST_DIGEST\" ]; then\n" +
			"            echo \"::error::the released dcctl carries release manifest '$manifest', but this release generated $DC_RELEASE_MANIFEST_DIGEST\"\n" +
			"            \"$binary\" version\n" +
			"            exit 1\n" +
			"          fi",
	} {
		if !strings.Contains(wf, want) {
			t.Errorf("release.yml lacks %q: the release manifest no longer reaches, or is no longer checked in, the released dcctl", want)
		}
	}
}

// Apply the dcctl build's GoReleaser bridge ldflag with the Go linker, then
// check admission using the linked value and the same fixture as the upgrade.
func TestTheLinkedBridgeManifestAdmitsAnEligibleUpgrade(t *testing.T) {
	const linked = "DC_TEST_LINKED_BRIDGE_MANIFEST"
	if os.Getenv(linked) == "1" {
		stamp := ApprovedBridgeRelease
		dyn, typed, st, ns, _ := bridgeEntryFixture(t, "v1.18.1", bridgeTestCRD())
		ApprovedBridgeRelease = stamp
		attempt, err := precheckV2Upgrade(t.Context(), dyn, typed, ns, st)
		if err != nil || attempt == nil || attempt.Data["bridgeRelease"] != "v1.18.1" {
			t.Fatalf("the linked bridge manifest did not admit the eligible v1.18 upgrade: %v, %v", attempt, err)
		}
		return
	}

	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "backend", "cli", ".goreleaser.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Builds []struct {
			ID      string   `yaml:"id"`
			LDFlags []string `yaml:"ldflags"`
		} `yaml:"builds"`
	}
	if err := yaml.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	areas, err := functionalarea.ResolveProfileAreas(bridgeTestProfile, nil)
	if err != nil {
		t.Fatal(err)
	}
	stampBridgeTestReleases(t, areas, "v2.0.0")
	data := struct{ Env map[string]string }{Env: map[string]string{"DC_APPROVED_BRIDGE_RELEASE": ApprovedBridgeRelease}}
	var flags strings.Builder
	for _, build := range config.Builds {
		if build.ID != "dcctl" {
			continue
		}
		for _, flag := range build.LDFlags {
			if !strings.HasPrefix(flag, "-X github.com/devicechain-io/dcctl/bootstrap.ApprovedBridgeRelease=") {
				continue
			}
			tmpl, err := template.New("bridge ldflag").Parse(flag)
			if err != nil {
				t.Fatal(err)
			}
			if err := tmpl.Execute(&flags, data); err != nil {
				t.Fatal(err)
			}
			flags.WriteByte(' ')
		}
	}
	cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-run", "^"+t.Name()+"$", "-ldflags", strings.TrimSpace(flags.String()), ".")
	cmd.Env = append(os.Environ(), linked+"=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("checking the linked dcctl bridge manifest: %v\n%s", err, output)
	}
}

func TestReleaseRequiresPushedImageIndexes(t *testing.T) {
	wf := loadReleaseWorkflow(t)
	var provenance string
	for _, step := range wf.Jobs["frontend"].Steps {
		if step.ID == "build" {
			provenance = step.With["provenance"]
		}
	}
	if provenance != "false" {
		t.Error("frontend index may include non-platform Buildx provenance descriptors")
	}
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	fetch, err := os.ReadFile(filepath.Join(root, "hack", "fetch-release-indexes.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`for dir in "$refs"/ref-*`,
		`ref="$(head -n1 "$dir/ref.txt")"`,
		`-o "$dir/index.json"`,
		`"https://$host/v2/$path/manifests/${ref#*@}"`,
	} {
		if !strings.Contains(string(fetch), want) {
			t.Errorf("the index fetch lacks %q", want)
		}
	}
	for _, job := range []string{"cli", "release-indexes"} {
		var generate string
		for _, step := range wf.Jobs[job].Steps {
			if strings.Contains(step.Run, `"$RUNNER_TEMP/releasemanifest" generate`) {
				generate = step.Run
			}
		}
		for _, want := range []string{
			`../../hack/fetch-release-indexes.sh "$RUNNER_TEMP/release-refs"`,
			`generate --require-indexes --release`,
		} {
			if !strings.Contains(generate, want) {
				t.Errorf("%s: release manifest generation lacks %q", job, want)
			}
		}
	}
}

// A missing index stops every IMMUTABLE publication, not only the CLI Release: npm, NuGet and
// PyPI versions can never be published again, so each waits for the index check.
func TestAMissingIndexStopsEveryImmutablePublication(t *testing.T) {
	wf := loadReleaseWorkflow(t)
	for _, job := range []string{"npm-packages", "nuget", "pypi", "cli"} {
		needs, _ := wf.Jobs[job].Needs.([]interface{})
		found := false
		for _, n := range needs {
			found = found || n == "release-indexes"
		}
		if !found {
			t.Errorf("%s publishes without waiting for release-indexes (needs %v)", job, wf.Jobs[job].Needs)
		}
	}
	if wf.Jobs["release-indexes"].ContinueOnError != "" {
		t.Error("the index check can be waived")
	}
}
