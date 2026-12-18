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
			want := []string{tc.want, tc.want, tc.want, tc.want} // verify, coverage, both replay parts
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
				"start verify stage replay_remaining", "start migrationdiff replay", "end migrationdiff replay", "end verify stage replay_remaining",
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
	for _, tc := range []struct{ name, part, nextStage, suppress, status string }{
		{"completed", "replay", "bulk_change", "", "0"},
		{"fleet-completed", "replay-fleet", "fleetpg", "", "0"},
		{"zero-exit-no-replay", "replay", "bulk_change", "1", "0"},
		{"fleet-zero-exit-no-replay", "replay-fleet", "fleetpg", "1", "0"},
		{"nonzero-exit-with-summary", "replay", "bulk_change", "", "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "outputs")
			cmd := exec.CommandContext(t.Context(), "bash", "-c", migrationDiffHostFixture, "bash", filepath.ToSlash(scriptPath), "", tc.part)
			cmd.Env = append(cmd.Environ(), "NO_REPLAY_SUMMARY="+tc.suppress, "REPLAY_STATUS="+tc.status, "GITHUB_OUTPUT="+output)
			log, err := cmd.CombinedOutput()
			data, readErr := os.ReadFile(output)
			if err == nil || !os.IsNotExist(readErr) {
				t.Fatalf("unfinished verify part: exit %v, output %q, log\n%s", err, data, log)
			}
			if missing := strings.Contains(string(log), "missing or duplicate replay verdict"); missing != (tc.suppress != "") {
				t.Errorf("unexpected summary verdict for %s:\n%s", tc.part, log)
			}
			// The fixture stops at the following stage only if replay succeeded.
			if reached := strings.Contains(string(log), "Starting verify stage "+tc.nextStage); reached != (tc.suppress == "" && tc.status == "0") {
				t.Errorf("unexpected next stage for %s:\n%s", tc.part, log)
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
  local status=0
  if [[ "$*" == *"-mode replay "* ]]; then
    status="${REPLAY_STATUS:-0}"
    if [[ -z "${NO_REPLAY_SUMMARY:-}" ]]; then echo "replay   1 migration(s) replay cleanly across 1 area(s); 0 known-bad confirmed still bad; 0 failing"; fi
  fi
  if [[ "$1" == test || "$1" == build ]]; then return 99; fi
  while (( $# )); do
    if [[ "$1" == -host ]]; then printf 'host=%s\n' "$2"; return "$status"; fi
    shift
  done
  return 1
}

python3() { return 99; }

if [[ -n "${3:-}" ]]; then source "$1" verify "$3"; else source "$1" verify; fi
`
