// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Pattern: start a fresh copy of the current test binary
// Use: Subprocess, RunInSubprocess
// Replaces: hand-built test filters and platform-specific child process launchers
// Example: backend/core/test/restarttest/restart.go re-executes one restart scenario
// Not for: external services with their own fixture launchers
package test

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// RunInSubprocess runs the current test in a fresh process so terminal cleanup
// cannot affect other tests. Call it before creating any fixture state:
//
//	if test.RunInSubprocess(t) { return }
//
// It returns true in the parent after the child passes, and false in the child.
func RunInSubprocess(t *testing.T) bool {
	t.Helper()
	const marker = "DC_TEST_SUBPROCESS"
	if os.Getenv(marker) == t.Name() {
		return false
	}
	cmd := Subprocess(t.Context(), t)
	cmd.Env = append(os.Environ(), marker+"="+t.Name())
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("isolated test failed: %v\n%s", err, output)
	}
	return true
}

// Subprocess builds a context-bounded command for exactly the current test or
// subtest. Callers arrange their own child marker and result handling.
func Subprocess(ctx context.Context, t *testing.T) *exec.Cmd {
	names := strings.Split(t.Name(), "/")
	for i, name := range names {
		names[i] = "^" + regexp.QuoteMeta(name) + "$"
	}
	return exec.CommandContext(ctx, os.Args[0], "-test.run="+strings.Join(names, "/"), "-test.count=1")
}
