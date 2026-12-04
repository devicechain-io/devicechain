// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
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
		})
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
  if [[ "$1" == test ]]; then return 99; fi
  while (( $# )); do
    if [[ "$1" == -host ]]; then printf 'host=%s\n' "$2"; return; fi
    shift
  done
  return 1
}

source "$1" verify
`
