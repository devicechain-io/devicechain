// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package proctree

import (
	"os/exec"
	"runtime"
	"syscall"
)

// pdeathsigEnabled is a variable only so a test can run the negative control (the same
// parent death with the signal off, which must leave the child running).
var pdeathsigEnabled = true

// armParentDeath makes the kernel SIGKILL cmd's process if dcctl dies without running
// any of its cleanup (SIGKILL, an OOM kill, a crash), and returns what Run calls when
// the child is gone. Without it Run's group sweep, which needs a living parent, never
// happens and the command is left running.
//
// 🔴 PDEATHSIG FOLLOWS THE OS THREAD, NOT THE PROCESS. The kernel sends the signal when
// the thread that created the child exits, so a Go goroutine that forks and is then
// rescheduled onto, or whose thread is retired from, another thread can have its child
// killed while dcctl is perfectly healthy. The calling goroutine is therefore locked to
// its thread (runtime.LockOSThread) from before Start until Run is finished with the
// child, and the returned function unlocks it. A locked goroutine that blocks keeps
// its thread parked with it, so the thread outlives the child's whole run.
//
// What this does NOT cover, so nobody reads it as a guarantee that the tree dies with
// dcctl:
//   - Only the command itself carries the signal. Pdeathsig is cleared across fork,
//     so a grandchild (what a credential plugin spawned) does NOT inherit it: it is
//     left running unless the command was killed by something that also ends its
//     group. A swept run (Options.Sweep) is the exception: its leader is the run's
//     reaper, whose parent-death signal is SIGTERM instead, on which it ends every
//     descendant it has (reaper_linux.go).
//   - The kernel clears it when the command execs a set-uid, set-gid or
//     file-capability binary, so a privileged command is not covered.
//   - Linux only. macOS has no equivalent (there a parent killed with no chance to
//     clean up leaves the group behind), and Windows relies on its job object.
func armParentDeath(cmd *exec.Cmd) (release func()) {
	if !pdeathsigEnabled {
		return func() {}
	}
	runtime.LockOSThread()
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
	return runtime.UnlockOSThread
}
