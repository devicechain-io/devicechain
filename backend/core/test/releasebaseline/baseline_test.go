// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package releasebaseline

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestReleaseBaselineHistory(t *testing.T) {
	repo, git := initHistory(t)
	git("commit", "-qm", "v1.9", "--allow-empty")
	git("tag", "v1.9.0")
	git("commit", "-qm", "v1.10 freeze", "--allow-empty")
	git("tag", "v1.10.0-rc.1")
	git("switch", "-qc", "release/v1.10")
	git("commit", "-qm", "v1.10 final", "--allow-empty")
	git("tag", "-am", "v1.10 final", "v1.10.0")
	git("commit", "-qm", "v1.10 maintenance", "--allow-empty")
	git("switch", "-q", "main")
	git("commit", "-qm", "v1.11 freeze", "--allow-empty")
	git("tag", "v1.11.0-rc.1")
	git("switch", "-qc", "release/v1.11")
	git("commit", "-qm", "v1.11 stabilization", "--allow-empty")
	git("branch", "before-final")
	git("commit", "-qm", "v1.11 final", "--allow-empty")
	git("tag", "v1.11.0")
	git("switch", "-q", "main")
	git("commit", "-qm", "main development", "--allow-empty")

	for _, tc := range []struct {
		name, ref, override, want string
	}{
		{"main after a minor shipped", "main", "", "v1.11.0"},
		{"release branch before final", "before-final", "", "v1.10.0"},
		{"older release branch after a newer minor shipped", "release/v1.10", "", "v1.10.0"},
		{"release candidate at HEAD", "v1.11.0-rc.1", "", "v1.10.0"},
		{"stable tag at HEAD", "v1.11.0", "", "v1.10.0"},
		{"explicit override", "main", "v1.9.0", "v1.9.0"},
	} {
		git("switch", "-q", "--detach", tc.ref)
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DC_BASELINE_TAG", tc.override)
			got, err := Tag(repo)
			if err != nil || got != tc.want {
				t.Fatalf("baseline = %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestReleaseBaselineRequiresStableTag(t *testing.T) {
	repo, git := initHistory(t)
	git("commit", "-qm", "candidate only", "--allow-empty")
	git("tag", "v1.0.0-rc.1")
	git("tag", "v01.0.0")
	git("commit", "-qm", "development", "--allow-empty")
	got, err := Tag(repo)
	if got != "" || err == nil || !strings.Contains(err.Error(), "no stable release tag") {
		t.Fatalf("baseline = %q, %v, want a no-stable-tag error", got, err)
	}
}

func TestReleaseBaselineShallowCheckoutRequiresOverride(t *testing.T) {
	repo, git := initHistory(t)
	git("commit", "-qm", "final", "--allow-empty")
	git("tag", "v1.0.0")
	git("commit", "-qm", "development", "--allow-empty")
	shallow := t.TempDir()
	git("clone", "-q", "--no-local", "--depth=1", "--", repo, shallow)
	git("-C", shallow, "fetch", "-q", "--depth=1", "origin", "tag", "v1.0.0")
	if got, err := Tag(shallow); got != "" || err == nil || !strings.Contains(err.Error(), "full release history") {
		t.Fatalf("shallow baseline = %q, %v, want a full-history error", got, err)
	}
	t.Setenv("DC_BASELINE_TAG", "v1.0.0")
	if got, err := Tag(shallow); got != "v1.0.0" || err != nil {
		t.Fatalf("shallow baseline with override = %q, %v, want v1.0.0", got, err)
	}
}

func initHistory(t *testing.T) (string, func(...string)) {
	t.Helper()
	t.Setenv("DC_BASELINE_TAG", "")
	// The offline gate can point Git at a different checkout through its environment.
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(strings.ToUpper(key), "GIT_") {
			t.Setenv(key, "")
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		config := []string{"-c", "user.name=Gate", "-c", "user.email=gate@example.invalid", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}
		cmd := exec.Command("git", append(config, args...)...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	return repo, git
}
