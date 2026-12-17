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
	scriptPath, err := filepath.Abs("../../../hack/migration-diff.sh")
	if err != nil {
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
			markers := regexp.MustCompile(`(?m)^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ migration-diff (start .+|end .+)$`)
			var phases []string
			for _, match := range markers.FindAllStringSubmatch(string(out), -1) {
				phases = append(phases, match[1])
			}
			wantPhases := []string{
				"start PostgreSQL setup", "end PostgreSQL setup",
				"start verify stage goldens", "start migrationdiff verify", "end migrationdiff verify", "end verify stage goldens",
				"start verify stage coverage", "start migrationdiff coverage", "end migrationdiff coverage", "end verify stage coverage",
				"start verify stage replay", "start migrationdiff replay", "end migrationdiff replay", "end verify stage replay",
				"start verify stage migration_tests",
				"start PostgreSQL cleanup", "end PostgreSQL cleanup",
			}
			if !slices.Equal(phases, wantPhases) {
				t.Errorf("phase markers = %q, want %q\n%s", phases, wantPhases, out)
			}
		})
	}
}

// A zero-exit replay command that produced no database verdict must never
// publish a completion output for the matrix.
func TestReplayPartRequiresLiveSummary(t *testing.T) {
	scriptPath, err := filepath.Abs("../../../hack/migration-diff.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, suppress string }{
		{"completed", ""}, {"zero-exit-no-replay", "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "outputs")
			cmd := exec.CommandContext(t.Context(), "bash", "-c", migrationDiffHostFixture, "bash", filepath.ToSlash(scriptPath), "", "replay")
			cmd.Env = append(cmd.Environ(), "NO_REPLAY_SUMMARY="+tc.suppress, "GITHUB_OUTPUT="+output)
			log, err := cmd.CombinedOutput()
			data, readErr := os.ReadFile(output)
			if tc.suppress != "" {
				if err == nil || !strings.Contains(string(log), "missing or duplicate replay verdict") || !os.IsNotExist(readErr) {
					t.Fatalf("empty replay: exit %v, output %q, log\n%s", err, data, log)
				}
				return
			}
			// The fixture stubs only the replay stage, so the part stops at the next one
			// (fleetpg). Reaching it proves the replay verdict was accepted first, and the
			// part publishes nothing because it did not finish.
			if err == nil || strings.Contains(string(log), "missing or duplicate replay verdict") ||
				!strings.Contains(string(log), "Starting verify stage fleetpg") || !os.IsNotExist(readErr) {
				t.Fatalf("replay with a live verdict: exit %v, output %q, log\n%s", err, data, log)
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
  if [[ "$2" == ./verifyplan ]]; then command go "$@"; return; fi
  if [[ "$*" == *"-mode replay "* && -z "${NO_REPLAY_SUMMARY:-}" ]]; then echo "replay   1 migration(s) replay cleanly across 1 area(s); 0 known-bad confirmed still bad; 0 failing"; fi
  if [[ "$1" == test ]]; then printf 'go test\n'; return 99; fi
  while (( $# )); do
    if [[ "$1" == -host ]]; then printf 'host=%s\n' "$2"; return; fi
    shift
  done
  return 1
}

if [[ -n "${3:-}" ]]; then source "$1" verify "$3"; else source "$1" verify; fi
`
