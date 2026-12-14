// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
)

func TestF6LGate(t *testing.T) {
	// One nanosecond below the strict seal limit and the last passing
	// nanosecond at 300/s. The latency limit is inclusive.
	good := f6lRun{"one", f6lTargets, f6lTargets, time.Minute - 1, time.Second * f6lTargets / 300}
	var base f6lReport
	if err := json.Unmarshal([]byte(`{"tenant":"mqtt","transport":{"qos":1},"drive":{"targetRatePerSec":1000,"holdSeconds":600,"pubacked":600000,"ackLatency":{"count":600000,"p99Ms":100}}}`), &base); err != nil {
		t.Fatal(err)
	}
	load := base
	load.Drive.AckLatency.P99Ms = 110
	if err := good.judge(base, load, 1000); err != nil {
		t.Fatal(err)
	}
	// Start each plant from the same passing pair. Require its own judge
	// to turn red, so an unrelated failure never counts as a kill.
	for _, tc := range []struct {
		name, reason string
		plant        func(*f6lRun, *f6lReport)
	}{
		{"slow-planning", "seal time", func(r *f6lRun, _ *f6lReport) { r.SealNS++ }},
		{"inflated-attempts", "committed posts", func(r *f6lRun, _ *f6lReport) { r.PostNS++ }},
		{"uncommitted", "committed posts", func(r *f6lRun, _ *f6lReport) { r.Committed-- }},
		{"missing-targets", "missing targets", func(r *f6lRun, _ *f6lReport) { r.Targets-- }},
		{"latency-regression", "PUBACK regression", func(_ *f6lRun, p *f6lReport) { p.Drive.AckLatency.P99Ms = 110.01 }},
		{"missing-samples", "missing PUBACK", func(_ *f6lRun, p *f6lReport) { p.Drive.AckLatency.Count = 0 }},
		{"partial-samples", "missing PUBACK", func(_ *f6lRun, p *f6lReport) { p.Drive.AckLatency.Count-- }},
		{"wrong-profile", "unmatched", func(_ *f6lRun, p *f6lReport) { p.Drive.TargetRatePerSec-- }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, p := good, load
			tc.plant(&r, &p)
			if err := r.judge(base, p, 1000); err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("want %s, got %v", tc.reason, err)
			}
		})
	}
}

func TestF6LCommitted(t *testing.T) {
	targets := make([]string, f6lTargets)
	lines := make([]bcLine, len(targets))
	revision := int64(2)
	for i := range lines {
		targets[i] = fmt.Sprint(i)
		lines[i] = bcLine{Ordinal: i + 1, TargetToken: &targets[i], Posting: "POSTED", PostedRevision: &revision}
	}
	if n, err := f6lCommitted(targets, lines); err != nil || n != f6lTargets {
		t.Fatalf("clean: %d, %v", n, err)
	}
	for _, plant := range []func(*bcLine){
		func(l *bcLine) { l.Posting = "DISPATCHING" },
		func(l *bcLine) { l.PostedRevision = nil },
		func(l *bcLine) { l.TargetToken = sp("replacement") },
		func(l *bcLine) { *l = lines[1] },
	} {
		original := lines[0]
		plant(&lines[0])
		if _, err := f6lCommitted(targets, lines); err == nil {
			t.Fatalf("counted %+v as a successful commit", lines[0])
		}
		lines[0] = original
	}
}

func TestF6LActivation(t *testing.T) {
	var c f6lCaps
	if c.check(true) == nil || c.check(false) == nil {
		t.Fatal("missing evidence accepted")
	}
	c.SnapshotPlanCapabilities = ledger.SnapshotPlanCapabilities{
		ContractVersion: 2, DriverProtocol: 2, MaxTargets: f6lTargets,
		SupportedKinds: []string{"config.set"}, MaxKeys: ledger.MaxSnapshotKeys, MaxIntentBytes: ledger.MaxIntentBytes,
	}
	for _, active := range []bool{false, true} {
		if err := json.Unmarshal(fmt.Appendf(nil, `{"startActivated":%t}`, active), &c); err != nil {
			t.Fatal(err)
		}
		if c.check(active) == nil || c.check(!active) != nil {
			t.Fatalf("wrong verdict with activation %t", active)
		}
	}
	c.MaxTargets = 256
	if c.check(false) == nil {
		t.Fatal("accepted dormant cap")
	}
}
