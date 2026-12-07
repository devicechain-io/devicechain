// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package installtui

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuditPrefetchDownloadsBothModuleGraphs(t *testing.T) {
	testAuditPrefetch(t, "", 0, "workspace\nstandalone\nfetch golang.org/x/exp@v0.0.0-new\nfetch golang.org/x/exp@v0.0.0-old\n")
}

func TestAuditPrefetchRestoresMetadataAfterDownloadFailure(t *testing.T) {
	t.Run("workspace", func(t *testing.T) {
		testAuditPrefetch(t, "workspace", 42, "workspace\n")
	})
	t.Run("standalone", func(t *testing.T) {
		testAuditPrefetch(t, "standalone", 42, "workspace\nstandalone\n")
	})
}

func testAuditPrefetch(t *testing.T, failMode string, wantExit int, wantDownloads string) {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("prefetch fixture requires bash")
	}
	dir := t.TempDir()
	write := func(name, contents string, mode os.FileMode) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		t.Helper()
		contents, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(contents)
	}

	const prefetch = "hack/tui-audit-prefetch.sh"
	script, err := os.ReadFile(filepath.Join("../../../..", prefetch))
	if err != nil {
		t.Fatal(err)
	}
	write(prefetch, strings.ReplaceAll(string(script), "\r\n", "\n"), 0o755)
	write("bin/go", fakeAuditDownload, 0o755)
	write("downloads", "", 0o644)

	metadata := []string{"go.work.sum", "backend/cli/go.mod", "backend/cli/go.sum"}
	for _, name := range metadata {
		write(name, "original "+name+"\n", 0o644)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "--quiet", "--template=")
	git("config", "core.autocrlf", "false")
	git(append([]string{"add", "--"}, metadata...)...)
	// A developer's unstaged edits: the working tree differs from the index, and the prefetch
	// must give back THESE bytes, never the staged ones.
	for _, name := range metadata {
		write(name, "edited "+name+"\n", 0o644)
	}

	cmd := exec.CommandContext(t.Context(), bash, "-c", `export PATH="$PWD/bin:$PATH"; exec bash "$1"`, "prefetch fixture", prefetch)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=auto", "GOFLAGS=-mod=readonly", "FAKE_FAIL_MODE="+failMode)
	out, err := cmd.CombinedOutput()
	exit := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatal(err)
		}
		exit = exitErr.ExitCode()
	}
	if exit != wantExit {
		t.Errorf("prefetch exit = %d, want %d\n%s", exit, wantExit, out)
	}
	if got := read("downloads"); got != wantDownloads {
		t.Errorf("module sources requested = %q, want %q\n%s", got, wantDownloads, out)
	}
	for _, name := range metadata {
		if got, want := read(name), "edited "+name+"\n"; got != want {
			t.Errorf("%s after prefetch = %q, want %q", name, got, want)
		}
	}
}

// The fake go answers `list` with one module the cache lacks, per build list (the standalone one
// holds an older golang.org/x/exp than the workspace one), and records every download.
const fakeAuditDownload = `#!/usr/bin/env bash
set -euo pipefail
[[ "$PWD" == */backend/cli ]]
case "$GOWORK:$GOFLAGS" in
  auto:-mod=readonly|*go.work:-mod=readonly) mode=workspace ;;
  off:*) mode=standalone ;;
  *) printf 'unexpected settings: GOWORK=%s GOFLAGS=%s
' "$GOWORK" "$GOFLAGS" >&2; exit 2 ;;
esac
if [[ "$1 $2" == "list -e" ]]; then
  [[ "$GOWORK" == off ]] && echo "golang.org/x/exp@v0.0.0-old" || echo "golang.org/x/exp@v0.0.0-new"
  exit 0
fi
[[ "$1 $2" == "mod download" ]]
if [[ $# -eq 3 ]]; then
  printf 'fetch %s
' "$3" >> ../../downloads
  exit 0
fi
printf '%s
' "$mode" >> ../../downloads
for file in ../../go.work.sum go.mod go.sum; do
  printf 'downloaded %s
' "$mode" >> "$file"
done
if [[ "$mode" == "$FAKE_FAIL_MODE" ]]; then
  exit 42
fi
`
