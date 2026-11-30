// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package proctree

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// Run starts cmd as the leader of a process group of its own and waits for it. If ctx
// ends first, the whole group is SIGKILLed and Run returns ctx's error once the leader
// has been reaped. cmd must not have been made with exec.CommandContext: Run is what
// binds it to ctx.
//
// SIGKILL at once, with no SIGTERM grace first: the callers' commands are read-only
// queries with nothing to tidy, a grace would spend the time a caller allows a stop,
// and a group member stopped by SIGTTIN or SIGTTOU (a background group that touched the
// terminal) only takes SIGTERM once it is continued, while SIGKILL ends it where it
// stands.
//
// The group is made in the child before it execs, so nothing the command spawns is
// outside it from the start. It is not the terminal's foreground group: give the
// command a stdin that is not the terminal (nil, the null device), or a read of it
// stops the group.
//
// RunWith is Run with Options (see each).
func RunWith(ctx context.Context, cmd *exec.Cmd, o Options) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	if o.NewSession {
		// A session leader leads its own group too; setpgid on it would fail.
		cmd.SysProcAttr.Setsid = true
	} else {
		cmd.SysProcAttr.Setpgid = true
	}
	if o.Sweep {
		if !CanSweep {
			// 🔴 REFUSED, NEVER IGNORED: a sweep that cannot be made here is not reported
			// as one that found nothing (see CanSweep).
			return ErrSweepUnsupported
		}
		if m := mark(cmd); m != "" {
			defer func() {
				// The sweep's own budget, not ctx: an Exit has ended ctx, and is exactly
				// when what the command left must be ended.
				sctx, cancel := context.WithTimeout(context.Background(), sweepBudget)
				defer cancel()
				if !sweep(sctx, m) {
					err = errors.Join(err, ErrSweepIncomplete)
				}
			}()
		}
	}
	// Linux only: the command is killed by the kernel if dcctl dies abruptly. The
	// goroutine stays locked to its thread until Run is done with the child.
	defer armParentDeath(cmd)()
	var rp *reaper
	if o.Sweep {
		// Linux: the command runs under a reaper of its own (reaper_linux.go), which ends
		// what the command leaves however it got away; the mark's sweep above is what is
		// left if the reaper itself is killed.
		var werr error
		if rp, werr = wrapInReaper(cmd); werr != nil {
			return werr
		}
		if rp != nil {
			defer rp.close()
			defer func() {
				if rp.running && !rp.complete {
					err = errors.Join(err, ErrSweepIncomplete)
				}
			}()
		}
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	if rp != nil {
		rp.started()
	}
	pid := cmd.Process.Pid
	// Nothing reaps the leader until cmd.Wait below, so until then pid (and the pgid it
	// names) is the command's: alive, or a zombie that holds both.
	exited := make(chan error, 1)
	go func() { exited <- waitExit(pid) }()
	select {
	case err := <-exited:
		if err != nil {
			// The exit cannot be watched without reaping: end the leader alone, through
			// exec, which is safe whenever it runs.
			return waitKillingLeader(ctx, cmd)
		}
		if o.EndTreeOnExit {
			// Unreaped, the leader still holds its pgid: the group is the command's.
			_ = signalGroup(pid)
		}
		werr := cmd.Wait()
		if rp != nil {
			if serr := rp.finish(); serr != nil {
				return serr // the command itself never started
			}
		}
		return werr
	case <-ctx.Done():
		if rp != nil {
			// The reaper ends the tree itself, adopted orphans and all: a group kill
			// alone would kill the reaper with the rest and hand what it adopted to
			// init. It gets half the sweep's budget; then the group is killed anyway
			// (its leader, the reaper, is still unreaped, so the pgid is still ours).
			rp.stop(pid)
			select {
			case err := <-exited:
				exited <- err
			case <-time.After(sweepBudget / 2):
			}
		}
		if err := signalGroup(pid); err != nil {
			_ = cmd.Process.Kill()
		}
		// The leader is SIGKILLed: its exit is seen before it is reaped, so the watcher
		// never outlives the pid it watches.
		<-exited
		_ = cmd.Wait()
		if rp != nil {
			_ = rp.finish()
		}
		return ctx.Err()
	}
}

// signalGroup SIGKILLs the process group pgid. A variable only so a test can see when
// it is called.
var signalGroup = func(pgid int) error {
	err := syscall.Kill(-pgid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil // the group has ended already
	}
	return err
}

// waitKillingLeader waits for cmd, killing only the leader if ctx ends first.
func waitKillingLeader(ctx context.Context, cmd *exec.Cmd) error {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		<-done
		return ctx.Err()
	}
}
