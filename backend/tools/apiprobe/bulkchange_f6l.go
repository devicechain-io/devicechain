// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
)

const (
	f6lTargets = 100_000
	f6lCapsDoc = `query{caps:bulkChangeSnapshotCapabilities{contractVersion driverProtocol supportedKinds maxTargets maxKeys maxIntentBytes startActivated}}`
	f6lSnapDoc = `mutation($req:FleetTargetSnapshotRequest!){snap:createFleetTargetSnapshot(request:$req){token complete deviceCount}}`
	f6lPageDoc = `query($token:String!,$after:String){page:fleetTargetSnapshotMembers(token:$token,after:$after,first:5000){members{ordinal deviceToken} nextCursor}}`
)

type f6lRun struct {
	Token     string
	Targets   int
	Committed int
	SealNS    time.Duration
	PostNS    time.Duration
}

// Read the load generator's own QoS 1 report. Never substitute a missing
// percentile or use the number of send attempts as the sample count.
type f6lReport struct {
	Tenant    string
	Transport struct{ QoS int }
	Drive     struct {
		TargetRatePerSec int
		HoldSeconds      float64
		Pubacked         int64
		AckLatency       struct {
			Count int64
			P99Ms float64
		}
	}
}

func (r f6lReport) sampled() bool {
	d := r.Drive
	return r.Tenant != "" && r.Transport.QoS == 1 && d.TargetRatePerSec > 0 && d.HoldSeconds >= 400 &&
		d.AckLatency.Count > 0 && d.AckLatency.Count == d.Pubacked && d.AckLatency.P99Ms > 0
}

func (r f6lRun) judge(base, load f6lReport, rate int) error {
	switch {
	case r.Token == "" || r.Targets != f6lTargets:
		return fmt.Errorf("missing targets: %d", r.Targets)
	case r.SealNS <= 0 || r.SealNS >= time.Minute:
		return fmt.Errorf("seal time: %s", r.SealNS)
	case r.Committed != f6lTargets || r.PostNS <= 0 || r.PostNS > time.Second*f6lTargets/300:
		return fmt.Errorf("committed posts: %d in %s", r.Committed, r.PostNS)
	case !base.sampled() || !load.sampled():
		return fmt.Errorf("missing PUBACK samples")
	case base.Tenant != load.Tenant || base.Drive.TargetRatePerSec != rate || load.Drive.TargetRatePerSec != rate ||
		math.Round(base.Drive.HoldSeconds) != math.Round(load.Drive.HoldSeconds):
		return fmt.Errorf("unmatched ingest profile")
	case load.Drive.AckLatency.P99Ms*10 > base.Drive.AckLatency.P99Ms*11:
		return fmt.Errorf("PUBACK regression: %g to %g ms", base.Drive.AckLatency.P99Ms, load.Drive.AckLatency.P99Ms)
	}
	return nil
}

func f6lJudge(dir string, rate int, stdout io.Writer) error {
	var run f6lRun
	var base, load f6lReport
	for file, dst := range map[string]any{
		"change.json":                    &run,
		"baseline/raw/report-mqtt.json":  &base,
		"treatment/raw/report-mqtt.json": &load,
	} {
		data, err := os.ReadFile(dir + "/" + file)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, dst); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	if err := run.judge(base, load, rate); err != nil {
		return failWith(exitMismatch, "%w", err)
	}
	return json.NewEncoder(stdout).Encode(map[string]any{
		"change": run, "committedPerSecond": float64(run.Committed) / run.PostNS.Seconds(),
		"baseline": base, "treatment": load,
	})
}

// Require an explicit false during overlap. A missing responder or omitted
// activation field is not evidence that a live old writer blocked activation.
type f6lCaps struct {
	ledger.SnapshotPlanCapabilities
	Activated *bool `json:"startActivated"`
}

func (c f6lCaps) check(overlap bool) error {
	if c.Activated == nil || *c.Activated == overlap {
		return fmt.Errorf("expected startActivated=%t", !overlap)
	}
	c.StartActivated = *c.Activated
	if !overlap && (!c.CanStart("config.set") || c.MaxTargets < f6lTargets) {
		return fmt.Errorf("no activated 100k snapshot contract")
	}
	return nil
}

func bcF6L(ctx context.Context, argv []string, stdout io.Writer) error {
	fs := flagSetFor("bulkchange f6l")
	var c connection
	c.bind(fs)
	var receipt, url string
	bindSession(fs, &receipt, &url)
	phase := fs.String("phase", "", "overlap | capture | run | judge")
	group := fs.String("group", "", "group of 100k frozen targets")
	token := fs.String("token", "", "fresh drill token")
	key := fs.String("key", "", "declared STRING configuration key")
	dir := fs.String("dir", "", "matched perf-ab run directory")
	rate := fs.Int("mqtt-rate", 0, "required ingest profile MQTT rate")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if *phase == "judge" && *dir != "" {
		return f6lJudge(*dir, *rate, stdout)
	}
	s, err := openSession(c, receipt, url)
	if err != nil {
		return err
	}
	var reply struct{ Caps f6lCaps }
	if err := s.query(ctx, f6lCapsDoc, nil, &reply); err != nil {
		return err
	}
	if err := reply.Caps.check(*phase == "overlap"); err != nil {
		return err
	}
	if *phase == "overlap" {
		return json.NewEncoder(stdout).Encode(reply.Caps)
	}
	if !validToken(*token) {
		return failWith(exitSetup, "need a fresh --token")
	}
	snapshot := *token + "-snap"
	switch {
	case *phase == "capture" && *group != "":
		var result struct {
			Snap struct {
				Token       string
				Complete    bool
				DeviceCount int
			}
		}
		req := map[string]any{"token": snapshot, "groupToken": *group}
		if err := s.query(ctx, f6lSnapDoc, map[string]any{"req": req}, &result); err != nil {
			return err
		}
		if result.Snap.Token != snapshot || !result.Snap.Complete || result.Snap.DeviceCount != f6lTargets {
			return fmt.Errorf("incomplete 100k snapshot: %+v", result.Snap)
		}
		return json.NewEncoder(stdout).Encode(result.Snap)
	case *phase == "run" && *key != "":
		run, err := f6lMeasure(ctx, s, *token, snapshot, *key)
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(run)
	default:
		return failWith(exitSetup, "require --phase overlap, capture --group, run --key or judge --dir")
	}
}

func f6lMeasure(ctx context.Context, s *bcSession, token, snapshot, key string) (f6lRun, error) {
	run := f6lRun{Token: token}
	// The snapshot input belongs to the activation slice. Never fall back to
	// deviceTokens or split the operation to accommodate a legacy responder.
	req := map[string]any{
		"token": token, "name": token, "kind": "config.set", "snapshotToken": snapshot, "deviceTokens": []string{},
		"configSet": map[string]any{"key": key, "value": token, "valueType": bcValueType},
		"safety":    map[string]any{"maxPostsPerSecond": 400, "settleDeadlineSeconds": 3600},
	}
	read := func(doc string, vars map[string]any) (bcChange, error) {
		var result struct{ Change bcChange }
		if err := s.query(ctx, doc, vars, &result); err != nil {
			return bcChange{}, err
		}
		if result.Change.Token != token || result.Change.TargetCount != f6lTargets {
			return bcChange{}, fmt.Errorf("unexpected operation %q or target count %d", result.Change.Token, result.Change.TargetCount)
		}
		return result.Change, nil
	}
	wait := func(doc string, vars map[string]any, pending, want string) (bcChange, error) {
		change, err := read(doc, vars)
		for err == nil && change.Dispatch == pending {
			select {
			case <-ctx.Done():
				return change, ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
			change, err = read(bcStatusDoc, map[string]any{"token": token})
		}
		if err == nil && change.Dispatch != want {
			err = fmt.Errorf("expected %s, got %s", want, change.Dispatch)
		}
		return change, err
	}

	start := time.Now()
	ready, err := wait(bcCreateDoc, map[string]any{"request": req}, "PLANNING", "READY")
	run.SealNS = time.Since(start)
	if err != nil {
		return run, err
	}
	if ready.ContractDigest == "" {
		return run, fmt.Errorf("unsealed READY")
	}
	start = time.Now()
	done, err := wait(bcStartDoc, map[string]any{"token": token, "digest": ready.ContractDigest}, "RUNNING", "DISPATCHED")
	run.PostNS = time.Since(start)
	if err != nil {
		return run, err
	}
	if done.ContractDigest != ready.ContractDigest || done.Progress.Posted != f6lTargets {
		return run, fmt.Errorf("dispatch did not finish the sealed change")
	}
	// Audit the committed lines independently of the counters and outside
	// the timed interval. Compare with the frozen source, never the live group.
	lines, err := bcAllLines(ctx, s, token)
	if err != nil {
		return run, err
	}
	targets := make([]string, 0, f6lTargets)
	var cursor *string
	for {
		var result struct {
			Page struct {
				Members []struct {
					Ordinal     int
					DeviceToken string
				}
				NextCursor *string
			}
		}
		if err := s.query(ctx, f6lPageDoc, map[string]any{"token": snapshot, "after": cursor}, &result); err != nil {
			return run, err
		}
		if len(result.Page.Members) == 0 {
			return run, fmt.Errorf("empty snapshot page")
		}
		for _, m := range result.Page.Members {
			if m.Ordinal != len(targets)+1 || m.Ordinal > f6lTargets {
				return run, fmt.Errorf("invalid frozen ordinal %d", m.Ordinal)
			}
			targets = append(targets, m.DeviceToken)
		}
		cursor = result.Page.NextCursor
		if cursor == nil {
			break
		}
	}
	run.Targets = len(targets)
	run.Committed, err = f6lCommitted(targets, lines)
	return run, err
}

func f6lCommitted(targets []string, lines []bcLine) (int, error) {
	if len(targets) != f6lTargets || len(lines) != f6lTargets {
		return 0, fmt.Errorf("missing targets: %d frozen, %d lines", len(targets), len(lines))
	}
	seen := make(map[string]bool, f6lTargets)
	for _, l := range lines {
		if l.Ordinal < 1 || l.Ordinal > len(targets) || l.TargetToken == nil || *l.TargetToken == "" ||
			*l.TargetToken != targets[l.Ordinal-1] || seen[*l.TargetToken] || l.Redacted {
			return 0, fmt.Errorf("missing or duplicate target at %d", l.Ordinal)
		}
		if l.Posting != "POSTED" || l.PostedRevision == nil || *l.PostedRevision <= 0 {
			return 0, fmt.Errorf("no committed post at %d", l.Ordinal)
		}
		seen[*l.TargetToken] = true
	}
	return len(seen), nil
}
