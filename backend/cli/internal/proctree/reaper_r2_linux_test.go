// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package proctree

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const markerHelperEnv = "DCCTL_PROCTREE_MARKER_HELPER"

// TestMarkerHelper is an ordinary run of this binary: it says it ran as itself, and
// whether the reaper variable survived into it. It does nothing unless a test started it.
func TestMarkerHelper(t *testing.T) {
	if os.Getenv(markerHelperEnv) == "" {
		return
	}
	_, kept := os.LookupEnv(reaperEnv)
	_, _ = os.Stdout.WriteString("ordinary kept=" + strconv.FormatBool(kept))
	os.Exit(0)
}

// 🔴 THE VARIABLE ALONE NEVER MAKES A REAPER. An ordinary run that inherits the reaper's
// variable, empty, invalid, naming an ordinary descriptor, or even naming the write end
// of a pipe it was given, runs as itself and drops the variable.
func TestAnOrdinaryRunIgnoresTheReaperVariable(t *testing.T) {
	for _, v := range []string{"", "x", "0", "1", "2", "3", "03", "-1", "99"} {
		for _, withPipe := range []bool{false, true} {
			cmd := exec.Command(os.Args[0], "-test.run=^TestMarkerHelper$", "-test.count=1")
			cmd.Env = append(os.Environ(), markerHelperEnv+"=1", reaperEnv+"="+v)
			var out bytes.Buffer
			cmd.Stdout = &out
			var w *os.File
			if withPipe {
				r, pw, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = r.Close() }()
				w = pw
				cmd.ExtraFiles = []*os.File{w} // descriptor 3, the write end of a pipe
			}
			err := cmd.Run()
			if w != nil {
				_ = w.Close()
			}
			if err != nil || out.String() != "ordinary kept=false" {
				t.Errorf("%s=%q (pipe at 3: %v): ran as %q (%v), want an ordinary run without the variable",
					reaperEnv, v, withPipe, out.String(), err)
			}
		}
	}
}

// Reaper mode needs the internal argv AND a descriptor that is the write end of a pipe;
// either alone, or a descriptor of another kind, is not a reaper.
func TestReaperModeNeedsTheArgvAndAPipesWriteEnd(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close(); _ = w.Close() }()
	// Write-only, as the report's pipe end is: only its kind tells it apart.
	f, err := os.OpenFile(filepath.Join(t.TempDir(), "regular"), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	wfd, rfd, ffd := strconv.Itoa(int(w.Fd())), strconv.Itoa(int(r.Fd())), strconv.Itoa(int(f.Fd()))
	argv := []string{"dcctl-proctree-reaper", reaperArg, "/bin/true", "true"}
	for _, tc := range []struct {
		args []string
		v    string
		want bool
	}{
		{argv, wfd, true},
		{argv, rfd, false},
		{argv, ffd, false},
		{argv, "0" + wfd, false},
		{argv, "", false},
		{argv, "2", false},
		{argv[:3], wfd, false},
		{[]string{"dcctl", "install", "local", "x"}, wfd, false},
		{[]string{"dcctl", reaperArg + "x", "/bin/true", "true"}, wfd, false},
	} {
		if _, got := reaperDescriptor(tc.args, tc.v); got != tc.want {
			t.Errorf("args %q, %s=%q: reaper=%v, want %v", tc.args, reaperEnv, tc.v, got, tc.want)
		}
	}
}

// 🔴 A COMMAND'S SIGNAL IS PASSED ON AS ITSELF. The reaper dies of the very signal the
// command died of, by the kernel's default action, never as an exit status and never
// with the Go runtime's own handling (a SIGQUIT or SIGABRT goroutine dump on the
// command's stderr).
func TestTheReaperDiesOfTheCommandsSignal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGUSR1, syscall.SIGPIPE, syscall.SIGQUIT, syscall.SIGABRT} {
		name := strings.TrimPrefix(sigName(sig), "SIG")
		cmd := exec.Command("sh", "-c", "kill -"+name+" $$")
		cmd.Dir = t.TempDir() // where a core file would go
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := RunWith(context.Background(), cmd, Options{Sweep: true})
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Errorf("%s: RunWith returned %v", name, err)
			continue
		}
		ws, ok := exitErr.Sys().(syscall.WaitStatus)
		if !ok || !ws.Signaled() || ws.Signal() != sig {
			t.Errorf("%s: the run ended as %v (signaled %v), want death by %v", name, exitErr, ok && ws.Signaled(), sig)
		}
		if stderr.Len() != 0 {
			t.Errorf("%s: the run wrote to stderr: %.200q", name, stderr.String())
		}
	}
}

func sigName(s syscall.Signal) string {
	return map[syscall.Signal]string{syscall.SIGTERM: "SIGTERM", syscall.SIGUSR1: "SIGUSR1",
		syscall.SIGPIPE: "SIGPIPE", syscall.SIGQUIT: "SIGQUIT", syscall.SIGABRT: "SIGABRT"}[s]
}

// steppingClock is a clock that moves on by step every time it is read.
func steppingClock(step time.Duration) func() time.Time {
	t := time.Unix(1_000_000, 0)
	return func() time.Time {
		t = t.Add(step)
		return t
	}
}

// fakeChildren is a procfs of n processes whose parent is this process, at pids past any
// pid_max, so the SIGKILLs a scan sends reach nothing.
func fakeChildren(t *testing.T, n int) string {
	t.Helper()
	root := t.TempDir()
	stat := []byte("1 (sleep) S " + strconv.Itoa(os.Getpid()) + " 1 1 0")
	for i := 0; i < n; i++ {
		dir := filepath.Join(root, strconv.Itoa(1<<30+i))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "stat"), stat, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// 🔴 THE SCAN STOPS AT THE BUDGET. A process table larger than the budget allows is not
// read to its end: the scan stops when the deadline passes, and says it did not finish.
func TestTheReapersScanStopsAtTheBudget(t *testing.T) {
	old := procDir
	t.Cleanup(func() { procDir = old })
	procDir = fakeChildren(t, 3000)
	c := &cleanup{now: steppingClock(time.Millisecond)} // a budget of 1s is ~1000 reads
	c.begin()
	reads := 0
	clock := c.now
	c.now = func() time.Time { reads++; return clock() }
	if killChildren(c) {
		t.Fatal("a scan past its budget reads complete")
	}
	if reads > 1100 {
		t.Fatalf("the scan read the clock %d times past a deadline it reached at ~1000", reads)
	}
	// The counterweight: with time standing still the same scan finishes.
	still := &cleanup{now: func() time.Time { return time.Unix(1_000_000, 0) }}
	still.begin()
	if !killChildren(still) {
		t.Fatal("a scan within its budget reads incomplete")
	}
}

// 🔴 THE DRAIN STOPS AT THE BUDGET, AND THE BUDGET BEGINS WITH THE COMMAND'S REAP. A
// stream of exits that never runs dry (orphans exiting as fast as they are reaped) does
// not hold the drain past the deadline, and the deadline is set by reaping the command,
// not after the drain.
func TestTheReapersDrainStopsAtTheBudget(t *testing.T) {
	const command = 4242
	c := &cleanup{now: steppingClock(time.Millisecond)}
	n := 0
	endless := func(ws *syscall.WaitStatus) (int, error) {
		n++
		if n == 1 {
			return command, nil
		}
		return 100000 + n, nil // always another child to reap
	}
	done := make(chan bool, 1)
	var got bool
	go func() {
		_, g, ok := drain(command, c, c.begin, endless)
		got = g
		done <- ok
	}()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("a drain past its budget reads complete")
		}
		if !got {
			t.Fatal("the command's reap was lost")
		}
		if !c.started {
			t.Fatal("reaping the command did not begin the budget")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the drain did not stop at its budget")
	}
	// The counterweight: a drain that runs dry finishes.
	c2 := &cleanup{now: steppingClock(time.Millisecond)}
	m := 0
	dry := func(ws *syscall.WaitStatus) (int, error) {
		m++
		if m <= 3 {
			return 100000 + m, nil
		}
		return 0, nil
	}
	if _, _, ok := drain(command, c2, c2.begin, dry); !ok {
		t.Fatal("a drain that ran dry reads incomplete")
	}
}

// A scan the budget cut short makes the whole cleanup incomplete at once, whether the
// cleanup began with the command's reap or with a stop. The scan is a stand-in that
// reports it ran out of budget; wait4 is a stand-in too, so the real child used to wake
// the reaper's watcher is left for this test to reap. The budget itself is far off (a
// clock that stands still), so only the scan's answer can end the reap.
func TestTheReaperReportsAScanCutShort(t *testing.T) {
	const command = 4242
	short := func(*cleanup) bool { return false }
	farOff := func() *cleanup {
		at := time.Unix(1_000_000, 0)
		return &cleanup{now: func() time.Time { return at }, started: true, deadline: at.Add(time.Hour)}
	}
	type result struct{ ended, swept bool }
	within := func(f func() result) result {
		t.Helper()
		ch := make(chan result, 1)
		go func() { ch <- f() }()
		select {
		case r := <-ch:
			return r
		case <-time.After(3 * time.Second):
			t.Fatal("the reap went on after its scan was cut short")
			return result{}
		}
	}

	// Begun by the command's reap.
	child := exec.Command("true")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	n := 0
	once := func(ws *syscall.WaitStatus) (int, error) {
		n++
		if n == 1 {
			return command, nil
		}
		return 0, nil
	}
	r := within(func() result {
		_, ended, swept := reap(command, nil, farOff(), short, once)
		return result{ended, swept}
	})
	_ = child.Wait()
	if !r.ended || r.swept {
		t.Fatalf("after the command's reap: ended=%v swept=%v, want ended and not swept", r.ended, r.swept)
	}

	// Begun by a stop, while a child still runs.
	sleeper := exec.Command("sleep", "5")
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sleeper.Process.Kill(); _ = sleeper.Wait() }()
	term := make(chan os.Signal, 1)
	term <- syscall.SIGTERM
	none := func(*syscall.WaitStatus) (int, error) { return 0, nil }
	if r := within(func() result {
		_, ended, swept := reap(command, term, farOff(), short, none)
		return result{ended, swept}
	}); r.swept {
		t.Fatal("after a stop: a cut-short scan read as swept")
	}
}
