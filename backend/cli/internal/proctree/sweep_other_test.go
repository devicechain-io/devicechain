// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build unix && !linux

package proctree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// 🔴 NO SWEEP IS PRETENDED. Where none can be made (macOS), RunWith refuses Options.Sweep
// and runs nothing, rather than run the command unswept and report it clean; the same
// command without the option runs.
func TestASweepThatCannotBeMadeIsRefused(t *testing.T) {
	if CanSweep {
		t.Fatal("CanSweep is true on a platform with no sweep")
	}
	ran := filepath.Join(t.TempDir(), "ran")
	err := RunWith(context.Background(), exec.Command("touch", ran), Options{Sweep: true})
	if !errors.Is(err, ErrSweepUnsupported) {
		t.Fatalf("RunWith with Sweep returned %v, want ErrSweepUnsupported", err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("a refused sweep still ran the command")
	}
	if err := RunWith(context.Background(), exec.Command("touch", ran), Options{}); err != nil {
		t.Fatalf("without Sweep, RunWith returned %v", err)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Fatal("without Sweep, the command did not run")
	}
}
