// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/ledger"
)

var recordedSnapshotSize = snapshotSize{targets: 5, overlapReports: 1, newPosts: 2}

// Synthetic recording of the barrier projections. The timestamps are fixed,
// and ordinals are intentionally posted out of order. The larger recording
// repeats the independent seed/line pattern at qualification cardinality.
func recordedSnapshot(size snapshotSize) snapshotBundle {
	stamp := func(second int64) snapshotStamp {
		return snapshotStamp{Session: "recorded-roll-01", ElapsedMS: second * 1_000, DBUS: 1_800_000_000_000_000 + second*1_000_000}
	}
	release := func(tag, digit string) snapshotRelease {
		digest := strings.Repeat(digit, 64)
		return snapshotRelease{Tag: tag, Commit: strings.Repeat(digit, 40),
			CLIArchive: digest, CLIBinary: digest, Chart: digest,
			Image: "registry.example/device-management:" + tag, ImageDigest: "sha256:" + digest}
	}
	run := snapshotRun{Version: 1, Session: stamp(0).Session, ClusterUID: "cluster-01", Namespace: "devicechain",
		Instance: "roll", FixtureID: "frozen-devices-01", PGMajor: 16,
		Baseline: release("v1.18.0", "a"), Candidate: release("v2.0.0-rc.1", "b")}
	writer := func(uid string, r snapshotRelease, active bool, passes int64) snapshotWriter {
		maxTargets := int32(256)
		if active {
			maxTargets = snapshotTargets
		}
		return snapshotWriter{UID: uid, Container: "device-management", Image: r.Image + "@sha256:" + strings.Repeat("c", 64), ImageDigest: r.ImageDigest,
			ResponderUID: uid, Ready: true, OptIn: true, Terminating: new(false), HTTPStatus: 200, GraphQLErrors: new(0), Activated: &active,
			DriverPasses: &passes, ContractVersion: 2, DriverProtocol: 2, MaxTargets: maxTargets,
			MaxKeys: ledger.MaxSnapshotKeys, MaxIntentBytes: ledger.MaxIntentBytes, Kinds: []string{"config.set"}}
	}
	poll := func(second int64, writers ...snapshotWriter) snapshotPoll {
		return snapshotPoll{snapshotStamp: stamp(second), InventoryVersion: fmt.Sprint(1000 + second), Complete: true, Writers: writers}
	}
	start := stamp(4).DBUS
	// The v2 plan seals the copied/verified membership before START opens
	// wave 0 and binds the approval and grantee (snapshot planning/control).
	op := snapshotOperation{
		ID: 42, SnapshotID: 15, StartedUS: start, ApprovedUS: start, GrantBoundUS: start,
		Tenant: "fixture-tenant", Token: "roll-main", Kind: "config.set", TargetKind: "SNAPSHOT",
		RequestDigest: "request", PlanDigest: "plan", ContractDigest: "contract", Initiator: "operator",
		Grantee: "operator", ApprovedBy: "operator", ApprovalKind: "HUMAN_DIRECT",
		ContractVersion: 2, DriverProtocol: 2, ContractCount: 1, Copied: size.targets, Verified: size.targets,
		PlanningDigest: "plan", VerifiedDigest: "plan", Key: "mode", Value: "rolled",
	}
	point := func(second int64, final bool) snapshotPoint {
		p := snapshotPoint{snapshotStamp: stamp(second), Operation: op, Dispatch: "RUNNING", Evidence: "OPEN",
			Epoch: 1, ActiveWave: new(0), Controls: []control{{Kind: "CREATE"}, {Kind: "START", Epoch: 1}},
			Lines: make([]snapshotLine, 0, size.targets)}
		if final {
			p.Dispatch, p.Evidence, p.Epoch = "DISPATCHED", "CLOSED", 2
			p.Controls = append(p.Controls, control{Kind: "DISPATCHED", Epoch: 2})
		}
		return p
	}
	b := snapshotBundle{
		Run: run, SeedSnapshotID: 15, RetainedUID: "old", Seed: make([]snapshotSeed, 0, size.targets),
		Baseline: poll(1, writer("old", run.Baseline, true, 100)),
		Requests: []snapshotRequest{
			{snapshotStamp: stamp(2), Verb: "CREATE", WriterUID: "old", Token: op.Token},
			{snapshotStamp: stamp(4), Verb: "START", WriterUID: "old", Token: op.Token, ContractDigest: op.ContractDigest},
		},
		Upgrade: []snapshotUpgrade{
			{snapshotStamp: stamp(8), Command: "install", CandidateCommit: run.Candidate.Commit, Exit: new(0)},
			{snapshotStamp: stamp(14), Command: "upgrade", CandidateCommit: run.Candidate.Commit, Exit: new(0)},
		},
		Partial: point(6, false), Drained: point(22, false), Withdrawn: point(52, false), Final: point(92, true),
	}
	for second := int64(10); second <= 52; second += 2 {
		b.Mixed = append(b.Mixed, poll(second, writer("old", run.Baseline, false, second*10), writer("new", run.Candidate, false, second*10)))
	}
	for second := int64(54); second <= 84; second += 2 {
		b.Candidate = append(b.Candidate, poll(second, writer("new", run.Candidate, second == 84, second*10)))
	}
	for _, p := range []*snapshotPoint{&b.Drained, &b.Withdrawn} {
		// Operation runtime, snapshot tenant and instance windows retain the
		// last issued permits until another grant moves them.
		p.Pacing = &snapshotPacing{
			Operation:      &snapshotPermit{WindowUS: stamp(5).DBUS, Issued: 1},
			TenantSnapshot: &snapshotPermit{WindowUS: stamp(5).DBUS, Issued: 1},
			Instance:       &snapshotPermit{WindowUS: stamp(5).DBUS, Issued: 1},
		}
		p.PostingTransactions = new(0)
	}
	for i := 1; i <= size.targets; i++ {
		member := snapshotMember{Ordinal: i, DeviceID: int64(200_000 + i), Incarnation: stamp(0).DBUS, Token: fmt.Sprintf("device-%06d", i)}
		seed := snapshotSeed{snapshotMember: member, Before: snapshotValue{Value: "seed", Revision: 1, Generation: 2}}
		b.Seed = append(b.Seed, seed)
		planned := snapshotLine{snapshotMember: member, Posting: "PLANNED", Wave: new(0), Attempts: new(0), Head: seed.Before}
		posted := planned
		posted.Posting = "POSTED"
		posted.Head = snapshotValue{Value: op.Value, Revision: 2, Generation: 4}
		postTime := int64(86)
		// Post every fifth ordinal starting at ordinal 2, so the partial
		// capture cannot be implemented as a prefix of the frozen ledger.
		if i%5 == 2 {
			postTime = 5
		} else if i == 1 {
			postTime = 85
		}
		posted.Post = &snapshotPost{PostedUS: stamp(postTime).DBUS, Epoch: 1, ClaimGeneration: 4, ImageVersion: 2,
			Prior: seed.Before, Posted: posted.Head}
		partial, withdrawn := planned, planned
		if postTime == 5 {
			partial, withdrawn = posted, posted
			if i/5 < size.overlapReports {
				withdrawn.Report = &snapshotReport{Decision: "CONFIRMED", Basis: "REPORT_LOG", Outcome: "APPLIED",
					Revision: 2, SettledUS: stamp(32).DBUS}
			}
		}
		final := posted
		final.Report = withdrawn.Report
		if final.Report == nil {
			final.Report = &snapshotReport{Decision: "CONFIRMED", Basis: "REPORT_LOG", Outcome: "APPLIED",
				Revision: 2, SettledUS: stamp(90).DBUS}
		}
		b.Partial.Lines = append(b.Partial.Lines, partial)
		b.Drained.Lines = append(b.Drained.Lines, partial)
		b.Withdrawn.Lines = append(b.Withdrawn.Lines, withdrawn)
		b.Final.Lines = append(b.Final.Lines, final)
	}
	b.First = snapshotProgress{snapshotStamp: stamp(86), OperationID: op.ID, Ordinal: 1, Post: b.Final.Lines[0].Post}
	return b
}

func TestSnapshotRecordedVerdicts(t *testing.T) {
	for _, tt := range []struct {
		name, want string
		plant      func(*snapshotBundle)
	}{
		{"clean", "", func(*snapshotBundle) {}},
		{"no partial post", "PARTIAL", func(b *snapshotBundle) {
			r := &b.Partial.Lines[1]
			r.Posting, r.Post, r.Head = "PLANNED", nil, b.Seed[1].Before
		}},
		{"wrong start responder", "PARTIAL", func(b *snapshotBundle) { b.Requests[1].WriterUID = "other-old" }},
		{"snapshot substituted at start", "PARTIAL", func(b *snapshotBundle) { b.SeedSnapshotID++ }},
		{"candidate replaces retained old writer", "WITHDRAWAL", func(b *snapshotBundle) {
			w := &b.Mixed[0].Writers[0]
			w.Image, w.ImageDigest = b.Run.Candidate.Image, b.Run.Candidate.ImageDigest
		}},
		{"wrong overlap tag with valid pin and expected runtime digest", "WITHDRAWAL", func(b *snapshotBundle) {
			b.Mixed[0].Writers[1].Image = b.Run.Baseline.Image + "@sha256:" + strings.Repeat("c", 64)
		}},
		{"malformed overlap pin", "WITHDRAWAL", func(b *snapshotBundle) {
			b.Mixed[0].Writers[1].Image = b.Run.Candidate.Image + "@sha256:short"
		}},
		{"overlap has only baseline images", "WITHDRAWAL", func(b *snapshotBundle) {
			for i := range b.Mixed {
				w := &b.Mixed[i].Writers[1]
				w.Image, w.ImageDigest = b.Run.Baseline.Image, b.Run.Baseline.ImageDigest
			}
		}},
		{"start remains activated on candidate", "WITHDRAWAL", func(b *snapshotBundle) {
			w := &b.Mixed[0].Writers[1]
			w.Activated, w.MaxTargets = new(true), snapshotTargets
		}},
		{"capability transport failure", "WITHDRAWAL", func(b *snapshotBundle) { b.Mixed[0].Writers[0].HTTPStatus = 503 }},
		{"terminating writer", "WITHDRAWAL", func(b *snapshotBundle) { b.Mixed[0].Writers[0].Terminating = new(true) }},
		{"posting transaction still open", "WITHDRAWAL", func(b *snapshotBundle) { b.Drained.PostingTransactions = new(1) }},
		{"posting attempt under withdrawal", "WITHDRAWAL", func(b *snapshotBundle) { b.Withdrawn.Lines[2].Attempts = new(1) }},
		{"committed post under withdrawal", "WITHDRAWAL", func(b *snapshotBundle) {
			r := b.Final.Lines[2]
			r.Post.PostedUS = b.Withdrawn.DBUS - 1
			r.Report = nil
			b.Withdrawn.Lines[2] = r
		}},
		{"permit charged without a post", "WITHDRAWAL", func(b *snapshotBundle) { b.Withdrawn.Pacing.TenantSnapshot.Issued++ }},
		{"old writer stopped passing", "WITHDRAWAL", func(b *snapshotBundle) {
			for i := 6; i < len(b.Mixed); i++ {
				b.Mixed[i].Writers[0].DriverPasses = new(int64(220))
			}
		}},
		{"settlement deferred until convergence", "WITHDRAWAL", func(b *snapshotBundle) {
			b.Withdrawn.Lines[1].Report = nil
			b.Final.Lines[1].Report.SettledUS = b.Final.DBUS - 1
		}},
		{"extra resume request", "CONTINUATION", func(b *snapshotBundle) {
			r := b.Requests[1]
			r.Verb, r.WriterUID, r.snapshotStamp = "RESUME", "new", b.First.snapshotStamp
			b.Requests = append(b.Requests, r)
		}},
		{"retained image during convergence", "CONTINUATION", func(b *snapshotBundle) {
			w := &b.Candidate[0].Writers[0]
			w.Image, w.ImageDigest = b.Run.Baseline.Image, b.Run.Baseline.ImageDigest
		}},
		{"activated before clean census", "CONTINUATION", func(b *snapshotBundle) {
			for i := len(b.Candidate) - 3; i < len(b.Candidate); i++ {
				w := &b.Candidate[i].Writers[0]
				w.Activated, w.MaxTargets = new(true), snapshotTargets
			}
		}},
		{"not a newly posted ordinal", "CONTINUATION", func(b *snapshotBundle) {
			b.First.Ordinal, b.First.Post = 2, b.Final.Lines[1].Post
		}},
		{"late first progress", "CONTINUATION", func(b *snapshotBundle) {
			b.First.ElapsedMS += 61_000
			b.Final.ElapsedMS += 61_000
		}},
		{"same revision rewritten", "CONTINUATION", func(b *snapshotBundle) { b.Final.Lines[3].Head.Generation++ }},
		{"different frozen member", "CONTINUATION", func(b *snapshotBundle) { b.Final.Lines[3].Incarnation++ }},
		{"replaced operation", "CONTINUATION", func(b *snapshotBundle) { b.Final.Operation.ID++ }},
		{"changed control history", "CONTINUATION", func(b *snapshotBundle) { b.Final.Controls[2].Kind = "HANDOVER" }},
		{"closure missing", "CONTINUATION", func(b *snapshotBundle) { b.Final.Evidence = "OPEN" }},
		{"stale candidate SHA", "PROVENANCE", func(b *snapshotBundle) {
			b.Run.Candidate.Commit = strings.Repeat("c", 40)
			b.Upgrade[0].CandidateCommit, b.Upgrade[1].CandidateCommit = b.Run.Candidate.Commit, b.Run.Candidate.Commit
		}},
		{"foreign session checkpoint", "PROVENANCE", func(b *snapshotBundle) { b.First.Session = "previous-attempt" }},
		{"missing inventory poll", "PROVENANCE", func(b *snapshotBundle) { b.Mixed = append(b.Mixed[:2], b.Mixed[3:]...) }},
		{"upgrade did not succeed", "PROVENANCE", func(b *snapshotBundle) { b.Upgrade[1].Exit = new(1) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := recordedSnapshot(recordedSnapshotSize)
			want := b.Run
			tt.plant(&b)
			bad, err := judgeSnapshot(b, want, recordedSnapshotSize)
			if err != nil || bad.String() != tt.want {
				t.Fatalf("got %q, %v, want exactly %q", bad, err, tt.want)
			}
		})
	}
}

func TestSnapshotIncomplete(t *testing.T) {
	for _, plant := range []func(*snapshotBundle){
		func(b *snapshotBundle) { b.Seed = nil },
		func(b *snapshotBundle) { b.Final.Lines = b.Final.Lines[:4] },
		func(b *snapshotBundle) { b.First.Post = nil },
		func(b *snapshotBundle) { b.Withdrawn.Pacing.Instance = nil },
		func(b *snapshotBundle) { b.Drained.ActiveWave = nil },
		func(b *snapshotBundle) { b.Final.Controls = nil },
		func(b *snapshotBundle) { b.Partial.Lines[1].Attempts = nil },
		func(b *snapshotBundle) { b.Mixed[0].Writers[0].Activated = nil },
	} {
		b := recordedSnapshot(recordedSnapshotSize)
		plant(&b)
		if bad, err := judgeSnapshot(b, b.Run, recordedSnapshotSize); err == nil || bad != nil {
			t.Fatalf("incomplete evidence should be inconclusive, got %q, %v", bad, err)
		}
	}
}

func TestSnapshotRollTransition(t *testing.T) {
	b := recordedSnapshot(recordedSnapshotSize)
	// A terminating old pod is observed between the stable mixed and
	// candidate-only inventories. The raw census retains that observation.
	p := b.Mixed[len(b.Mixed)-1].snapshotStamp
	p.ElapsedMS += 1_500
	p.DBUS += 1_500_000
	b.Transition = []snapshotStamp{p}
	b.Candidate[0].ElapsedMS += 1_000
	b.Candidate[0].DBUS += 1_000_000
	if bad, err := judgeSnapshot(b, b.Run, recordedSnapshotSize); err != nil || len(bad) != 0 {
		t.Fatalf("complete transition: %s %v", bad, err)
	}
	b.Transition = nil
	if bad, err := judgeSnapshot(b, b.Run, recordedSnapshotSize); err != nil || bad.String() != "PROVENANCE" {
		t.Fatalf("omitted transition: %s %v", bad, err)
	}
}

func TestSnapshotRollPlants(t *testing.T) {
	b := recordedSnapshot(recordedSnapshotSize)
	var out bytes.Buffer
	if err := snapshotRollPlants(&b, b.Run, recordedSnapshotSize, &out); err != nil ||
		strings.Count(out.String(), "KILLED ") != 8 {
		t.Fatalf("roll controls: %s %v", out.String(), err)
	}
	if bad, err := judgeSnapshot(b, b.Run, recordedSnapshotSize); err != nil || len(bad) != 0 {
		t.Fatalf("plants changed the clean recording: %s %v", bad, err)
	}
	b.Final.Evidence = "OPEN"
	if err := snapshotRollPlants(&b, b.Run, recordedSnapshotSize, &out); err == nil {
		t.Fatal("a failing clean recording qualified")
	}
}

func TestSnapshotRollCheckpointPolls(t *testing.T) {
	b := recordedSnapshot(recordedSnapshotSize)
	b.Drained.ElapsedMS += 100
	b.Drained.DBUS += 100_000
	b.Withdrawn.ElapsedMS += 200
	b.Withdrawn.DBUS += 200_000
	witness := b.Mixed[len(b.Mixed)-1]
	witness.ElapsedMS += 1_000
	witness.DBUS += 1_000_000
	b.Mixed = append(b.Mixed, witness)
	if bad, err := judgeSnapshot(b, b.Run, recordedSnapshotSize); err != nil || len(bad) != 0 {
		t.Fatalf("bracketed checkpoints: %s %v", bad, err)
	}
	b.Mixed[len(b.Mixed)-1].DBUS = b.Withdrawn.DBUS - 1
	if bad, err := judgeSnapshot(b, b.Run, recordedSnapshotSize); err != nil || bad.String() != "WITHDRAWAL" {
		t.Fatalf("no poll after the protected checkpoint: %s %v", bad, err)
	}
}

func TestSnapshotQualificationFiles(t *testing.T) {
	b := recordedSnapshot(snapshotSize{snapshotTargets, 100, 101})
	dir := t.TempDir()
	bundle, expected := filepath.Join(dir, "bundle.json"), filepath.Join(dir, "expected.json")
	for path, evidence := range map[string]any{bundle: b, expected: b.Run} {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(f).Encode(evidence); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	var out, errors bytes.Buffer
	if code := checkSnapshotFiles(bundle, expected, &out, &errors); code != 0 ||
		!strings.Contains(out.String(), "DISPATCHED/CLOSED posted=100000 confirmed=100000") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, &out, &errors)
	}
	if err := os.WriteFile(expected, []byte("{} {}"), 0600); err != nil {
		t.Fatal(err)
	}
	if code := checkSnapshotFiles(bundle, expected, &out, &errors); code != 2 {
		t.Fatalf("ambiguous input must exit 2, got %d", code)
	}
}

func TestSnapshotRollSignedWriterIdentity(t *testing.T) {
	release := snapshotRelease{
		Image:       "ghcr.io/devicechain-io/device-management:v1.18.2",
		ImageDigest: "sha256:" + strings.Repeat("a", 64),
		ImageIndex:  "sha256:" + strings.Repeat("b", 64),
	}
	foreign := "sha256:" + strings.Repeat("c", 64)
	for _, tt := range []struct {
		name, pin, runtime string
		want               bool
	}{
		{"index pin and child runtime", release.ImageIndex, release.ImageDigest, true},
		{"unpinned with signed index runtime", "", release.ImageIndex, true},
		{"wrong runtime", release.ImageIndex, foreign, false},
		{"wrong index pin", foreign, release.ImageDigest, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ref := release.Image
			if tt.pin != "" {
				ref += "@" + tt.pin
			}
			writer := snapshotWriter{Image: ref, ImageDigest: tt.runtime}
			if got := release.matchesWriter(writer); got != tt.want {
				t.Fatalf("writer %s with runtime %s accepted=%t, want %t", ref, tt.runtime, got, tt.want)
			}
		})
	}
}
