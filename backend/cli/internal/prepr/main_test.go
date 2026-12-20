// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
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
stall|test||.
early-exit|test||.
killed|test||.
yaml-fixture|test|yaml|.
actionlint|test|actionlint|.'
run_normal() { ! read -r line; }
run_early_exit() { exit 0; }
run_killed() { kill -KILL "$$"; }
run_stall() {
  sleep 20 &
  echo "$$ $!" >pids
  if [ "$TEST_CASE" = interrupt ]; then kill -TERM "$DRIVER_PID"; fi
  wait
}

is_windows() { [ "$TEST_PLATFORM" = windows ]; }
cygpath() { printf '%s\n' "$2"; }
docker() {
  [[ " $* " == *" rhysd/actionlint:1.7.12@sha256:"*" -shellcheck=/usr/local/bin/shellcheck "* ]]
}
shellcheck() { return 0; }
actionlint() { [ "$TEST_PLATFORM" = linux ] && [ "$1" = "-shellcheck=shellcheck" ]; }
type() {
  case "$*" in
    "-aP python3 python") printf '%s\n' "$ROOT/python_without_yaml" "$ROOT/python_with_yaml" ;;
    "-P python3") printf '%s\n' "$ROOT/python_without_yaml" ;;
    *) builtin type "$@" ;;
  esac
}
run_yaml_fixture() { bash -ec '"$PYTHON" -c "import yaml"; exec python3 -c "import yaml"'; }
main "$@"
`
	for _, tc := range []struct {
		name, mode, checks, platform string
		wantPass                     bool
	}{
		{"normal", "--only", "normal", "linux", true},
		{"early-exit", "--only", "early-exit,normal", "linux", false},
		{"killed", "--only", "killed", "linux", false},
		{"timeout", "--only", "stall,normal", "linux", false},
		{"direct", "--run-one", "stall", "linux", false},
		{"interrupt", "--only", "stall", "linux", false},
		{"yaml-fallback", "--only", "yaml-fixture", "windows", true},
		{"yaml-missing", "--only", "yaml-fixture", "linux", false},
		{"windows-actionlint", "--only", "actionlint", "windows", true},
		{"linux-actionlint", "--only", "actionlint", "linux", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "hack"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "hack/pre-pr.sh"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if check, _, _ := strings.Cut(tc.checks, ","); check == "yaml-fixture" {
				for name, script := range map[string]string{
					"python_without_yaml": "#!/usr/bin/env bash\n[ \"$*\" = '-I -c import sys' ]\n",
					"python_with_yaml":    "#!/usr/bin/env bash\n[ \"${!#}\" = 'import yaml' ]\n",
				} {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil {
						t.Fatal(err)
					}
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", "hack/pre-pr.sh", tc.mode, tc.checks)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "TEST_RUNNER="+exe, "DC_PREPR_TIMEOUT=2s",
				"TEST_PLATFORM="+tc.platform, "TEST_CASE="+tc.name, "PYTHON=")
			cmd.Stdin = strings.NewReader("unexpected input\n")
			cmd.WaitDelay = time.Second
			out, err := cmd.CombinedOutput()
			log := string(out)
			check, _, _ := strings.Cut(tc.checks, ",")
			if tc.wantPass {
				if err != nil || !strings.Contains(log, "PASS  "+check) {
					t.Fatalf("expected %s to pass: %v\n%s", check, err, log)
				}
				return
			}
			if err == nil || ctx.Err() != nil {
				t.Errorf("expected a prompt non-zero exit: %v (%v)\n%s", err, ctx.Err(), log)
			}
			if !strings.Contains(log, "FAIL  "+check) || strings.Contains(log, "PASS  "+check) || strings.Contains(log, "SKIP  "+check) {
				t.Errorf("missing or misclassified failure for %s:\n%s", check, log)
			}
			if check != "stall" {
				if tc.name == "early-exit" && !strings.Contains(log, "1 passed, 1 failed, 0 skipped") {
					t.Errorf("early exit lost the next check or reused its verdict:\n%s", log)
				}
				if tc.name == "yaml-missing" && (!strings.Contains(log, "pip install PyYAML") || !strings.Contains(log, "set PYTHON")) {
					t.Errorf("missing interpreter fix:\n%s", log)
				}
				return
			}
			if tc.name == "interrupt" {
				if cmd.ProcessState.ExitCode() != 130 {
					t.Errorf("interrupt: %v\n%s", err, log)
				}
			} else if !strings.Contains(log, "TIMED OUT") {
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

func TestCIGateWindowsJQ(t *testing.T) {
	pythonName := "python3"
	if runtime.GOOS == "windows" {
		pythonName = "python"
	}
	python, err := exec.LookPath(pythonName)
	if err != nil {
		t.Skipf("test needs %s: %v", pythonName, err)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	guard, err := os.ReadFile("../../../../hack/check-ci-gate-complete.sh")
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the real fixture launcher with a native-jq stand-in. The
	// ordinary guard self-test runs the complete workflow verdict with real jq.
	source := strings.ReplaceAll(string(guard), "\r\n", "\n")
	_, body, found := strings.Cut(source, "def exercise(script):\n")
	body, _, ended := strings.Cut(body, "\ndef self_test():")
	if !found || !ended {
		t.Fatal("cannot locate ci-complete fixture launcher")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "jq"), []byte("#!/usr/bin/env bash\nif [ \"$1\" = -b ]; then printf 'go\\n'; else printf 'go\\r\\n'; fi\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	probe := `
import json
import os
import subprocess
from types import SimpleNamespace

bash = os.environ["TEST_BASH"]
jobs = {"discover": {}, "go": {}}
os = SimpleNamespace(name="nt", environ=os.environ)
real_run = subprocess.run

class Checked(Exception):
    pass

def run(*args, **kwargs):
    result = real_run(*args, **kwargs)
    if result.returncode:
        raise RuntimeError("Bash read a carriage return from jq: " + repr(result.stdout))
    raise Checked

subprocess.run = run
` + "\ndef exercise(script):\n" + body + `
try:
    exercise('test "$(jq -r test)" = go\n')
except Checked:
    pass
else:
    raise RuntimeError("the fixture did not execute Bash")
`
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-")
	cmd.Env = append(os.Environ(), "TEST_BASH="+bash, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Stdin = strings.NewReader(probe)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ci-complete fixture launcher: %v\n%s", err, out)
	}
}

// A module that replaces another one goes untidy in its OWN go.sum when the replaced module gains a
// requirement, while its own files stay untouched. The tidy guard therefore has to be selected by
// any go.mod or go.sum change and judge every module, and it must not be excluded as CI-only.
func TestTidyGuardIsSelectedByAnyModuleFileChange(t *testing.T) {
	script, err := os.ReadFile("../../../../hack/pre-pr.sh")
	if err != nil {
		t.Fatal(err)
	}
	var row string
	for _, line := range strings.Split(string(script), "\n") {
		if strings.HasPrefix(line, "go-mod-tidy|") {
			row = strings.TrimRight(line, "\r")
		}
	}
	if row == "" {
		t.Fatal("pre-pr.sh has no go-mod-tidy check")
	}
	// check_regex: everything after the third |, re-joined.
	fields := strings.Split(row, "|")
	selecting := regexp.MustCompile(strings.Join(fields[3:], "|"))
	for _, path := range []string{
		"backend/services/device-state/go.mod",
		"backend/services/device-state/go.sum",
		"backend/services/event-processing/go.sum",
		"go.work",
		"hack/check-go-mod-tidy.sh",
	} {
		if !selecting.MatchString(path) {
			t.Errorf("a change to %s does not select the tidy guard", path)
		}
	}
	for _, path := range []string{"backend/core/rdb/rdb.go", "docs/docs/index.md", "go.work.sum"} {
		if selecting.MatchString(path) {
			t.Errorf("a change to %s selects the tidy guard", path)
		}
	}
	if strings.Contains(string(script), "\ncheck-go-mod-tidy.sh|") {
		t.Error("check-go-mod-tidy.sh is still listed in EXCLUDED_GUARDS")
	}
	if !strings.Contains(string(script), "\nrun_go_mod_tidy() {") {
		t.Error("pre-pr.sh has no run_go_mod_tidy")
	}
}
