// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Use this test binary as the supervisor, including when testing a mutant.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[2] == "hack/pre-pr.sh" {
		main()
	}
	os.Exit(m.Run())
}

func TestPrePR(t *testing.T) {
	script, err := os.ReadFile("../../../../hack/pre-pr.sh")
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the real selection, wait, reporting and exit paths. Only
	// substitute the build and the checks in a private copy.
	body, _, ok := strings.Cut(string(script), "\nmain \"$@\"")
	if !ok {
		t.Fatal("cannot locate pre-pr.sh entry point")
	}
	body += `
build_runner() { runner="$TEST_RUNNER"; export DRIVER_PID=$$; }
CHECK_TABLE='normal|test||.
stall|test||.'
run_normal() { ! read -r line; }
run_stall() {
  sleep 20 &
  echo "$$ $!" >pids
  if [ "$INTERRUPT" = yes ]; then kill -TERM "$DRIVER_PID"; fi
  wait
}
main "$@"
`
	for _, tc := range []struct {
		name, mode, checks, interrupt string
	}{
		{"normal", "--only", "normal", "no"},
		{"timeout", "--only", "stall,normal", "no"},
		{"direct", "--run-one", "stall", "no"},
		{"interrupt", "--only", "stall", "yes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "hack"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "hack/pre-pr.sh"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", "hack/pre-pr.sh", tc.mode, tc.checks)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "TEST_RUNNER="+exe, "DC_PREPR_TIMEOUT=2s", "INTERRUPT="+tc.interrupt)
			cmd.Stdin = strings.NewReader("unexpected input\n")
			cmd.WaitDelay = time.Second
			out, err := cmd.CombinedOutput()
			log := string(out)
			if tc.name == "normal" {
				if err != nil || !strings.Contains(log, "PASS  normal") {
					t.Fatalf("normal check: %v\n%s", err, log)
				}
				return
			}
			if err == nil || ctx.Err() != nil {
				t.Errorf("expected a prompt non-zero exit: %v (%v)\n%s", err, ctx.Err(), log)
			}
			if tc.interrupt == "yes" {
				if cmd.ProcessState.ExitCode() != 130 {
					t.Errorf("interrupt: %v\n%s", err, log)
				}
			} else if !strings.Contains(log, "TIMED OUT  stall") || strings.Contains(log, "PASS  stall") || strings.Contains(log, "SKIP  stall") {
				t.Errorf("missing or misclassified timeout: %v\n%s", err, log)
			}
			if tc.name == "timeout" && !strings.Contains(log, "1 passed, 1 failed, 0 skipped") {
				t.Errorf("bad summary or subsequent check lost:\n%s", log)
			}
			// Use Bash's PID namespace on both platforms (MSYS PIDs on Windows).
			probe := exec.Command("bash", "-ec", `
read -r child grandchild <pids
for pid in "$child" "$grandchild"; do
  if kill -0 "$pid" 2>/dev/null; then
    echo "process $pid survived"
    kill -KILL "$pid"
    bad=1
  fi
done
exit "${bad:-0}"`)
			probe.Dir = dir
			if result, err := probe.CombinedOutput(); err != nil {
				t.Errorf("checking step and grandchild: %s %v\n%s", result, err, log)
			}
		})
	}
}
