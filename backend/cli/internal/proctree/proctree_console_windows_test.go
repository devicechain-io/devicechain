// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package proctree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

const consoleReportEnv = "DCCTL_PROCTREE_TEST_CONSOLE"

var (
	procGetConsoleProcessList = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleProcessList")
	procAllocConsole          = windows.NewLazySystemDLL("kernel32.dll").NewProc("AllocConsole")
	procFreeConsole           = windows.NewLazySystemDLL("kernel32.dll").NewProc("FreeConsole")
)

// consoleProcesses is every process attached to this process's console; none when it
// has no console.
func consoleProcesses() []uint32 {
	ids := make([]uint32, 256)
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)))
	if int(n) > len(ids) {
		n = 0
	}
	return ids[:n]
}

// TestConsoleHelper is a command that writes the pids attached to its console, then
// exits. It does nothing unless a test started it.
func TestConsoleHelper(t *testing.T) {
	out := os.Getenv(consoleReportEnv)
	if out == "" {
		return
	}
	var b strings.Builder
	for _, id := range consoleProcesses() {
		b.WriteString(strconv.FormatUint(uint64(id), 10) + "\n")
	}
	_ = os.WriteFile(out, []byte(b.String()), 0o600)
	os.Exit(0)
}

// consoleOf runs the console helper through RunWith with o, and returns the pids
// attached to the helper's console and the flags the helper was created with.
func consoleOf(t *testing.T, o Options) (pids []uint32, flags uint32) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "console")
	cmd := exec.Command(os.Args[0], "-test.run=^TestConsoleHelper$", "-test.count=1")
	cmd.Env = append(os.Environ(), consoleReportEnv+"="+out)
	if err := RunWith(context.Background(), cmd, o); err != nil {
		t.Fatalf("RunWith returned %v", err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("the helper never reported: %v", err)
	}
	for _, f := range strings.Fields(string(b)) {
		id, err := strconv.ParseUint(f, 10, 32)
		if err != nil {
			t.Fatalf("the helper reported %q", b)
		}
		pids = append(pids, uint32(id))
	}
	return pids, cmd.SysProcAttr.CreationFlags
}

// 🔴 A NEW-SESSION COMMAND HAS NO CONSOLE OF DCCTL'S. It is created with no console
// window (CREATE_NO_WINDOW), so the console it has is its own and not dcctl's: it cannot
// read dcctl's console, nor be sent dcctl's Ctrl+C. It is also the leader of a process
// group of its own (CREATE_NEW_PROCESS_GROUP), which nothing else can show from inside
// a console it does not share, so that flag is read from the creation flags.
func TestANewSessionCommandSharesNoConsoleWithDcctl(t *testing.T) {
	if len(consoleProcesses()) == 0 {
		// Without a console of its own the counterweight below proves nothing: a plain
		// child would be given a new console too. So this test makes one.
		if r, _, err := procAllocConsole.Call(); r == 0 {
			t.Fatalf("this test process has no console and cannot make one: %v", err)
		}
		t.Cleanup(func() { _, _, _ = procFreeConsole.Call() })
	}
	self := uint32(os.Getpid())

	pids, flags := consoleOf(t, Options{NewSession: true})
	if slices.Contains(pids, self) {
		t.Errorf("a new-session command shares dcctl's console (%v)", pids)
	}
	if flags&windows.CREATE_NO_WINDOW == 0 {
		t.Errorf("a new-session command was created without CREATE_NO_WINDOW (flags %#x)", flags)
	}
	if flags&windows.CREATE_NEW_PROCESS_GROUP == 0 {
		t.Errorf("a new-session command was created without CREATE_NEW_PROCESS_GROUP (flags %#x)", flags)
	}

	// The counterweight: without NewSession the command shares dcctl's console, so the
	// console list does tell the two apart.
	pids, flags = consoleOf(t, Options{})
	if !slices.Contains(pids, self) {
		t.Errorf("a plain command does not share dcctl's console (%v): the check above proves nothing", pids)
	}
	if flags&(windows.CREATE_NO_WINDOW|windows.CREATE_NEW_PROCESS_GROUP) != 0 {
		t.Errorf("a plain command was created with the new-session flags (flags %#x)", flags)
	}
}
