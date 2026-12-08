// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package kobase

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func stageGuard(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	for _, name := range []string{".ko.yaml", "hack/lib/ko-base-image.sh", "hack/check-ko-base-pin.sh"} {
		source, err := os.ReadFile(filepath.Join("../../../..", name))
		if err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, source, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

func runGuard(t *testing.T, repo, script string) (int, string) {
	t.Helper()
	cmd := exec.Command("bash", "-c", script)
	cmd.Dir = repo
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), string(out)
	} else if err != nil {
		t.Fatal(err)
	}
	return 0, string(out)
}

// With REQUIRE_LIVENESS=1 a GitHub that cannot be reached must turn the guard
// red, not read as "the bumper never ran" / "no bump is waiting". Without
// REQUIRE_LIVENESS the old warn-and-continue behaviour stays.
func TestKoBaseGuardFailsClosedWhenGitHubIsUnreachable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the ko base guard uses Bash and GNU date in Linux CI")
	}
	repo := stageGuard(t)
	const run = `
git() { printf '%s\n' "$PWD"; }
gh() { return 1; }
export -f git gh
exec bash hack/check-ko-base-pin.sh
`
	t.Setenv("GH_TOKEN", "fixture")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("MAX_BUMPER_SILENCE_DAYS", "40")

	t.Setenv("REQUIRE_LIVENESS", "1")
	code, out := runGuard(t, repo, run)
	if code == 0 || !strings.Contains(out, "gh run list") {
		t.Fatalf("REQUIRE_LIVENESS=1 with gh failing: exit %d, want non-zero naming the query\n%s", code, out)
	}

	t.Setenv("REQUIRE_LIVENESS", "0")
	code, out = runGuard(t, repo, run)
	if code != 0 {
		t.Fatalf("without REQUIRE_LIVENESS the guard must keep warning, exit %d\n%s", code, out)
	}

	// The waiting-bump half: the liveness query answers, the read of main's
	// history does not.
	const apiDown = `
git() { printf '%s\n' "$PWD"; }
gh() {
  case "$*" in
    'run list '*' --status success '*) date -u +%Y-%m-%dT%H:%M:%SZ ;;
    'run list '*) printf '%s\n' 'success https://example.invalid/bumper' ;;
    *) return 1 ;;
  esac
}
export -f git gh
exec bash hack/check-ko-base-pin.sh
`
	t.Setenv("REQUIRE_LIVENESS", "1")
	code, out = runGuard(t, repo, apiDown)
	if code == 0 || !strings.Contains(out, "gh api") {
		t.Fatalf("REQUIRE_LIVENESS=1 with the commits query failing: exit %d, want non-zero naming it\n%s", code, out)
	}
}

func TestKoBaseGuardChecksBumperLiveness(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the ko base guard uses Bash and GNU date in Linux CI")
	}
	repo := stageGuard(t)

	// Feed the script GitHub responses without credentials or a network.
	const run = `
git() { printf '%s\n' "$PWD"; }
gh() {
  case "$*" in
    'run list '*' --status success '*) printf '%s\n' "$LAST_SUCCESS" ;;
    'run list '*) printf '%s\n' 'failure https://example.invalid/bumper' ;;
    */compare/*) printf '0\n' ;;
    */commits\?*) printf '%s\n' "$LAST_SUCCESS" ;;
    *) return 99 ;;
  esac
}
export -f git gh
exec bash hack/check-ko-base-pin.sh
`
	now := time.Now().UTC()
	for _, tt := range []struct {
		name, token, want string
		ageDays, exit     int
	}{
		{name: "CI needs a token", exit: 1, want: "liveness check cannot run"},
		{name: "stale successful run", token: "fixture", ageDays: 41, exit: 1, want: "last succeeded 41 days ago"},
		{name: "recent success with a newer failed run", token: "fixture", ageDays: 2, want: "::warning::the latest ko-base-image.yml run concluded 'failure'"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("GH_TOKEN", tt.token)
			t.Setenv("GITHUB_TOKEN", "")
			t.Setenv("REQUIRE_LIVENESS", "1")
			t.Setenv("MAX_BUMPER_SILENCE_DAYS", "40")
			t.Setenv("LAST_SUCCESS", now.AddDate(0, 0, -tt.ageDays).Format(time.RFC3339))
			gotExit, out := runGuard(t, repo, run)
			if gotExit != tt.exit || !strings.Contains(out, tt.want) {
				t.Fatalf("guard exit = %d, want %d with %q\n%s", gotExit, tt.exit, tt.want, out)
			}
		})
	}
}
