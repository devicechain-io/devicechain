// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command bulkroll checks upgrade-rig's saved explicit-list checkpoints offline.
// The API, operation journal and device revisions are independent witnesses.
package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/devicechain-io/dc-microservice/rdb"
)

type status struct {
	Token, ContractDigest, Dispatch, Evidence string
	PauseReason, HoldCode, LastErrorCode      string
	TargetCount                               int
	Progress                                  map[string]int
}

// line is the projection apiprobe bulkchange lines reads through each pod.
type line struct {
	Ordinal                                int
	TargetToken, Posting, Settlement, Code string
	Prior, PostedValue, EvidenceBasis      string
	PostedRevision                         int64
	Redacted                               bool
}

type device struct {
	Token, Value             string
	ID, Revision, Generation int64
}

type entry struct {
	line
	Device                        device
	PostedEpoch, EvidenceRevision int64
}

type identity struct {
	ID, ContractVersion                        int64
	Tenant, Token, Kind, TargetKind, StartedAt string
	RequestDigest, PlanDigest, ContractDigest  string
}

type journal struct {
	Identity                          identity
	Dispatch, Evidence                string
	Epoch                             int64
	Targets, Creates, Starts, Resumes int
	Rows                              []entry
	ActiveWave                        json.RawMessage
	Controls                          []control
}

type control struct {
	Kind, Reason string
	Epoch        int64
}

// For an uninterrupted DEVICE_LIST, only START and DISPATCHED advance
// execution_epoch. A snapshot can also open waves (api_fleet_waves.go),
// so never infer a wave from progress or apply this rule to snapshots.
func (db journal) checkControls(final bool) string {
	if string(db.ActiveWave) != "null" { // missing evidence is not SQL NULL
		return "ACTIVE_WAVE"
	}
	want := []control{{Kind: "START", Epoch: 1}}
	if final {
		want = append(want, control{Kind: "DISPATCHED", Epoch: 2})
	}
	if db.Epoch != int64(len(want)) {
		return "EPOCH"
	}
	if !slices.Equal(db.Controls, want) {
		// Resume clears pause_reason and can be journaled as HANDOVER.
		// Diagnose the original pause. Neither kind qualifies for this roll.
		for _, e := range db.Controls {
			if e.Kind == "PAUSE" && e.Reason == "USER" {
				return "USER_PAUSE"
			}
			if e.Kind == "AUTO_PAUSE" {
				return "AUTO_PAUSE"
			}
		}
		return "CONTROL_HISTORY"
	}
	return ""
}

type checkpoint struct {
	Status status
	Lines  []line
	DB     journal
}

type fixture struct {
	Prefix  string
	Devices []string
	Seed    []device
	Start   status
}

// Each successful one-device seed is an independent write through the
// addressed pod. Neither canary may be part of the operation.
func writes(prefix string, old, next fixture) bool {
	return prefix != "" && old.Prefix == prefix+"old" && next.Prefix == prefix+"new" &&
		len(old.Devices) == 1 && old.Devices[0] == old.Prefix+"-00001" &&
		len(next.Devices) == 1 && next.Devices[0] == next.Prefix+"-00001"
}

func key(tenant string, id int64) int64 {
	// Same namespace as device-management/model.fleetOpKey. Bash cannot
	// pass the embedded NULs to apiprobe bulkchange lockkey --name.
	return rdb.AdvisoryLockKey(tenant + "\x00fleet-op\x00" + strconv.FormatInt(id, 10))
}

func judge(f fixture, base journal, c checkpoint, final, candidate bool) string {
	n := len(f.Devices)
	db, s := c.DB, c.Status
	id := db.Identity
	if n < 2 || len(f.Seed) != n || len(c.Lines) != n || len(db.Rows) != n {
		return "CARDINALITY"
	}
	if id != base.Identity || id.ID <= 0 || id.Tenant == "" || id.Token == "" ||
		id.Kind != "config.set" || id.TargetKind != "DEVICE_LIST" || id.StartedAt == "" ||
		id.RequestDigest == "" || id.PlanDigest == "" || id.ContractVersion != 1 || id.ContractDigest == "" ||
		db.Creates != 1 || db.Starts != 1 || db.Resumes != 0 || db.Targets != n ||
		f.Start.Token != id.Token || f.Start.TargetCount != n || f.Start.Dispatch != "RUNNING" ||
		f.Start.ContractDigest != id.ContractDigest || s.Token != id.Token || s.ContractDigest != id.ContractDigest ||
		s.TargetCount != n || s.Dispatch != db.Dispatch || s.Evidence != db.Evidence {
		return "OPERATION_IDENTITY"
	}
	if s.PauseReason != "" || s.HoldCode != "" || s.LastErrorCode != "" {
		return "WRITE_ERROR"
	}
	if final {
		if s.Dispatch != "DISPATCHED" || s.Evidence != "CLOSED" {
			return "NOT_CLOSED"
		}
	} else if s.Dispatch != "RUNNING" || s.Evidence != "OPEN" || db.Epoch != base.Epoch || db.Epoch <= 0 {
		return "NOT_RUNNING"
	}
	if candidate {
		if reason := db.checkControls(final); reason != "" {
			return reason
		}
	}
	seen := make(map[int64]bool, n)
	posted := 0
	for i, l := range c.Lines {
		row, seed := db.Rows[i], f.Seed[i]
		d := row.Device
		if l.Ordinal != i+1 || row.Ordinal != i+1 {
			return "ORDINAL_COVERAGE"
		}
		if seed.ID <= 0 || seen[seed.ID] || d.ID != seed.ID || seed.Token == "" || seed.Token != f.Devices[i] ||
			l.TargetToken != seed.Token || d.Token != seed.Token || l.Redacted {
			return "TARGET_IDENTITY"
		}
		seen[seed.ID] = true
		if l != row.line || l.Code != "" {
			return "JOURNAL_MISMATCH"
		}
		before := base.Rows[i]
		if !final && row != before {
			return "HELD_PROGRESS"
		}
		if l.Posting == "PLANNED" && !final {
			if d != seed || l.PostedRevision != 0 || l.Prior != "" || l.PostedValue != "" ||
				l.Settlement != "" || l.EvidenceBasis != "" || row.PostedEpoch != 0 || row.EvidenceRevision != 0 {
				return "PLANNED_EFFECT"
			}
			continue
		}
		if l.Posting != "POSTED" || row.PostedEpoch != base.Epoch {
			return "POSTING"
		}
		posted++
		if before.Posting == "POSTED" && (l.Prior != before.Prior || l.PostedValue != before.PostedValue ||
			l.PostedRevision != before.PostedRevision || d != before.Device) {
			return "REPOST"
		}
		if seed.Revision <= 0 || d.Revision != seed.Revision+1 || l.PostedRevision != d.Revision ||
			d.Value != "bulk-"+id.Token || d.Generation <= seed.Generation ||
			!matches(l.Prior, seed) || !matches(l.PostedValue, d) {
			return "DEVICE_EFFECT"
		}
		if final {
			if l.Settlement != "CONFIRMED" || l.EvidenceBasis != "REPORT_LOG" || row.EvidenceRevision != d.Revision {
				return "SETTLEMENT"
			}
		} else if l.Settlement != "" || l.EvidenceBasis != "" || row.EvidenceRevision != 0 {
			return "PREMATURE_SETTLEMENT"
		}
	}
	if !final && (posted == 0 || posted == n) {
		return "NO_HANDOFF"
	}
	want := map[string]int{
		"planned": n - posted, "posted": posted, "refused": 0, "skipped": 0, "cancelled": 0,
		"confirmed": 0, "failed": 0, "superseded": 0, "ambiguous": 0, "resolved": 0, "awaitingEvidence": posted,
	}
	if final {
		want["confirmed"], want["awaitingEvidence"] = n, 0
	}
	if !maps.Equal(s.Progress, want) {
		return "ACCOUNTING"
	}
	return ""
}

// A repeated identical write may reuse a revision. The key generation must
// also match the journal on both sides. Generations are not consecutive.
func matches(raw string, d device) bool {
	var image struct {
		Present    *bool
		Value      string
		Generation *int64
	}
	return json.Unmarshal([]byte(raw), &image) == nil && image.Present != nil && *image.Present == (d.Value != "") &&
		image.Value == d.Value && image.Generation != nil && *image.Generation == d.Generation
}

func read(dir, name string, dst any) {
	b, err := os.ReadFile(filepath.Join(dir, name+".json"))
	if err == nil {
		err = json.Unmarshal(b, dst)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, name, err)
		os.Exit(2)
	}
}

func main() {
	if len(os.Args) == 4 && os.Args[1] == "key" {
		id, err := strconv.ParseInt(os.Args[3], 10, 64)
		if err != nil || id <= 0 || os.Args[2] == "" {
			os.Exit(2)
		}
		fmt.Println(key(os.Args[2], id))
		return
	}
	if len(os.Args) != 4 || (os.Args[1] != "check" && os.Args[1] != "check-v2") {
		fmt.Fprintln(os.Stderr, "usage: bulkroll key TENANT ID | check|check-v2 DIR base|old|new|final")
		os.Exit(2)
	}
	dir, stage := os.Args[2], os.Args[3]
	candidate := os.Args[1] == "check-v2"
	var f fixture
	read(dir, "bulk", &f)
	read(dir, "seed", &f.Seed)
	read(dir, "start", &f.Start)
	var base journal
	for _, name := range []string{"base", "old", "new", "final"} {
		var c checkpoint
		read(dir, name+"-status", &c.Status)
		read(dir, name+"-lines", &c.Lines)
		read(dir, name+"-journal", &c.DB)
		if name == "base" {
			base = c.DB
		}
		if reason := judge(f, base, c, name == "final", candidate); reason != "" {
			fmt.Println(name, reason)
			os.Exit(3)
		}
		if name == "new" {
			var old, next fixture
			read(dir, "write-old", &old)
			read(dir, "write-new", &next)
			if !writes(f.Prefix, old, next) {
				fmt.Println("OVERLAP_WRITE")
				os.Exit(3)
			}
		}
		if name == "final" {
			// N09 preserves the totals while losing one completion and
			// duplicating another. Only the exact mismatch kills it.
			c.Lines = slices.Clone(c.Lines)
			c.DB.Rows = slices.Clone(c.DB.Rows)
			c.Lines[1].Ordinal, c.DB.Rows[1].Ordinal = c.Lines[0].Ordinal, c.DB.Rows[0].Ordinal
			if reason := judge(f, base, c, true, candidate); reason != "ORDINAL_COVERAGE" {
				fmt.Fprintf(os.Stderr, "BULKROLL N09 inconclusive or survived: %q\n", reason)
				os.Exit(1)
			}
			fmt.Println("BULKROLL CONTROL N09 KILLED reason=ORDINAL_COVERAGE")
		}
		if name == stage {
			fmt.Printf("BULKROLL %s %s/%s posted=%d planned=%d confirmed=%d\n",
				name, c.Status.Dispatch, c.Status.Evidence, c.Status.Progress["posted"], c.Status.Progress["planned"], c.Status.Progress["confirmed"])
			return
		}
	}
	os.Exit(2)
}
