// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestMigrationDiffHarnessHost(t *testing.T) {
	script, err := os.ReadFile("../../../hack/migration-diff.sh")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for _, dir := range []string{"hack", "backend/tools/migrationdiff"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	scriptPath := filepath.Join(root, "hack", "migration-diff.sh")
	if err := os.WriteFile(scriptPath, script, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ name, override, want string }{
		{"default", "", "127.0.0.1"},
		{"override", "postgres.example.test", "postgres.example.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "bash", "-c", migrationDiffHostFixture, "bash", filepath.ToSlash(scriptPath), tc.override)
			out, err := cmd.CombinedOutput()
			// The stub ends verify when it reaches the integration tests.
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 99 {
				t.Fatalf("migration-diff.sh did not reach the integration tests: %v\n%s", err, out)
			}
			var hosts []string
			for _, line := range strings.Split(string(out), "\n") {
				if host, ok := strings.CutPrefix(line, "host="); ok {
					hosts = append(hosts, host)
				}
			}
			want := []string{tc.want, tc.want, tc.want} // verify, coverage, replay
			if !slices.Equal(hosts, want) {
				t.Errorf("migrationdiff hosts = %q, want %q", hosts, want)
			}
			markers := regexp.MustCompile(`(?m)^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ migration-diff (start .+|end .+)$|^(host=.+|go test)$`)
			var phases []string
			for _, match := range markers.FindAllStringSubmatch(string(out), -1) {
				phases = append(phases, match[1]+match[2])
			}
			wantPhases := []string{
				"start PostgreSQL setup", "end PostgreSQL setup",
				"start migrationdiff verify", "host=" + tc.want, "end migrationdiff verify",
				"start migrationdiff coverage", "host=" + tc.want, "end migrationdiff coverage",
				"start migrationdiff replay", "host=" + tc.want, "end migrationdiff replay",
				"start tenant-purge drill", "go test",
				"start PostgreSQL cleanup", "end PostgreSQL cleanup",
			}
			if !slices.Equal(phases, wantPhases) {
				t.Errorf("phase markers = %q, want %q\n%s", phases, wantPhases, out)
			}
		})
	}
}

func TestMigrationProgressWritesBeforeThePhaseEnds(t *testing.T) {
	log, err := os.CreateTemp(t.TempDir(), "migration-progress")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	stderr := os.Stderr
	os.Stderr = log
	defer func() { os.Stderr = stderr }()

	end := migrationProgress("replay", "device-management", "123 reapply migration")
	out, err := os.ReadFile(log.Name())
	if err != nil {
		t.Fatal(err)
	}
	const timestamp = `\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ`
	const label = ` migrationdiff replay area=device-management `
	start := timestamp + label + "start 123 reapply migration\n"
	if !regexp.MustCompile("^" + start + "$").Match(out) {
		t.Errorf("during the phase, got %q, want a timestamped start", out)
	}
	end()
	out, err = os.ReadFile(log.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile("^" + start + timestamp + label + "end 123 reapply migration\n$").Match(out) {
		t.Errorf("after the phase, got %q, want timestamped start and end markers", out)
	}
}

const migrationDiffHostFixture = `
unset MDIFF_HOST
if [[ -n "$2" ]]; then export MDIFF_HOST="$2"; fi
export MDIFF_IMAGE=fixture MDIFF_LAUNCH=entrypoint

docker() {
  case "$1" in
    run|rm|exec) return 0 ;;
    port) printf '127.0.0.1:49153\n' ;;
    *) return 1 ;;
  esac
}

go() {
  if [[ "$1" == test ]]; then printf 'go test\n'; return 99; fi
  while (( $# )); do
    if [[ "$1" == -host ]]; then printf 'host=%s\n' "$2"; return; fi
    shift
  done
  return 1
}

source "$1" verify
`
