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
	wf := loadReleaseWorkflow(t)
	var guard string
	for _, s := range wf.Jobs["guard"].Steps {
		if s.ID == "semver" {
			guard = s.Run
		}
	}
	if guard == "" {
		t.Fatal("missing release semver guard")
	}
	for _, n := range []int{64, 65} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			tag := "v1.16.0-rc." + strings.Repeat("1", n-len("v1.16.0-rc."))
			output := filepath.Join(t.TempDir(), "github-output")
			cmd := exec.CommandContext(t.Context(), "bash", "-e", "-o", "pipefail", "-c", guard)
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
			if err != nil || string(got) != "version="+tag+"\nis_prerelease=true\n" {
				t.Fatalf("guard outputs = %q, error %v", got, err)
			}
		})
	}
}

func TestFailedStampVerificationStopsDCCtlPublication(t *testing.T) {
	job := loadReleaseWorkflow(t).Jobs["cli"]
	verify, publish := -1, -1
	for i, s := range job.Steps {
		if s.Name == "Verify the released dcctl deploys a tag that exists" {
			verify = i
		}
		if strings.HasPrefix(s.With["args"], "release ") && strings.HasPrefix(s.Uses, "goreleaser/goreleaser-action@") {
			publish = i
		}
	}
	if verify < 0 || publish <= verify {
		t.Fatalf("expected stamp verification before GoReleaser publication, got steps %d and %d", verify, publish)
	}
	for _, override := range []string{job.ContinueOnError, job.Steps[verify].ContinueOnError} {
		if override != "" && override != "false" {
			t.Errorf("stamp verification failure can be ignored via continue-on-error: %q", override)
		}
	}
	if got := job.Steps[verify].If; got != "" {
		t.Errorf("stamp verification must run on success by default, found if: %q", got)
	}
	if got := job.Steps[publish].If; got != "" {
		t.Errorf("publication must use the default success condition, found if: %q", got)
	}
}

type releaseWorkflow struct {
	Jobs map[string]struct {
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
	wf := read(".github/workflows/release.yml")
	for _, want := range []string{
		"pattern: ref-*",
		// The guard refuses a tag the manifest and the executor's fields could not hold, before
		// anything is pushed.
		`if [ "${#version}" -gt ` + strconv.Itoa(releasemanifest.MaxReleaseLength) + ` ]; then`,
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
