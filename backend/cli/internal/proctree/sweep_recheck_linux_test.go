// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package proctree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// pinnedProc is a procfs root holding one real process, pid, whose environ is a FIFO:
// each read of it is answered, in turn, by the next of reads. It reports how many reads
// were answered. A read that is never made leaves its writer waiting; cleanup releases it.
func pinnedProc(t *testing.T, pid int, reads ...string) (root string, answered func() int) {
	t.Helper()
	root = t.TempDir()
	dir := filepath.Join(root, strconv.Itoa(pid))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "environ")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	n := make(chan int, len(reads)+1)
	done := make(chan struct{})
	stop := make(chan struct{})
	// wait polls until cond holds, or reports false once cleanup has begun.
	wait := func(cond func() bool) bool {
		for !cond() {
			select {
			case <-stop:
				return false
			case <-time.After(time.Millisecond):
			}
		}
		return true
	}
	go func() {
		defer close(done)
		for i, r := range reads {
			// One write per read: the next is not offered until the reader of the last
			// has closed it, or that reader would read both. A reader still waiting in
			// open holds no descriptor yet, so this never waits on the next reader.
			if !wait(func() bool { return heldOpen(fifo) == 0 }) {
				return
			}
			f, err := os.OpenFile(fifo, os.O_WRONLY, 0)
			if err != nil {
				return
			}
			_, _ = f.WriteString(r)
			// The writer's open returns once a reader is inside its own open, before
			// that reader's descriptor exists. Closing now could let the check above
			// see the path unheld and append the next answer to this reader's pipe.
			// The reader reads to EOF, so it holds its descriptor until this close.
			held := wait(func() bool { return heldOpen(fifo) >= 2 })
			_ = f.Close()
			if !held {
				return
			}
			n <- i + 1
		}
	}()
	t.Cleanup(func() {
		close(stop)
		// Release a writer still waiting for a read the sweep never made, and a reader
		// still waiting for a writer (a sweep a timed-out test left behind).
		for {
			select {
			case <-done:
				return
			default:
			}
			if f, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
				_ = f.Close()
			}
			if f, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
				_ = f.Close()
			}
			select {
			case <-done:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	})
	got := 0
	// It waits a moment for a read in flight to be counted.
	return root, func() int {
		deadline := time.After(time.Second)
		for got < len(reads) {
			select {
			case v := <-n:
				got = v
			case <-deadline:
				return got
			}
		}
		return got
	}
}

// heldOpen counts the descriptors this process holds open on path.
func heldOpen(path string) int {
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return 0
	}
	held := 0
	for _, fd := range fds {
		if target, err := os.Readlink("/proc/self/fd/" + fd.Name()); err == nil && target == path {
			held++
		}
	}
	return held
}

// sweepWithin runs the sweep, failing the test rather than hanging the package when a
// read of the FIFO environ never completes.
func sweepWithin(t *testing.T, ctx context.Context, m string) bool {
	t.Helper()
	ok := make(chan bool, 1)
	go func() { ok <- sweep(ctx, m) }()
	select {
	case v := <-ok:
		return v
	case <-time.After(20 * time.Second):
		t.Fatal("the sweep did not return: a read of the environment never completed")
		return false
	}
}

// startSleeper is a real process of this user, ended at cleanup, and a channel closed when
// it exits.
func startSleeper(t *testing.T) (*exec.Cmd, <-chan struct{}) {
	t.Helper()
	c := exec.Command("sleep", "60")
	if err := c.Start(); err != nil {
		t.Skipf("no sleep binary: %v", err)
	}
	exited := make(chan struct{})
	go func() { _ = c.Wait(); close(exited) }()
	t.Cleanup(func() {
		_ = c.Process.Kill()
		<-exited
	})
	return c, exited
}

// 🔴 A PID WHOSE MARK WENT AWAY BETWEEN THE SCAN AND THE PIN IS NEVER SIGNALLED. The
// first read of the process's environment carries the mark; the read through the pin
// (the pid reused by an unrelated process) does not. The sweep must read it again and
// leave the process alone.
func TestASweepNeverSignalsAPidWhoseMarkWentAway(t *testing.T) {
	c, exited := startSleeper(t)
	root, answered := pinnedProc(t, c.Process.Pid,
		"HOME=/root\x00"+testMark+"\x00", // the scan
		"HOME=/root\x00PATH=/bin\x00")    // the re-read through the pin: another process
	withProcRoot(t, root)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !sweepWithin(t, ctx, testMark) {
		t.Fatal("the sweep reads incomplete")
	}
	select {
	case <-exited:
		t.Fatal("a process whose mark was gone when it was pinned was signalled")
	case <-time.After(300 * time.Millisecond):
	}
	if n := answered(); n != 2 {
		t.Errorf("the environment was read %d times, want the scan and the re-read through the pin", n)
	}
}

// The control: a process still marked when it is pinned is ended.
func TestASweepSignalsAPidStillMarkedWhenPinned(t *testing.T) {
	c, exited := startSleeper(t)
	marked := "HOME=/root\x00" + testMark + "\x00"
	root, answered := pinnedProc(t, c.Process.Pid, marked, marked)
	withProcRoot(t, root)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !sweepWithin(t, ctx, testMark) {
		t.Fatal("the sweep reads incomplete")
	}
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("a process still marked when pinned outlived the sweep")
	}
	if n := answered(); n != 2 {
		t.Errorf("the environment was read %d times, want 2", n)
	}
}
