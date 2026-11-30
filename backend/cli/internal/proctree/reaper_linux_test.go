// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package proctree

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The bare-escape helper: this test binary, re-run. As "bare-leader" it starts a shell
// that leads a session of its own (out of the command's group and session) with an
// EMPTY environment (no sweep mark to be found by), waits until that shell has written
// its pid, and exits; as "bare-stall" it does the same and then stalls instead of
// exiting. The shell execs sleep, so the escapee is a plain process with nothing of the
// run left on it but its ancestry.
const bareRoleEnv = "DCCTL_PROCTREE_BARE_ROLE"

func TestBareEscapeHelper(t *testing.T) {
	role := os.Getenv(bareRoleEnv)
	if role == "" {
		return
	}
	pidFile := os.Getenv(escapePidEnv)
	c := exec.Command("/bin/sh", "-c", `echo $$ > "$1.tmp" && mv "$1.tmp" "$1" && exec sleep 300`, "sh", pidFile)
	c.Env = []string{}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		os.Exit(3)
	}
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(pidFile); err == nil {
			if role == "bare-stall" {
				time.Sleep(time.Minute)
			}
			os.Exit(0)
		}
	}
	os.Exit(4)
}

// bareEscapee runs the helper in role through RunWith with every option, and returns
// RunWith's error and the escapee's pid. The escapee is killed at cleanup if it is
// still there.
func bareEscapee(t *testing.T, role string) (int, error) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "escaped")
	cmd := exec.Command(os.Args[0], "-test.run=^TestBareEscapeHelper$", "-test.count=1")
	cmd.Env = append(os.Environ(), bareRoleEnv+"="+role, escapePidEnv+"="+pidFile)
	err := RunWith(context.Background(), cmd, Options{NewSession: true, EndTreeOnExit: true, Sweep: true})
	b, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		t.Fatalf("the escapee never reported (RunWith: %v): %v", err, rerr)
	}
	pid, aerr := strconv.Atoi(strings.TrimSpace(string(b)))
	if aerr != nil {
		t.Fatalf("the escapee reported %q", b)
	}
	t.Cleanup(func() {
		if running(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	return pid, err
}

// carriesMark reports whether pid's environment holds any sweep mark at all.
func carriesMark(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	return err == nil && bytes.Contains(b, []byte(sweepEnv+"="))
}

// 🔴 A DESCENDANT THAT LEAVES THE SESSION AND CLEARS ITS ENVIRONMENT IS STILL ENDED. It
// escapes the group kill (a session of its own) and the mark's sweep (no environment),
// and its parent exits, which orphans it: the run's reaper adopts it and ends it before
// RunWith returns, and the run is reported complete because it is.
func TestTheReaperEndsADescendantThatLeftTheSessionAndClearedItsEnvironment(t *testing.T) {
	pid, err := bareEscapee(t, "bare-leader")
	if err != nil {
		t.Fatalf("RunWith returned %v", err)
	}
	if !waitFor(5*time.Second, func() bool { return !running(pid) }) {
		t.Fatalf("escapee %d (setsid, empty environment) outlived the run", pid)
	}
}

// The negative control: the same escape with no reaper leaves the escapee running, and
// without the mark, so nothing but the reaper can have ended it above.
func TestControlWithoutTheReaperABareEscapeeSurvives(t *testing.T) {
	reaperEnabled = false
	t.Cleanup(func() { reaperEnabled = true })
	pid, err := bareEscapee(t, "bare-leader")
	if err != nil {
		t.Fatalf("RunWith returned %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if !running(pid) {
		t.Fatalf("escapee %d ended without a reaper: the reaper test proves nothing", pid)
	}
	if carriesMark(pid) {
		t.Fatalf("escapee %d carries a sweep mark: it did not clear its environment", pid)
	}
}

// 🔴 AN EXIT ENDS IT TOO. The context ends while the command still runs, with the
// escapee already out: RunWith returns the context's error promptly, and the reaper,
// asked to stop rather than killed, has ended the escapee.
func TestTheReaperEndsABareEscapeeWhenTheContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pidFile := filepath.Join(t.TempDir(), "escaped")
	cmd := exec.Command(os.Args[0], "-test.run=^TestBareEscapeHelper$", "-test.count=1")
	cmd.Env = append(os.Environ(), bareRoleEnv+"=bare-stall", escapePidEnv+"="+pidFile)
	go func() {
		for i := 0; i < 2000; i++ {
			if _, err := os.Stat(pidFile); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()
	start := time.Now()
	err := RunWith(ctx, cmd, Options{NewSession: true, EndTreeOnExit: true, Sweep: true})
	took := time.Since(start)
	b, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		t.Fatalf("the escapee never reported (RunWith: %v): %v", err, rerr)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	t.Cleanup(func() {
		if pid > 0 && running(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrSweepIncomplete) {
		t.Fatalf("RunWith returned %v, want the context's error and a complete sweep", err)
	}
	if !waitFor(5*time.Second, func() bool { return !running(pid) }) {
		t.Fatalf("escapee %d outlived a cancelled run", pid)
	}
	if took > 3*time.Second {
		t.Fatalf("a cancelled run took %v to return", took)
	}
}

// The reaper is invisible to the caller: the command's exit status, its death by a
// signal, and a command that cannot be executed all read as they would without it.
func TestTheReaperPassesOnWhatTheCommandDid(t *testing.T) {
	var exitErr *exec.ExitError
	err := RunWith(context.Background(), exec.Command("sh", "-c", "exit 7"), Options{Sweep: true})
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 7 || errors.Is(err, ErrSweepIncomplete) {
		t.Fatalf("exit 7 read as %v", err)
	}
	err = RunWith(context.Background(), exec.Command("sh", "-c", "kill -TERM $$"), Options{Sweep: true})
	if !errors.As(err, &exitErr) {
		t.Fatalf("a signalled command read as %v", err)
	}
	if ws, ok := exitErr.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGTERM {
		t.Fatalf("a command killed by SIGTERM read as %v", exitErr)
	}
	missing := filepath.Join(t.TempDir(), "no-such-plugin")
	err = RunWith(context.Background(), exec.Command(missing), Options{Sweep: true})
	if !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrSweepIncomplete) {
		t.Fatalf("a command that does not exist read as %v", err)
	}
	var pathErr *fs.PathError
	if !errors.As(err, &pathErr) || pathErr.Path != missing {
		t.Fatalf("a command that does not exist is not named: %v", err)
	}
	var out bytes.Buffer
	cmd := exec.Command("sh", "-c", `printf '%s' "$0"`, "argv0-kept")
	cmd.Stdout = &out
	if err := RunWith(context.Background(), cmd, Options{Sweep: true}); err != nil || out.String() != "argv0-kept" {
		t.Fatalf("the command's arguments or output did not pass through: %v, %q", err, out.String())
	}
}

// The reaper's own variable never reaches the command, so nothing the command starts
// takes itself for a reaper.
func TestTheCommandDoesNotInheritTheReaperVariable(t *testing.T) {
	var out bytes.Buffer
	cmd := exec.Command("sh", "-c", `env`)
	cmd.Env = append(os.Environ(), reaperEnv+"=99")
	cmd.Stdout = &out
	if err := RunWith(context.Background(), cmd, Options{Sweep: true}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), reaperEnv+"=") {
		t.Fatalf("the command was given %s", reaperEnv)
	}
	if !strings.Contains(out.String(), sweepEnv+"=") {
		t.Fatal("the command lost the rest of its environment")
	}
}

const (
	dyingSweptEnv    = "PROCTREE_REAPER_DYING_PARENT"
	dyingSweptOffEnv = "PROCTREE_REAPER_DYING_PARENT_OFF"
)

// init turns the test binary into a parent that runs the bare-stall helper swept, waits
// until the escapee is out, and SIGKILLs itself: no deferred cleanup of its own runs, so
// only the reaper (told by its parent-death signal) can end the escapee.
func init() {
	if os.Getenv(dyingSweptEnv) == "" {
		return
	}
	if os.Getenv(dyingSweptOffEnv) != "" {
		reaperEnabled = false
	}
	pidFile := os.Getenv(escapePidEnv)
	cmd := exec.Command(os.Args[0], "-test.run=^TestBareEscapeHelper$", "-test.count=1")
	// Without this parent's own variables, or the command (this binary again) would be
	// another dying parent.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, dyingSweptEnv+"=") && !strings.HasPrefix(kv, dyingSweptOffEnv+"=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, bareRoleEnv+"=bare-stall")
	go func() {
		_ = RunWith(context.Background(), cmd, Options{NewSession: true, EndTreeOnExit: true, Sweep: true})
	}()
	for i := 0; i < 1000; i++ {
		if _, err := os.Stat(pidFile); err == nil {
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		}
		time.Sleep(20 * time.Millisecond)
	}
	os.Exit(3)
}

// runDyingSweptParent starts that parent, waits for it to die, and returns the escapee.
func runDyingSweptParent(t *testing.T, reaperOff bool) int {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "escaped")
	h := exec.Command(os.Args[0], "-test.run=^$")
	h.Env = append(os.Environ(), dyingSweptEnv+"=1", escapePidEnv+"="+pidFile)
	if reaperOff {
		h.Env = append(h.Env, dyingSweptOffEnv+"=1")
	}
	err := h.Run()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != -1 {
		t.Fatalf("the parent did not die by signal: %v", err)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if running(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	return pid
}

// 🔴 A BARE ESCAPEE DOES NOT OUTLIVE DCCTL KILLED OUTRIGHT. dcctl is SIGKILLed while the
// command runs: the reaper's parent-death signal asks it to end the tree, and it ends
// the escapee it adopts, which the command's own parent-death signal never reaches.
func TestABareEscapeeDiesWithAParentKilledAbruptly(t *testing.T) {
	pid := runDyingSweptParent(t, false)
	if !waitFor(5*time.Second, func() bool { return !running(pid) }) {
		t.Fatalf("escapee %d outlived its killed parent", pid)
	}
}

// The negative control: with no reaper the same death leaves the escapee running.
func TestControlWithoutTheReaperABareEscapeeOutlivesAKilledParent(t *testing.T) {
	pid := runDyingSweptParent(t, true)
	time.Sleep(500 * time.Millisecond)
	if !running(pid) {
		t.Fatalf("escapee %d ended with its parent without a reaper: the test above proves nothing", pid)
	}
}

// What the reaper reports is read strictly: only its word that the tree ended makes the
// run complete, a command it could not execute reads as os/exec would have said it, and
// no report at all (a reaper that was killed) is never taken for a complete one.
func TestTheReapersReportIsReadStrictly(t *testing.T) {
	for _, tc := range []struct {
		report   string
		complete bool
		err      error
	}{
		{"0 1\n", true, nil},
		{"0 0\n", false, nil},
		{"", false, nil},
		{"garbage", false, nil},
		{"2 0\n", true, syscall.ENOENT},
		{"-1 0\n", true, errReaperUnavailable},
	} {
		rp := &reaper{path: "/plugin", status: make(chan string, 1)}
		rp.status <- tc.report
		err := rp.finish()
		if rp.complete != tc.complete {
			t.Errorf("report %q: complete=%v, want %v", tc.report, rp.complete, tc.complete)
		}
		if (err == nil) != (tc.err == nil) || (tc.err != nil && !errors.Is(err, tc.err)) {
			t.Errorf("report %q: error %v, want %v", tc.report, err, tc.err)
		}
	}
}

// 🔴 A REAPER THAT DIES WITHOUT REPORTING LEAVES THE RUN INCOMPLETE. The command kills its
// own parent, the reaper, outright: whatever it adopted is out of anyone's reach, so the
// run is never reported clean.
func TestAKilledReaperLeavesTheRunIncomplete(t *testing.T) {
	err := RunWith(context.Background(), exec.Command("sh", "-c", "kill -KILL $PPID; sleep 5"), Options{Sweep: true})
	if !errors.Is(err, ErrSweepIncomplete) {
		t.Fatalf("RunWith returned %v after its reaper was killed", err)
	}
}
