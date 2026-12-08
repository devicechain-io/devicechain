// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFleetBaselineScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fleet baseline script uses Bash and runs in Linux CI")
	}
	script, err := filepath.Abs("../../../../hack/fleet-baseline-tag.sh")
	if err != nil {
		t.Fatal(err)
	}
	// Git environment inherited from the offline gate can point into the real checkout.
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
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=Gate", "-c", "user.email=gate@example.invalid"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git(repo, "init", "-q", "-b", "main")
	git(repo, "commit", "-qm", "v1.9 final", "--allow-empty")
	git(repo, "tag", "v1.9.0")
	git(repo, "switch", "-qc", "release/v1.10")
	git(repo, "commit", "-qm", "v1.10 final", "--allow-empty")
	git(repo, "tag", "v1.10.0")
	git(repo, "commit", "-qm", "v1.10 maintenance", "--allow-empty")
	git(repo, "switch", "-q", "main")
	git(repo, "switch", "-qc", "release/v1.11")
	git(repo, "commit", "-qm", "v1.11 final", "--allow-empty")
	git(repo, "tag", "v1.11.0")
	git(repo, "switch", "-q", "release/v1.10")
	shallow := t.TempDir()
	git(repo, "clone", "-q", "--no-local", "--depth=1", "--", repo, shallow)
	git(shallow, "fetch", "-q", "--depth=1", "origin", "tag", "v1.11.0")

	for _, tt := range []struct {
		name, dir, override, stdout, stderr string
	}{
		{name: "maintenance branch", dir: repo, stdout: "v1.10.0\n"},
		{name: "shallow checkout", dir: shallow, stderr: "full release history"},
		{name: "shallow checkout with override", dir: shallow, override: "v1.9.0", stdout: "v1.9.0\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("DC_BASELINE_TAG", tt.override)
			cmd := exec.Command("bash", script)
			cmd.Dir = tt.dir
			var stderr strings.Builder
			cmd.Stderr = &stderr
			stdout, err := cmd.Output()
			if tt.stderr != "" {
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(stderr.String(), tt.stderr) {
					t.Fatalf("script error = %v, stderr = %q, want exit 1 with %q", err, stderr.String(), tt.stderr)
				}
			} else if err != nil || stderr.Len() != 0 {
				t.Fatalf("script error = %v, stderr = %q", err, stderr.String())
			}
			if string(stdout) != tt.stdout {
				t.Fatalf("script stdout = %q, want %q", stdout, tt.stdout)
			}
		})
	}
}
