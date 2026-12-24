// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command bulkroll checks saved explicit-list and snapshot checkpoints offline.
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
	"strings"

	"github.com/devicechain-io/dc-microservice/ledger"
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
	PostedUS                      int64
	Attempts                      int    // retries recorded before the post; a post keeps both fields
	LastErrorCode                 string // the last retryable error, kept after the line is applied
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
	LastErrorAt                       string // when the operation met Status.LastErrorCode
	ActiveWave                        json.RawMessage
	Controls                          []control
	Owner                             fence
	ObservedUS                        int64
	Approval                          approval
	Contracts                         []contract
}

type fence struct {
	Database, BackendStart string
	Key, PID               int64
}

type approval struct {
	Initiator, Grantee, GrantBoundAt string
	Intent                           string
	Rate, EffectiveRate, Deadline    int
	ThresholdsUnset                  bool
	DriverProtocol                   int
	ClaimsRequired                   string
}

type contract struct {
	ID, Version, PolicyVersion          int64
	Body, Digest, ApprovalKind          string
	ProposedBy, ApprovedBy, Authorities string
	ApprovedAt, ActivatedAt, ExpiresAt  string
}

// candidateRate is the --rate the v2.0 drill starts with. It is slow enough that v1.18 is still posting
// when the planned pause stops it.
const candidateRate = 5

// The direct list has one sealed contract. Rebuild the body the planner
// approved, including the explicit null ceilings, using the ledger codec.
func (db journal) approved(base journal, prefix string) bool {
	a, id := db.Approval, db.Identity
	if len(db.Contracts) != 1 || !slices.Equal(db.Contracts, base.Contracts) || a != base.Approval ||
		a.Initiator == "" || a.Grantee == "" || a.GrantBoundAt != id.StartedAt ||
		a.DriverProtocol <= 0 || (a.ClaimsRequired != "true" && a.ClaimsRequired != "false") {
		return false
	}
	c := db.Contracts[0]
	rate := int64(candidateRate)
	intent := map[string]any{"key": prefix + "-mode", "valueType": "STRING", "value": "bulk-" + id.Token, "unset": false}
	v := ledger.ContractDigestInput{V: 1, Kind: "config.set", Intent: intent, PlanDigest: id.PlanDigest,
		Safety:   ledger.Safety{MaxPostsPerSecond: &rate, SettleDeadlineSeconds: 3600},
		Approval: ledger.Approval{Kind: "HUMAN_DIRECT", PolicyVersion: 1}}
	body, err := ledger.Canonical(v)
	if err != nil || c.Body != string(body) {
		return false
	}
	digest, err := ledger.ContractDigest(v)
	if err != nil || c.Digest != digest || c.Digest != id.ContractDigest {
		return false
	}
	want, err := ledger.Canonical(intent)
	return err == nil && a.Intent == string(want) && a.Rate == candidateRate && a.EffectiveRate == candidateRate && a.Deadline == 3600 &&
		a.ThresholdsUnset && c.ID > 0 && c.Version == 1 && c.PolicyVersion == 1 && c.ApprovalKind == "HUMAN_DIRECT" &&
		c.ProposedBy == a.Initiator && c.ApprovedBy == a.Grantee && c.Authorities != "" &&
		c.ApprovedAt == id.StartedAt && c.ActivatedAt == id.StartedAt && c.ExpiresAt != ""
}

type control struct {
	Kind, Reason string
	Epoch        int64
}

type failures map[string]bool

func (bad failures) String() string {
	return strings.Join(slices.Sorted(maps.Keys(bad)), ",")
}

// For an uninterrupted DEVICE_LIST, only START and DISPATCHED advance
// execution_epoch. A snapshot can also open waves (api_fleet_waves.go),
// so never infer a wave from progress or apply this rule to snapshots.
func (db journal) checkControls(final bool, bad failures) {
	if string(db.ActiveWave) != "null" { // missing evidence is not SQL NULL
		bad["ACTIVE_WAVE"] = true
	}
	want := []control{{Kind: "CREATE"}, {Kind: "START", Epoch: 1}}
	if final {
		want = append(want, control{Kind: "DISPATCHED", Epoch: 2})
	}
	if db.Epoch != int64(len(want)-1) {
		bad["EPOCH"] = true
	}
	if !slices.Equal(db.Controls, want) {
		// Resume clears pause_reason and can be journaled as HANDOVER.
		// Diagnose the original pause. Neither kind qualifies for this roll.
		pause := false
		for _, e := range db.Controls {
			if e.Kind == "PAUSE" && e.Reason == "USER" {
				bad["USER_PAUSE"], pause = true, true
			}
			if e.Kind == "AUTO_PAUSE" {
				bad["AUTO_PAUSE"], pause = true, true
			}
		}
		if !pause {
			bad["CONTROL_HISTORY"] = true
		}
	}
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

func checkWrites(dir, prefix string, bad failures) error {
	var old, next fixture
	if err := read(dir, "write-old", &old); err != nil {
		return err
	}
	if err := read(dir, "write-new", &next); err != nil {
		return err
	}
	if !writes(prefix, old, next) {
		bad["VERSION_WRITE"] = true
	}
	return nil
}

func key(tenant string, id int64) int64 {
	// Same namespace as device-management/model.fleetOpKey. Bash cannot
	// pass the embedded NULs to apiprobe bulkchange lockkey --name.
	return rdb.AdvisoryLockKey(tenant + "\x00fleet-op\x00" + strconv.FormatInt(id, 10))
}

// retryable are the codes the posting engine retries a line under (RecordFleetLineRetry and its
// callers in device-management/model). Any other code is one this judge cannot vouch for.
var retryable = []string{"DEVICE_BUSY", "ATTRIBUTE_ROW_BUSY", "CONNECTION_LOST", "DEADLOCK", "SERIALIZATION",
	"LOCK_TIMEOUT", "STATEMENT_TIMEOUT", "POST_DEADLINE", "POST_ERROR", "CONTROL_DEFERRED", "DECLARATION_MOVED"}

// recovered reports whether the operation's last error is history. The engine never clears that field,
// so the lines decide: the code must be a retryable one, a line must carry it, and every line that met
// an error must have been applied since. judge checks separately that each was applied exactly once.
func (c checkpoint) recovered() bool {
	if !slices.Contains(retryable, c.Status.LastErrorCode) || c.DB.LastErrorAt == "" {
		return false
	}
	carried := false
	for _, row := range c.DB.Rows {
		if row.LastErrorCode == "" {
			continue
		}
		if row.Posting != "POSTED" || !slices.Contains(retryable, row.LastErrorCode) {
			return false
		}
		carried = carried || row.LastErrorCode == c.Status.LastErrorCode
	}
	return carried
}

// note says what a passing checkpoint's sticky last error was.
func (c checkpoint) note(stage string) string {
	if c.Status.LastErrorCode == "" {
		return ""
	}
	return fmt.Sprintf("BULKROLL NOTE %s last error %s at %s: every line that met an error was applied exactly once since\n",
		stage, c.Status.LastErrorCode, c.DB.LastErrorAt)
}

func header(f fixture, base, db journal, final, candidate bool) failures {
	bad := failures{}
	n, id := len(f.Devices), db.Identity
	if id != base.Identity || id.ID <= 0 || id.Tenant == "" || id.Token == "" ||
		id.Kind != "config.set" || id.TargetKind != "DEVICE_LIST" || id.StartedAt == "" ||
		id.RequestDigest == "" || id.PlanDigest == "" || id.ContractVersion != 1 || id.ContractDigest == "" ||
		db.Creates != 1 || db.Starts != 1 || db.Resumes != 0 || db.Targets != n ||
		f.Start.Token != id.Token || f.Start.TargetCount != n || f.Start.Dispatch != "RUNNING" ||
		f.Start.ContractDigest != id.ContractDigest {
		bad["OPERATION_IDENTITY"] = true
	}
	if candidate {
		db.checkControls(final, bad)
		if !db.approved(base, f.Prefix) {
			bad["APPROVAL"] = true
		}
	}
	return bad
}

func judge(f fixture, base journal, c checkpoint, final, candidate bool) failures {
	n := len(f.Devices)
	db, s := c.DB, c.Status
	id := db.Identity
	bad := header(f, base, db, final, candidate)
	if s.Token != id.Token || s.ContractDigest != id.ContractDigest ||
		s.TargetCount != n || s.Dispatch != db.Dispatch || s.Evidence != db.Evidence {
		bad["OPERATION_IDENTITY"] = true
	}
	// RATE_LIMIT is pacing, not an error: with two pods driving one operation, the pod that finds the
	// second's permits already spent reports it until the next pass that posts. The fence can freeze
	// either reading. A closed operation has nothing left to pace, so there it is an error again.
	paced := !final && s.HoldCode == "RATE_LIMIT"
	if s.PauseReason != "" || (s.HoldCode != "" && !paced) || (s.LastErrorCode != "" && !c.recovered()) {
		bad["WRITE_ERROR"] = true
	}
	if final {
		if s.Dispatch != "DISPATCHED" || s.Evidence != "CLOSED" {
			bad["NOT_CLOSED"] = true
		}
	} else if s.Dispatch != "RUNNING" || s.Evidence != "OPEN" || (!candidate && (db.Epoch != base.Epoch || db.Epoch <= 0)) {
		bad["NOT_RUNNING"] = true
	}
	if candidate && !final {
		o := db.Owner
		if o.Database == "" || o.PID <= 0 || o.BackendStart == "" ||
			o.Key != key(base.Identity.Tenant, base.Identity.ID) || o != base.Owner {
			bad["FENCE_OWNER"] = true
		}
	}
	if n < 2 || len(f.Seed) != n || len(c.Lines) != n || len(db.Rows) != n || len(base.Rows) != n {
		bad["CARDINALITY"] = true
		return bad
	}
	seen := make(map[int64]bool, n)
	posted := 0
	for i, l := range c.Lines {
		row, seed := db.Rows[i], f.Seed[i]
		d := row.Device
		if l.Ordinal != i+1 || row.Ordinal != i+1 {
			bad["ORDINAL_COVERAGE"] = true
		}
		if seed.ID <= 0 || seen[seed.ID] || d.ID != seed.ID || seed.Token == "" || seed.Token != f.Devices[i] ||
			l.TargetToken != seed.Token || d.Token != seed.Token || l.Redacted {
			bad["TARGET_IDENTITY"] = true
		}
		seen[seed.ID] = true
		if l != row.line || l.Code != "" {
			bad["JOURNAL_MISMATCH"] = true
		}
		before := base.Rows[i]
		if !final && row != before {
			bad["HELD_PROGRESS"] = true
		}
		if l.Posting == "PLANNED" && (row.Attempts != 0 || row.LastErrorCode != "") {
			bad["LINE_ERROR"] = true
		}
		if l.Posting == "PLANNED" && !final {
			if d != seed || l.PostedRevision != 0 || l.Prior != "" || l.PostedValue != "" ||
				l.Settlement != "" || l.EvidenceBasis != "" || row.PostedEpoch != 0 || row.EvidenceRevision != 0 || row.PostedUS != 0 {
				bad["PLANNED_EFFECT"] = true
			}
			continue
		}
		if l.Posting != "POSTED" {
			bad["POSTING"] = true
			continue
		}
		posted++
		if row.PostedEpoch != base.Epoch || (candidate && row.PostedUS <= 0) {
			bad["POSTING"] = true
		}
		if before.Posting == "POSTED" && (l.Prior != before.Prior || l.PostedValue != before.PostedValue ||
			l.PostedRevision != before.PostedRevision || d != before.Device || row.PostedUS != before.PostedUS) {
			bad["REPOST"] = true
		}
		if !effect(row, seed, id.Token) {
			bad["DEVICE_EFFECT"] = true
		}
		if final {
			if l.Settlement != "CONFIRMED" || l.EvidenceBasis != "REPORT_LOG" || row.EvidenceRevision != d.Revision {
				bad["SETTLEMENT"] = true
			}
		} else if l.Settlement != "" || l.EvidenceBasis != "" || row.EvidenceRevision != 0 {
			bad["PREMATURE_SETTLEMENT"] = true
		}
	}
	if !final && (posted == 0 || posted == n) {
		bad["NO_HANDOFF"] = true
	}
	want := map[string]int{
		"planned": n - posted, "posted": posted, "refused": 0, "skipped": 0, "cancelled": 0,
		"confirmed": 0, "failed": 0, "superseded": 0, "ambiguous": 0, "resolved": 0, "awaitingEvidence": posted,
	}
	if final {
		want["confirmed"], want["awaitingEvidence"] = n, 0
	}
	if !maps.Equal(s.Progress, want) {
		bad["ACCOUNTING"] = true
	}
	return bad
}

func effect(row entry, seed device, token string) bool {
	d := row.Device
	return seed.Revision > 0 && d.Revision == seed.Revision+1 && row.PostedRevision == d.Revision &&
		d.Value == "bulk-"+token && d.Generation > seed.Generation &&
		matches(row.Prior, seed) && matches(row.PostedValue, d)
}

// During live posting a paged API read cannot share the journal's snapshot.
// E5 is one committed row and its device head from a single statement: the first
// line posted after the old release's last pod was gone, so the new release posted it.
// It must still be the same post when ingress reports closure.
func continuation(f fixture, base, first journal, stoppedUS int64, final *journal) failures {
	bad := header(f, base, first, first.Dispatch == "DISPATCHED", true)
	if first.Owner != (fence{}) || first.Evidence != "OPEN" || (first.Dispatch != "RUNNING" && first.Dispatch != "DISPATCHED") ||
		len(first.Rows) != 1 || len(base.Rows) != len(f.Seed) {
		bad["CONTINUATION"] = true
		return bad
	}
	r := first.Rows[0]
	i := r.Ordinal - 1
	if i < 0 || i >= len(base.Rows) || base.Rows[i].Posting != "PLANNED" ||
		r.TargetToken != base.Rows[i].TargetToken || r.Device.ID != f.Seed[i].ID || r.Device.Token != r.TargetToken ||
		r.Posting != "POSTED" || r.PostedEpoch != 1 || r.Redacted || r.Code != "" ||
		r.Settlement != "" || r.EvidenceBasis != "" || r.EvidenceRevision != 0 || !effect(r, f.Seed[i], first.Identity.Token) {
		bad["CONTINUATION"] = true
	}
	if base.ObservedUS <= 0 || stoppedUS < base.ObservedUS || r.PostedUS < stoppedUS || first.ObservedUS < r.PostedUS {
		bad["LIVENESS"] = true
	}
	if final != nil {
		if i < 0 || i >= len(final.Rows) {
			bad["CONTINUATION"] = true
		} else {
			done := final.Rows[i]
			done.Settlement, done.EvidenceBasis, done.EvidenceRevision = "", "", 0
			if done != r {
				bad["CONTINUATION"] = true
			}
		}
	}
	return bad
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

func read(dir, name string, dst any) error {
	b, err := os.ReadFile(filepath.Join(dir, name+".json"))
	if err == nil {
		if strings.TrimSpace(string(b)) == "null" {
			return fmt.Errorf("%s: null evidence", name)
		}
		err = json.Unmarshal(b, dst)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// Replay every required barrier up to stage, including on a final-only
// invocation. Evidence errors are inconclusive, never a successful plant.
func check(dir, stage string, candidate bool) (failures, error) {
	var f fixture
	if err := read(dir, "bulk", &f); err != nil {
		return nil, err
	}
	f.Seed, f.Start = nil, status{}
	if err := read(dir, "seed", &f.Seed); err != nil {
		return nil, err
	}
	if err := read(dir, "start", &f.Start); err != nil {
		return nil, err
	}
	stages := []string{"base", "old", "new", "final"}
	if candidate {
		stages = []string{"base", "old", "first", "final"}
	}
	bad := failures{}
	var base, first journal
	var stoppedUS int64
	for _, name := range stages {
		if name == "first" {
			if err := read(dir, "stopped", &stoppedUS); err != nil {
				return nil, err
			}
			if err := read(dir, "first-journal", &first); err != nil {
				return nil, err
			}
			requests, err := os.ReadFile(filepath.Join(dir, "requests.txt"))
			if err != nil || len(strings.Fields(string(requests))) == 0 {
				return nil, fmt.Errorf("missing or empty request transcript: %v", err)
			}
			want := "start wait status lines status lines"
			if stage == "final" {
				want += " wait wait status lines"
			}
			if strings.Join(strings.Fields(string(requests)), " ") != want {
				bad["AUTOMATIC"] = true
			}
			if err := checkWrites(dir, f.Prefix, bad); err != nil {
				return nil, err
			}
			if stage == name {
				maps.Copy(bad, continuation(f, base, first, stoppedUS, nil))
				return bad, nil
			}
			continue
		}
		var c checkpoint
		for suffix, dst := range map[string]any{"status": &c.Status, "lines": &c.Lines, "journal": &c.DB} {
			if err := read(dir, name+"-"+suffix, dst); err != nil {
				return nil, err
			}
		}
		switch name {
		case "base":
			base = c.DB
		case "new":
			if err := checkWrites(dir, f.Prefix, bad); err != nil {
				return nil, err
			}
		case "final":
			if candidate {
				maps.Copy(bad, continuation(f, base, first, stoppedUS, &c.DB))
			}
		}
		maps.Copy(bad, judge(f, base, c, name == "final", candidate))
		if name == "final" && len(bad) == 0 {
			// N09 changes only the second ordinal in both projections.
			c.Lines[1].Ordinal, c.DB.Rows[1].Ordinal = c.Lines[0].Ordinal, c.DB.Rows[0].Ordinal
			if got := judge(f, base, c, true, candidate); got.String() != "ORDINAL_COVERAGE" {
				return nil, fmt.Errorf("BULKROLL N09 inconclusive or survived: %q", got)
			}
			fmt.Println("BULKROLL CONTROL N09 KILLED reason=ORDINAL_COVERAGE")
		}
		if name == stage {
			if len(bad) == 0 {
				fmt.Print(c.note(name))
				fmt.Printf("BULKROLL %s %s/%s posted=%d planned=%d confirmed=%d\n",
					name, c.Status.Dispatch, c.Status.Evidence, c.Status.Progress["posted"], c.Status.Progress["planned"], c.Status.Progress["confirmed"])
			}
			return bad, nil
		}
	}
	return nil, fmt.Errorf("unknown stage %q", stage)
}

func main() {
	if len(os.Args) == 4 && os.Args[1] == "check-snapshot-roll" {
		os.Exit(checkSnapshotRoll(os.Args[2], os.Args[3], os.Stdout, os.Stderr))
	}
	if len(os.Args) == 4 && os.Args[1] == "check-snapshot" {
		os.Exit(checkSnapshotFiles(os.Args[2], os.Args[3], os.Stdout, os.Stderr))
	}
	if len(os.Args) == 4 && os.Args[1] == "key" {
		id, err := strconv.ParseInt(os.Args[3], 10, 64)
		if err != nil || id <= 0 || os.Args[2] == "" {
			os.Exit(2)
		}
		fmt.Println(key(os.Args[2], id))
		return
	}
	if len(os.Args) != 4 || (os.Args[1] != "check" && os.Args[1] != "check-v2") {
		fmt.Fprintln(os.Stderr, "usage: bulkroll key TENANT ID | check|check-v2 DIR base|old|new|first|final | check-snapshot|check-snapshot-roll BUNDLE EXPECTED")
		os.Exit(2)
	}
	bad, err := check(os.Args[2], os.Args[3], os.Args[1] == "check-v2")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if len(bad) != 0 {
		fmt.Println(os.Args[3], bad)
		os.Exit(3)
	}
}
