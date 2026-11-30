// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dcctl/internal/installflow"
	"k8s.io/client-go/rest"
)

// waitKubeLoadIdle returns once no kubeconfig load holds the process-wide slot, i.e.
// once a released load's worker has really exited. It blocks (the test binary's own
// timeout bounds it) rather than polling, so no test restores a shared hook while a
// worker may still be reading it.
func waitKubeLoadIdle(t *testing.T) {
	t.Helper()
	select {
	case kubeLoadSlot <- struct{}{}:
		<-kubeLoadSlot
	case <-time.After(5 * time.Second):
		t.Error("the kubeconfig load slot was never given back")
	}
}

// kubeRow runs one diagnostics run and returns the single check row it observed.
func kubeRow(t *testing.T, r installflow.PreflightRunner, ctx context.Context) installflow.PreflightObservation {
	t.Helper()
	var rows []installflow.PreflightObservation
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = r.RunPreflight(ctx, func(o installflow.PreflightObservation) {
			if o.Observation == installflow.ObserveCheck {
				rows = append(rows, o)
			}
		})
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a run was held by a kubeconfig load that is still running")
	}
	if len(rows) != 1 {
		t.Fatalf("rows %+v", rows)
	}
	return rows[0]
}

// 🔴 RECHECKS AGAINST A STUCK LOAD DO NOT ACCUMULATE LOADS: while one kubeconfig load
// is still running (given up on, but not returned), every further run through the same
// runner reads UNKNOWN promptly and starts no load; once the first returns, a Recheck
// loads again.
func TestRecheckAgainstAStuckKubeconfigLoadStartsNoSecondLoad(t *testing.T) {
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "absent"))
	oldLoad, oldAPI, oldJoin := loadRestConfig, cloudAPITimeout, probeJoinDelay
	t.Cleanup(func() { loadRestConfig, cloudAPITimeout, probeJoinDelay = oldLoad, oldAPI, oldJoin })
	cloudAPITimeout, probeJoinDelay = 50*time.Millisecond, 10*time.Millisecond

	var starts atomic.Int32
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	t.Cleanup(func() { waitKubeLoadIdle(t) })
	released := false
	releaseOnce := func() {
		if !released {
			released = true
			close(release)
		}
	}
	defer releaseOnce()
	loadRestConfig = func(string) (*rest.Config, error) {
		starts.Add(1)
		started <- struct{}{}
		<-release
		return nil, errors.New("deterministic")
	}
	r := cloudDiagnosticsRunner(prodTarget, liveCloudProbes)

	// First run: the load starts, the budget runs out, the run still returns.
	first := kubeRow(t, r, context.Background())
	if first.Verdict != installflow.CheckUnknown || !strings.Contains(first.Text.String(), "did not finish") {
		t.Fatalf("first run: %+v", first)
	}
	<-started

	// Further runs while it is stuck: active contexts and cancelled ones.
	for i := 0; i < 3; i++ {
		row := kubeRow(t, r, context.Background())
		if row.Verdict != installflow.CheckUnknown || !strings.Contains(row.Text.String(), "previous kubeconfig load is still running") {
			t.Fatalf("occupied run %d: %+v", i, row)
		}
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if row := kubeRow(t, r, cancelled); row.Verdict != installflow.CheckNotChecked {
		t.Fatalf("a cancelled run is NOT CHECKED, got %+v", row)
	}
	if n := starts.Load(); n != 1 {
		t.Fatalf("%d loads started while the first was stuck, want exactly 1", n)
	}

	// The first load returns; a later Recheck loads again.
	releaseOnce()
	waitKubeLoadIdle(t)
	row := kubeRow(t, r, context.Background())
	<-started
	if n := starts.Load(); n != 2 {
		t.Fatalf("%d loads after the release, want 2", n)
	}
	if !strings.Contains(row.Text.String(), "could not load") {
		t.Fatalf("a Recheck after the release should have loaded (and failed deterministically): %+v", row)
	}
}

// The slot is given back when a run never launches its worker (a budget already
// spent), and when the load panics: neither may leave later Rechecks refused.
func TestTheKubeLoadSlotIsGivenBackWhenNoWorkerRunsOrTheLoadPanics(t *testing.T) {
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "absent"))
	oldLoad := loadRestConfig
	t.Cleanup(func() { loadRestConfig = oldLoad })
	t.Cleanup(func() { waitKubeLoadIdle(t) })

	spent, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := liveCloudProbes(spent, context.Background(), prodTarget); err == nil {
		t.Fatal("a spent context should error")
	}
	if !acquireKubeLoad() {
		t.Fatal("the slot was not released after a run that never launched a worker")
	}
	releaseKubeLoad()

	loadRestConfig = func(string) (*rest.Config, error) { panic("boom") }
	if _, err := liveCloudProbes(context.Background(), context.Background(), prodTarget); err == nil {
		t.Fatal("a panicking load should error")
	}
	waitKubeLoadIdle(t)
	if !acquireKubeLoad() {
		t.Fatal("the slot was not released after a panicking load")
	}
	releaseKubeLoad()
}
