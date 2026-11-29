// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package proctree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const (
	helperEnv    = "PROCTREE_PDEATHSIG_HELPER"
	helperPIDEnv = "PROCTREE_PDEATHSIG_PIDFILE"
	helperOffEnv = "PROCTREE_PDEATHSIG_OFF"
)

// init turns the test binary into the process the tests below start, before any test
// runs (a skipped Test function would trip the gate's silent-skip check). The helper
// runs a long-lived command through Run, waits until the command has reported its pid,
// then kills itself with SIGKILL, so no deferred cleanup runs.
func init() {
	// Pin the main goroutine to the main OS thread. A locked goroutine that exits
	// retires its thread, except on the main thread, which the runtime keeps. Without
	// this pin a test's locked goroutine can land on the main thread, and then the
	// thread-bound control below never sees its thread exit.
	runtime.LockOSThread()
	if os.Getenv(helperEnv) != "" {
		dyingParent()
	}
}

func dyingParent() {
	if os.Getenv(helperOffEnv) != "" {
		pdeathsigEnabled = false
	}
	pidfile := os.Getenv(helperPIDEnv)
	cmd := exec.Command("sh", "-c", `echo $$ > "$1.tmp" && mv "$1.tmp" "$1" && exec sleep 300`, "sh", pidfile)
	go func() { _ = Run(context.Background(), cmd) }()
	for i := 0; i < 500; i++ {
		if _, err := os.Stat(pidfile); err == nil {
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		}
		time.Sleep(20 * time.Millisecond)
	}
	os.Exit(3)
}

// runDyingParent starts the helper, waits for it to die, and returns the pid of the
// command it had started.
func runDyingParent(t *testing.T, pdeathsigOff bool) int {
	t.Helper()
	pidfile := filepath.Join(t.TempDir(), "child.pid")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := exec.Command(exe, "-test.run=^$")
	h.Env = append(os.Environ(), helperEnv+"=1", helperPIDEnv+"="+pidfile)
	if pdeathsigOff {
		h.Env = append(h.Env, helperOffEnv+"=1")
	}
	err = h.Run()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != -1 {
		t.Fatalf("helper did not die by signal: %v", err)
	}
	b, err := os.ReadFile(pidfile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	return pid
}

// running reports whether pid is a live process (a zombie awaiting a reaper is dead).
func running(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	return i >= 0 && i+2 < len(s) && s[i+2] != 'Z'
}

func waitFor(d time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return cond()
}

// 🔴 A COMMAND DOES NOT OUTLIVE A PARENT THAT DIED WITHOUT CLEANING UP. The parent is
// SIGKILLed while Run is waiting, so no deferred sweep and no ctx cancel can happen;
// only the kernel's parent-death signal can end the command.
func TestACommandDiesWithItsParentKilledAbruptly(t *testing.T) {
	pid := runDyingParent(t, false)
	if !waitFor(5*time.Second, func() bool { return !running(pid) }) {
		t.Fatalf("command %d outlived its parent", pid)
	}
}

// The negative control for the test above: the identical scenario with the signal off
// leaves the command running, so the test above is judging Pdeathsig and nothing else.
func TestControlWithoutPdeathsigACommandOutlivesItsParent(t *testing.T) {
	pid := runDyingParent(t, true)
	time.Sleep(500 * time.Millisecond)
	if !running(pid) {
		t.Fatalf("command %d ended with its parent although the signal was off: the parent-death test proves nothing", pid)
	}
}

// 🔴 THE SIGNAL FOLLOWS THE CREATING THREAD. A child forked from a thread that then
// exits is killed by the kernel while its parent process is healthy. This is the
// hazard the thread lock in armParentDeath exists for, shown without it.
func TestControlPdeathsigIsBoundToTheCreatingThread(t *testing.T) {
	cmd := exec.Command("sleep", "300")
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // never unlocked: the thread ends with the goroutine
		started <- cmd.Start()
	}()
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if !waitFor(5*time.Second, func() bool { return !running(pid) }) {
		t.Fatal("a child of an exited thread survived: Pdeathsig is not thread-bound here, so the lock is unneeded")
	}
}

// A command is not killed early while its parent lives, under goroutine and thread
// churn: locked goroutines that exit retire their threads all through the run.
func TestACommandIsNotKilledEarlyWhileItsParentLives(t *testing.T) {
	cmd := exec.Command("sh", "-c", `echo $$ > "$1" && sleep 2`, "sh", filepath.Join(t.TempDir(), "pid"))
	pidfile := cmd.Args[len(cmd.Args)-1]
	done := make(chan error, 1)
	go func() { done <- Run(context.Background(), cmd) }()

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				var inner sync.WaitGroup
				for j := 0; j < 20; j++ {
					inner.Add(1)
					go func() { // a locked goroutine that exits retires its thread
						defer inner.Done()
						runtime.LockOSThread()
						time.Sleep(time.Millisecond)
					}()
				}
				inner.Wait()
				runtime.GC()
			}
		}()
	}
	var pid int
	if !waitFor(5*time.Second, func() bool {
		b, err := os.ReadFile(pidfile)
		p, aerr := strconv.Atoi(strings.TrimSpace(string(b)))
		pid = p
		return err == nil && aerr == nil
	}) {
		t.Fatal("command never reported its pid")
	}
	time.Sleep(1200 * time.Millisecond)
	alive := running(pid)
	close(stop)
	wg.Wait()
	if !alive {
		t.Fatal("command was killed before its time while the parent lived")
	}
	if err := <-done; err != nil {
		t.Fatalf("Run = %v, want the command's own clean exit", err)
	}
}
