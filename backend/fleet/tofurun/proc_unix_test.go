// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package tofurun

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A cancelled command is interrupted, not left to the end of the grace: tofu exits on the interrupt.
func TestCancelInterruptsRatherThanWaitingForTheGrace(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "sleep", "60")
	stop := controlProcess(cmd, 30*time.Second)
	defer stop()
	cmd.WaitDelay = 40 * time.Second
	require.NoError(t, cmd.Start())
	cancel()
	start := time.Now()
	_ = cmd.Wait()
	require.Less(t, time.Since(start), 5*time.Second, "the interrupt stopped it; the 30s grace was not waited out")
}

// A process that ignores the interrupt is killed, group and all, once the grace has passed.
func TestCancelKillsAStubbornGroupAfterTheGrace(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stubborn := func(ctx context.Context, marker string) *exec.Cmd {
		return exec.CommandContext(ctx, "sh", "-c", `trap '' INT; echo ready > "$1"; exec sleep 60`, "sh", filepath.Join(dir, marker))
	}
	leader := stubborn(ctx, "leader")
	stop := controlProcess(leader, 1*time.Second)
	defer stop()
	leader.WaitDelay = 20 * time.Second
	require.NoError(t, leader.Start())
	defer func() {
		if leader.ProcessState == nil {
			_ = leader.Process.Kill()
			_ = leader.Wait()
		}
	}()

	// Both members are direct children so the test can reap the whole group even if PID 1 never reaps.
	member := stubborn(t.Context(), "member")
	member.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: leader.Process.Pid}
	require.NoError(t, member.Start())
	memberDone := make(chan error, 1)
	go func() {
		memberDone <- member.Wait()
		close(memberDone)
	}()
	defer func() {
		_ = member.Process.Kill()
		<-memberDone
	}()

	require.Eventually(t, func() bool {
		for _, marker := range []string{"leader", "member"} {
			b, err := os.ReadFile(filepath.Join(dir, marker))
			if err != nil || string(b) != "ready\n" {
				return false
			}
		}
		return true
	}, 5*time.Second, 20*time.Millisecond)

	requireKilled := func(err error, name string) {
		t.Helper()
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr, "%s must exit by signal", name)
		require.Equal(t, syscall.SIGKILL, exitErr.Sys().(syscall.WaitStatus).Signal(), "%s must receive SIGKILL", name)
	}
	start := time.Now()
	cancel()
	leaderErr := leader.Wait()
	took := time.Since(start)
	require.GreaterOrEqual(t, took, 900*time.Millisecond, "the interrupt was ignored, so only the grace's end stops it")
	require.Less(t, took, 10*time.Second)
	requireKilled(leaderErr, "group leader")
	select {
	case err := <-memberDone:
		requireKilled(err, "second group member")
	case <-time.After(3 * time.Second):
		t.Fatal("second group member survived the group kill")
	}
}
