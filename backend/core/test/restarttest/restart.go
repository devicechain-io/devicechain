// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package restarttest verifies recovery across a hard process stop.
//
// Pattern: test one operation across a process restart
// Use: Run, Operation
// Replaces: per-service crash simulation and subprocess supervision
// Example: backend/services/event-management/processor/persist_restart_test.go interrupts a persistence batch before the broker ack
// Not for: storage server crashes or concurrent owners
package restarttest

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-microservice/test/handoffqual"
	"github.com/stretchr/testify/require"
)

// Operation supplies the durable input and the service code to exercise. Work
// calls checkpoint inline at "before-accept", "after-commit" and "before-ack".
// Check reads the stores after the kill and again after recovery (point == "").
// dir is private to a scenario and shared by its parent and both children.
type Operation struct {
	Setup func(t *testing.T, dir string)
	Work  func(t *testing.T, dir string, checkpoint func(string))
	Check func(t *testing.T, dir, point string)
}

const (
	childTest = "DC_RESTART_TEST"
	childDir  = "DC_RESTART_DIR"
	childStop = "DC_RESTART_STOP"
	parked    = "DC_RESTART_PARKED"
)

// Run kills a fresh child at each checkpoint, waits for its exit, and starts
// a replacement with the same stores. Call Run before allocating any fixtures.
func Run(t *testing.T, operation Operation) {
	t.Helper()
	for _, point := range []string{"before-accept", "after-commit", "before-ack"} {
		t.Run(point, func(t *testing.T) {
			if os.Getenv(childTest) == t.Name() {
				work(t, operation)
				return
			}
			dir := t.TempDir()
			operation.Setup(t, dir)

			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()
			cmd := dctest.Subprocess(ctx, t)
			cmd.Env = append(cmd.Environ(), childTest+"="+t.Name(), childDir+"="+dir, childStop+"="+point)
			killAtCheckpoint(t, cmd)
			operation.Check(t, dir, point)

			recovery, stop := context.WithTimeout(t.Context(), 60*time.Second)
			defer stop()
			cmd = dctest.Subprocess(recovery, t)
			cmd.Env = append(cmd.Environ(), childTest+"="+t.Name(), childDir+"="+dir, childStop+"=")
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "replacement process: %s", output)
			operation.Check(t, dir, "")
		})
	}
}

func work(t *testing.T, operation Operation) {
	dir, stop := os.Getenv(childDir), handoffqual.Point(os.Getenv(childStop))
	if stop == "" {
		operation.Work(t, dir, func(string) {})
		return
	}
	pause := handoffqual.ArmCheckpoint(stop)
	go func() {
		if pause.Wait(t.Context()) == nil {
			fmt.Println(parked)
		}
	}()
	operation.Work(t, dir, func(point string) {
		require.NoError(t, pause.Hit(t.Context(), handoffqual.Mark{Point: handoffqual.Point(point)}))
	})
	t.Fatalf("operation returned before checkpoint %q", stop)
}

func killAtCheckpoint(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	output, err := cmd.StdoutPipe()
	require.NoError(t, err)
	cmd.Stderr = cmd.Stdout
	require.NoError(t, cmd.Start())
	var log strings.Builder
	lines := bufio.NewScanner(output)
	for lines.Scan() {
		if lines.Text() == parked {
			killed := cmd.Process.Kill()
			exited := cmd.Wait()
			require.NoError(t, killed, "checkpoint reached but child could not be killed")
			require.IsType(t, (*exec.ExitError)(nil), exited)
			return
		}
		fmt.Fprintln(&log, lines.Text())
	}
	// Close the pipe on scanner error so Wait cannot hang on a blocked writer.
	_ = output.Close()
	exited := cmd.Wait()
	t.Fatalf("child did not park (scan %v, exit %v):\n%s", lines.Err(), exited, log.String())
}
