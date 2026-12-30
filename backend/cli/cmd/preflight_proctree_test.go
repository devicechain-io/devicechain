// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The helper process: this test binary, re-run as one of the roles below. A role is
// chosen by environment, which the command under test inherits from the test.
const (
	procTreeRoleEnv = "DCCTL_PROCTREE_ROLE"
	procTreePidsEnv = "DCCTL_PROCTREE_PIDS"
	// procTreeLine starts the one line of output a role that reports writes, so the
	// test framework's own output around it is never mistaken for it.
	procTreeLine = "proctree:"
)

// procTreeArgs runs TestProcTreeHelper, and nothing else, in this test binary.
var procTreeArgs = []string{"-test.run=^TestProcTreeHelper$", "-test.count=1"}

// TestProcTreeHelper is the helper's body. It does nothing unless a test started it.
//
//   - stall: prints an incomplete answer, records its pid and never exits.
//   - orphan: like child, but exits once the test is watching the grandchild.
//   - child: a command that spawns a grandchild holding its stdout and stderr open (an
//     exec credential plugin that kubectl started), records both pids, and stalls.
//   - grandchild: stalls.
//   - pgid: reports its pid, its process group and whether its stdin is the null device
//     (Unix; see preflight_proctree_unix_test.go).
func TestProcTreeHelper(t *testing.T) {
	switch os.Getenv(procTreeRoleEnv) {
	case "":
		return
	case "stall":
		fmt.Println("partial")
		if err := os.WriteFile(os.Getenv(procTreePidsEnv), fmt.Appendf(nil, "%d", os.Getpid()), 0o600); err != nil {
			os.Exit(4)
		}
		for {
			time.Sleep(time.Minute)
		}
	case "child", "orphan":
		gc := exec.Command(os.Args[0], procTreeArgs...)
		gc.Env = append(os.Environ(), procTreeRoleEnv+"=grandchild")
		gc.Stdout, gc.Stderr = os.Stdout, os.Stderr
		if err := gc.Start(); err != nil {
			os.Exit(3)
		}
		pids := os.Getenv(procTreePidsEnv)
		if err := os.WriteFile(pids+".tmp", fmt.Appendf(nil, "%d %d\n", os.Getpid(), gc.Process.Pid), 0o600); err != nil {
			os.Exit(4)
		}
		if err := os.Rename(pids+".tmp", pids); err != nil {
			os.Exit(4)
		}
		if os.Getenv(procTreeRoleEnv) == "child" {
			time.Sleep(time.Minute)
		} else {
			// Let the test open its Windows process handles before we exit.
			for {
				if _, err := os.Stat(pids + ".exit"); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		os.Exit(0)
	case "grandchild":
		time.Sleep(time.Minute)
		os.Exit(0)
	default:
		procTreeReport()
		os.Exit(0)
	}
}

// 🔴 ENDING A SCREEN COMMAND'S CONTEXT ENDS EVERYTHING IT SPAWNED. A cancelled command
// whose descendant still held its output was already given up on after
// commandWaitDelay; the descendant itself must not live on as an orphan. Both the
// command and its grandchild are gone within commandWaitDelay of the cancel, and the
// join returns.
func TestABoundCommandsWholeProcessTreeEndsWithItsContext(t *testing.T) {
	pids := filepath.Join(t.TempDir(), "pids")
	t.Setenv(procTreeRoleEnv, "child")
	t.Setenv(procTreePidsEnv, pids)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		runContext(ctx, os.Args[0], procTreeArgs...)
	}()
	childGone, grandchildGone := watchProcTree(t, pids, joined, time.After(30*time.Second))
	if childGone() || grandchildGone() {
		t.Fatal("the helper's tree ended before the cancel")
	}

	cancel()
	cancelled := time.Now()
	for !childGone() || !grandchildGone() {
		if time.Since(cancelled) > commandWaitDelay {
			t.Fatalf("%v after the cancel: command gone %v, grandchild gone %v", commandWaitDelay,
				childGone(), grandchildGone())
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-joined:
	case <-time.After(commandWaitDelay + 3*time.Second - time.Since(cancelled)):
		t.Fatal("the command was not joined after its tree had ended")
	}
}

// Open process handles while the helper is alive, before triggering its exit.
func watchProcTree(t *testing.T, pids string, done <-chan struct{}, watchdog <-chan time.Time) (func() bool, func() bool) {
	t.Helper()
	for {
		if b, err := os.ReadFile(pids); err == nil && len(b) > 0 {
			var child, grandchild int
			if os.Getenv(procTreeRoleEnv) == "stall" {
				if _, err := fmt.Sscan(string(b), &child); err != nil {
					t.Fatal(err)
				}
				return watchExit(t, child), func() bool { return true }
			}
			if _, err := fmt.Sscan(string(b), &child, &grandchild); err != nil {
				t.Fatalf("the helper recorded %q: %v", b, err)
			}
			return watchExit(t, child), watchExit(t, grandchild)
		}
		select {
		case <-done:
			t.Fatal("command ended before recording its pids")
		case <-watchdog:
			t.Fatal("helper never recorded its pids")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// parseProcTreeReport finds the helper's report line in out.
func parseProcTreeReport(t *testing.T, out string) []string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(l), procTreeLine); ok {
			return strings.Fields(rest)
		}
	}
	t.Fatalf("the helper reported nothing: %q", out)
	return nil
}

// 🔴 A SCREEN COMMAND IS BOUNDED ON ITS OWN, not only by the screen's context: one that
// never answers (a credential plugin waiting on input it will never get, an API server
// that accepts and stays silent) is ended at hostCommandTimeout, its whole tree with it,
// and reads as a command that failed.
func TestABoundCommandThatNeverAnswersIsEndedAtItsTimeout(t *testing.T) {
	old := hostCommandTimeout
	t.Cleanup(func() { hostCommandTimeout = old })
	hostCommandTimeout = 300 * time.Millisecond
	t.Setenv(procTreeRoleEnv, "grandchild") // stalls for a minute
	start := time.Now()
	out, timedOut := (&doctor{ctx: context.Background()}).run(os.Args[0], procTreeArgs...)
	if took := time.Since(start); took > hostCommandTimeout+commandWaitDelay {
		t.Fatalf("a command that never answered held the check for %v", took)
	}
	if !timedOut || out != "" {
		t.Fatalf("a command ended at its timeout answered %q", out)
	}
}

// expiringContext ends, as a deadline does, when the test says so.
type expiringContext struct {
	context.Context
	done chan struct{}
}

func (c expiringContext) Done() <-chan struct{} { return c.done }

func (c expiringContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// Exercise the real plain runner. The deadline arrives once the test is watching the
// processes, so that starting them is not on its clock; that a command is bounded from its
// launch is the test above. The watchdog also bounds a broken implementation, and watchExit
// cleans up any process it left running.
func TestPlainPreflightEndsHungCommandsAndTheirDescendants(t *testing.T) {
	for _, role := range []string{"stall", "child", "orphan"} {
		t.Run(role, func(t *testing.T) {
			old := hostCommandTimeout
			t.Cleanup(func() { hostCommandTimeout = old })
			hostCommandTimeout = time.Minute // never what ends it here
			pids := filepath.Join(t.TempDir(), "pids")
			t.Setenv(procTreeRoleEnv, role)
			t.Setenv(procTreePidsEnv, pids)
			ctx := expiringContext{Context: context.Background(), done: make(chan struct{})}
			expire := sync.OnceFunc(func() { close(ctx.done) })
			done := make(chan struct{})
			var out string
			var timedOut bool
			go func() {
				defer close(done)
				out, timedOut = (&doctor{ctx: ctx}).run(os.Args[0], procTreeArgs...)
			}()
			// Before hostCommandTimeout is put back, and before the next subtest.
			defer func() { expire(); <-done }()
			childGone, grandchildGone := watchProcTree(t, pids, done, time.After(30*time.Second))
			if role == "orphan" {
				if err := os.WriteFile(pids+".exit", nil, 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				expire()
			}
			watchdog := time.After(commandWaitDelay + time.Second)
			select {
			case <-done:
			case <-watchdog:
				t.Fatal("plain check still waiting for the command or its output pipe")
			}
			if role != "orphan" && (out != "" || !timedOut) {
				t.Errorf("got output %q, timeout %t", out, timedOut)
			}
			for !childGone() || !grandchildGone() {
				select {
				case <-watchdog:
					t.Fatalf("child gone %t, grandchild gone %t", childGone(), grandchildGone())
				case <-time.After(10 * time.Millisecond):
				}
			}
		})
	}
}
