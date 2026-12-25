// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// scriptedKo replaces the ko command with a sequence of outputs and returns the call count.
func scriptedKo(t *testing.T, results ...string) *int {
	t.Helper()
	oldAttempt, oldUnit := koAttempt, koRetryUnit
	t.Cleanup(func() { koAttempt, koRetryUnit = oldAttempt, oldUnit })
	koRetryUnit = time.Millisecond
	calls := 0
	koAttempt = func(context.Context, string, []string, ...string) (string, error) {
		defer func() { calls++ }()
		i := min(calls, len(results)-1)
		if results[i] == "" {
			return "", nil
		}
		return results[i], errors.New("exit status 1")
	}
	return &calls
}

func koRun(t *testing.T) error {
	t.Helper()
	return koBuild(t.Context(), t.TempDir(), &State{ImageVersion: "dev"}, t.TempDir(), "registry.example/org/operator")
}

const cgrLimit = "Error: ... GET https://cgr.dev/v2/: UNAVAILABLE: Rate exceeded"

func TestKoBuildRetriesARegistryRateLimitThenSucceeds(t *testing.T) {
	calls := scriptedKo(t, cgrLimit, cgrLimit, "")
	if err := koRun(t); err != nil {
		t.Fatal(err)
	}
	if *calls != 3 {
		t.Fatalf("ko ran %d times, want 3", *calls)
	}
}

func TestKoBuildDoesNotRetryAnyOtherFailure(t *testing.T) {
	for _, out := range []string{"main.go:3:1: syntax error", "unauthorized: authentication required", "manifest unknown"} {
		calls := scriptedKo(t, out, "")
		err := koRun(t)
		if err == nil || !strings.Contains(err.Error(), out) {
			t.Fatalf("%q: error = %v, want the failure itself", out, err)
		}
		if *calls != 1 {
			t.Fatalf("%q: ko ran %d times, want 1", out, *calls)
		}
	}
}

func TestKoBuildRateLimitRetriesAreBoundedAndTheErrorSurvives(t *testing.T) {
	calls := scriptedKo(t, cgrLimit)
	err := koRun(t)
	if err == nil || !strings.Contains(err.Error(), "Rate exceeded") {
		t.Fatalf("error = %v, want the registry's own words", err)
	}
	if *calls != koBuildAttempts {
		t.Fatalf("ko ran %d times, want %d", *calls, koBuildAttempts)
	}
}

func TestKoBuildStopsRetryingWhenCancelled(t *testing.T) {
	calls := scriptedKo(t, cgrLimit)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := koBuild(ctx, t.TempDir(), &State{ImageVersion: "dev"}, t.TempDir(), "registry.example/org/operator")
	if err == nil || *calls != 1 {
		t.Fatalf("err = %v, calls = %d, want one failed call", err, *calls)
	}
}
