// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// Two targets stand in for the 2,000. apiprobe/bulkchange.go:313-337 seeds
// both keys on the first three devices. upgrade-rig.sh:5298-5307 reads the
// heads and starts config.set. IDs, sequence values and time are examples.
// The api_* references below are in services/device-management/model.
func recorded(t *testing.T, final bool) (fixture, journal, checkpoint) {
	t.Helper()
	a := device{"br-00001", "seed-1", 11, 2, 17}
	b := device{"br-00002", "seed-2", 22, 2, 21}
	f := fixture{Prefix: "br", Devices: []string{a.Token, b.Token}, Seed: []device{a, b}}
	// api_fleet_operation_plan.go:69-73,190,408-423,449-458 seals these
	// inputs. api_fleet_operation.go:214-227,414-421,447-463 writes the
	// header, PLANNED lines and CREATE. Start sets started_at and RUNNING
	// (api_fleet_operation_control.go:349-361), with no active wave.
	intent := map[string]any{"key": "br-mode", "valueType": "STRING", "value": "bulk-br-main", "unset": false}
	rate := int64(10)
	safety := ledger.Safety{MaxPostsPerSecond: &rate, SettleDeadlineSeconds: 3600}
	req, err := ledger.RequestDigest(ledger.RequestDigestInput{Kind: "config.set", Intent: intent, TargetTokens: f.Devices, Safety: safety})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := ledger.PlanDigest(ledger.PlanDigestInput{Lines: []ledger.PlanLine{
		{Ordinal: 1, TargetID: &a.ID, Admission: "ADMITTED"}, {Ordinal: 2, TargetID: &b.ID, Admission: "ADMITTED"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	v := ledger.ContractDigestInput{V: 1, Kind: "config.set", Intent: intent,
		PlanDigest: plan, Safety: safety, Approval: ledger.Approval{Kind: "HUMAN_DIRECT", PolicyVersion: 1}}
	body, err := ledger.Canonical(v)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := ledger.Canonical(intent)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := ledger.ContractDigest(v)
	if err != nil {
		t.Fatal(err)
	}
	id := identity{42, 1, "tenant", "br-main", "config.set", "DEVICE_LIST", "2026-12-15T00:00:00Z", req, plan, digest}
	s := status{Token: id.Token, ContractDigest: digest, Dispatch: "RUNNING", Evidence: "OPEN", TargetCount: 2}
	f.Start = s
	// api_configuration.go:290-304 mints revisions. api_attribute_generation.go:81-90
	// allocates generations. api_fleet_snapshot_post.go:150-179 builds the images
	// and api_fleet_operation_post.go:485-502,626-644 claims each line.
	var first entry
	if err := json.Unmarshal([]byte(`{"ordinal":1,"targetToken":"br-00001","posting":"POSTED","postedRevision":3,
		"postedUS":100,"postedEpoch":1,"device":{"token":"br-00001","id":11,"revision":3,"generation":93,"value":"bulk-br-main"}}`), &first); err != nil {
		t.Fatal(err)
	}
	first.Prior = `{"present":true,"valueType":"STRING","value":"seed-1","generation":17}`
	first.PostedValue = `{"present":true,"valueType":"STRING","value":"bulk-br-main","generation":93}`
	second := entry{line: line{Ordinal: 2, TargetToken: b.Token, Posting: "PLANNED"}, Device: b}
	// model_fleet_operations.go:39 starts at zero. Each control writes the
	// increment to header and event (api_fleet_operation_control.go:244-253).
	base := journal{Identity: id, Dispatch: "RUNNING", Evidence: "OPEN", Epoch: 1,
		Targets: 2, Creates: 1, Starts: 1, Rows: []entry{first, second}}
	if err := json.Unmarshal([]byte(`{"activeWave":null,"controls":[{"kind":"CREATE"},{"kind":"START","epoch":1}]}`), &base); err != nil {
		t.Fatal(err)
	}
	base.ObservedUS = 200
	base.Owner = fence{"dc", "2026-12-15T00:00:01Z", key(id.Tenant, id.ID), 123}
	base.Approval = approval{Initiator: "alice", Grantee: "alice", GrantBoundAt: id.StartedAt,
		Intent: string(raw), Rate: 10, EffectiveRate: 10, Deadline: 3600, ThresholdsUnset: true, DriverProtocol: 1, ClaimsRequired: "false"}
	base.Contracts = []contract{{ID: 17, Version: 1, PolicyVersion: 1, Body: string(body), Digest: digest, ApprovalKind: "HUMAN_DIRECT",
		ProposedBy: "alice", ApprovedBy: "alice", Authorities: "device:write fleet:operate",
		ApprovedAt: id.StartedAt, ActivatedAt: id.StartedAt, ExpiresAt: "2026-12-16T00:00:00Z"}}
	db := base
	db.Contracts = slices.Clone(base.Contracts)
	db.Rows = slices.Clone(base.Rows)
	// api_fleet_operation.go:604-649 counts by posting and settlement.
	s.Progress = map[string]int{
		"planned": 1, "posted": 1, "refused": 0, "skipped": 0, "cancelled": 0, "confirmed": 0,
		"failed": 0, "superseded": 0, "ambiguous": 0, "resolved": 0, "awaitingEvidence": 1,
	}
	if final {
		// api_fleet_operation_drive.go:735-760,776-781 dispatches once.
		// core/ledger/settle.go:105-114 and api_fleet_settlement.go:317-324,
		// 369-379 settle APPLIED reports and close without changing epoch.
		if err := json.Unmarshal([]byte(`{"controls":[{"kind":"CREATE"},{"kind":"START","epoch":1},{"kind":"DISPATCHED","epoch":2}]}`), &db); err != nil {
			t.Fatal(err)
		}
		s.Dispatch, s.Evidence = "DISPATCHED", "CLOSED"
		s.Progress["planned"], s.Progress["posted"] = 0, 2
		s.Progress["confirmed"], s.Progress["awaitingEvidence"] = 2, 0
		db.Dispatch, db.Evidence, db.Epoch = s.Dispatch, s.Evidence, 2
		second.Posting, second.PostedRevision, second.PostedEpoch = "POSTED", 3, 1
		second.PostedUS = 400
		second.Prior = `{"present":true,"valueType":"STRING","value":"seed-2","generation":21}`
		second.PostedValue = `{"present":true,"valueType":"STRING","value":"bulk-br-main","generation":154}`
		second.Device = device{b.Token, "bulk-br-main", 22, 3, 154}
		db.Rows[1] = second
		for i := range db.Rows {
			r := &db.Rows[i]
			r.Settlement, r.EvidenceBasis, r.EvidenceRevision = "CONFIRMED", "REPORT_LOG", r.PostedRevision
		}
	}
	return f, base, checkpoint{s, []line{db.Rows[0].line, db.Rows[1].line}, db}
}

// met records a retryable error as RecordFleetLineRetry does: on the line, which keeps it after
// it is applied, and on the operation, which never clears it.
func met(c *checkpoint, i int, code string) {
	c.DB.Rows[i].Attempts++
	c.DB.Rows[i].LastErrorCode = code
	c.Status.LastErrorCode, c.DB.LastErrorAt = code, "2026-12-15T00:00:02Z"
}

func TestBulkroll(t *testing.T) {
	for _, tt := range []struct {
		name  string
		final bool
		want  string
		plant func(*checkpoint)
	}{
		{"running", false, "", nil},
		{"closed", true, "", nil},
		{"not running", false, "NOT_RUNNING", func(c *checkpoint) { c.Status.Dispatch, c.DB.Dispatch = "READY", "READY" }},
		{"unexplained epoch", true, "EPOCH", func(c *checkpoint) { c.DB.Epoch++ }},
		{"missing dispatch increment", true, "EPOCH", func(c *checkpoint) { c.DB.Epoch-- }},
		{"epoch regressed", true, "EPOCH", func(c *checkpoint) { c.DB.Epoch = 0 }},
		{"dispatched with planned remainder", false, "NOT_RUNNING", func(c *checkpoint) {
			c.DB.Dispatch, c.Status.Dispatch = "DISPATCHED", "DISPATCHED"
		}},
		{"restart", true, "OPERATION_IDENTITY", func(c *checkpoint) { c.DB.Starts++ }},
		{"replacement", true, "OPERATION_IDENTITY", func(c *checkpoint) { c.DB.Identity.ID++ }},
		{"different plan", true, "APPROVAL,OPERATION_IDENTITY", func(c *checkpoint) { c.DB.Identity.PlanDigest = "changed" }},
		{"approver", true, "APPROVAL", func(c *checkpoint) { c.DB.Contracts[0].ApprovedBy = "eve" }},
		{"authority", true, "APPROVAL", func(c *checkpoint) { c.DB.Contracts[0].Authorities = "device:read" }},
		{"new grant", false, "APPROVAL", func(c *checkpoint) { c.DB.Approval.GrantBoundAt += "1" }},
		{"extra contract", true, "APPROVAL", func(c *checkpoint) { c.DB.Contracts = append(c.DB.Contracts, c.DB.Contracts[0]) }},
		{"missing contract", true, "APPROVAL", func(c *checkpoint) { c.DB.Contracts = nil }},
		{"owner recycled", false, "FENCE_OWNER", func(c *checkpoint) { c.DB.Owner.BackendStart += "1" }},
		{"wrong database", false, "FENCE_OWNER", func(c *checkpoint) { c.DB.Owner.Database = "other" }},
		{"wrong key", false, "FENCE_OWNER", func(c *checkpoint) { c.DB.Owner.Key++ }},
		{"no PID", false, "FENCE_OWNER", func(c *checkpoint) { c.DB.Owner.PID = 0 }},
		{"posting epoch", true, "POSTING", func(c *checkpoint) { c.DB.Rows[1].PostedEpoch++ }},
		{"planned write", false, "HELD_PROGRESS,PLANNED_EFFECT", func(c *checkpoint) { c.DB.Rows[1].Device.Generation++ }},
		{"early settlement", false, "HELD_PROGRESS,PREMATURE_SETTLEMENT", func(c *checkpoint) {
			c.DB.Rows[0].Settlement, c.Lines[0].Settlement = "CONFIRMED", "CONFIRMED"
		}},
		{"combined", true, "ACCOUNTING,ACTIVE_WAVE,CONTROL_HISTORY,EPOCH,ORDINAL_COVERAGE,SETTLEMENT", func(c *checkpoint) {
			c.Status.Progress["posted"]--
			c.DB.ActiveWave = nil
			c.DB.Controls = nil
			c.DB.Epoch++
			c.Lines[1].Ordinal, c.DB.Rows[1].Ordinal = 1, 1
			c.DB.Rows[0].EvidenceRevision--
		}},
		{"write error", false, "WRITE_ERROR", func(c *checkpoint) { c.Status.LastErrorCode = "ERROR" }},
		{"retried and closed", true, "", func(c *checkpoint) { met(c, 1, "DEVICE_BUSY") }},
		{"still in error", false, "HELD_PROGRESS,LINE_ERROR,WRITE_ERROR", func(c *checkpoint) { met(c, 1, "DEVICE_BUSY") }},
		{"one of two still in error", false, "HELD_PROGRESS,LINE_ERROR,WRITE_ERROR", func(c *checkpoint) {
			met(c, 1, "DEADLOCK")
			met(c, 0, "DEVICE_BUSY")
		}},
		{"line error the operation lost", false, "HELD_PROGRESS,LINE_ERROR", func(c *checkpoint) {
			met(c, 1, "DEVICE_BUSY")
			c.Status.LastErrorCode = ""
		}},
		{"unknown code on good lines", true, "WRITE_ERROR", func(c *checkpoint) { met(c, 1, "ERROR") }},
		{"unknown line code", true, "WRITE_ERROR", func(c *checkpoint) {
			met(c, 0, "ERROR")
			met(c, 1, "DEVICE_BUSY")
		}},
		{"error no line met", true, "WRITE_ERROR", func(c *checkpoint) {
			c.Status.LastErrorCode, c.DB.LastErrorAt = "DEVICE_BUSY", "2026-12-15T00:00:02Z"
		}},
		{"error without its time", true, "WRITE_ERROR", func(c *checkpoint) {
			met(c, 1, "DEVICE_BUSY")
			c.DB.LastErrorAt = ""
		}},
		{"retried and applied twice", true, "DEVICE_EFFECT", func(c *checkpoint) {
			met(c, 1, "DEVICE_BUSY")
			c.DB.Rows[1].Device.Revision++
			c.DB.Rows[1].PostedRevision++
			c.DB.Rows[1].EvidenceRevision++
			c.Lines[1].PostedRevision++
		}},
		{"paced", false, "", func(c *checkpoint) { c.Status.HoldCode = "RATE_LIMIT" }},
		{"paced with an error", false, "WRITE_ERROR", func(c *checkpoint) {
			c.Status.HoldCode, c.Status.LastErrorCode = "RATE_LIMIT", "ERROR"
		}},
		{"post error hold", false, "WRITE_ERROR", func(c *checkpoint) { c.Status.HoldCode = "POST_ERROR" }},
		{"any other hold", false, "WRITE_ERROR", func(c *checkpoint) { c.Status.HoldCode = "CONTROL_PENDING" }},
		{"paced and paused", false, "WRITE_ERROR", func(c *checkpoint) {
			c.Status.HoldCode, c.Status.PauseReason = "RATE_LIMIT", "USER"
		}},
		{"paced after closing", true, "WRITE_ERROR", func(c *checkpoint) { c.Status.HoldCode = "RATE_LIMIT" }},
		{"still open", true, "NOT_CLOSED", func(c *checkpoint) { c.DB.Evidence, c.Status.Evidence = "OPEN", "OPEN" }},
		{"lost", true, "CARDINALITY", func(c *checkpoint) { c.Lines = c.Lines[:1] }},
		{"N09", true, "ORDINAL_COVERAGE", func(c *checkpoint) { c.Lines[1].Ordinal, c.DB.Rows[1].Ordinal = 1, 1 }},
		{"wrong target", true, "TARGET_IDENTITY", func(c *checkpoint) { c.DB.Rows[1].Device.ID = 11 }},
		{"substitute", true, "TARGET_IDENTITY", func(c *checkpoint) {
			// API, journal and device agree. Only the frozen membership disagrees.
			r := &c.DB.Rows[1]
			r.Device.ID, r.Device.Token, r.TargetToken, c.Lines[1].TargetToken = 33, "br-00003", "br-00003", "br-00003"
		}},
		{"omitted counter", true, "ACCOUNTING", func(c *checkpoint) { delete(c.Status.Progress, "failed") }},
		{"balanced counters", true, "ACCOUNTING", func(c *checkpoint) {
			c.Status.Progress["confirmed"]--
			c.Status.Progress["failed"]++
		}},
		{"API vs journal", true, "JOURNAL_MISMATCH", func(c *checkpoint) { c.Lines[1].PostedRevision++ }},
		{"reposted", true, "REPOST", func(c *checkpoint) {
			r := &c.DB.Rows[0]
			r.Device.Generation = 155
			r.PostedValue = `{"present":true,"valueType":"STRING","value":"bulk-br-main","generation":155}`
			c.Lines[0] = r.line
		}},
		{"double revision", true, "DEVICE_EFFECT", func(c *checkpoint) {
			// All final witnesses agree. Only the original seed exposes the extra revision.
			c.DB.Rows[1].Device.Revision++
			c.DB.Rows[1].PostedRevision++
			c.DB.Rows[1].EvidenceRevision++
			c.Lines[1].PostedRevision++
		}},
		{"same value rewritten", true, "DEVICE_EFFECT", func(c *checkpoint) { c.DB.Rows[1].Device.Generation++ }},
		{"wrong prior", true, "DEVICE_EFFECT", func(c *checkpoint) {
			c.Lines[1].Prior = c.Lines[0].Prior
			c.DB.Rows[1].Prior = c.Lines[1].Prior
		}},
		{"wrong report", true, "SETTLEMENT", func(c *checkpoint) { c.DB.Rows[1].EvidenceRevision-- }},
		{"fallback", true, "SETTLEMENT", func(c *checkpoint) {
			c.Lines[1].EvidenceBasis, c.DB.Rows[1].EvidenceBasis = "LATEST_STATE", "LATEST_STATE"
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, base, c := recorded(t, tt.final)
			if tt.plant != nil {
				tt.plant(&c)
			}
			if got := judge(f, base, c, tt.final, true).String(); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRecoveredErrorIsNoted(t *testing.T) {
	// The retry came before the fence, so the base checkpoint carries it too.
	for _, final := range []bool{false, true} {
		f, base, c := recorded(t, final)
		if got := c.note("old"); got != "" {
			t.Fatalf("noted an operation without errors: %q", got)
		}
		met(&c, 0, "DEVICE_BUSY")
		if !final {
			base = c.DB
		}
		if got := judge(f, base, c, final, true).String(); got != "" {
			t.Fatalf("final %v: a retried and applied line: %q", final, got)
		}
		if got := c.note("old"); !strings.Contains(got, "DEVICE_BUSY at 2026-12-15T00:00:02Z") {
			t.Fatalf("the note lost the code or its time: %q", got)
		}
	}
}

func TestControlEvidence(t *testing.T) {
	// PAUSE/USER is written by api_fleet_operation_control.go:521-527,
	// HANDOVER by api_fleet_operation_control.go:815-824 and AUTO_PAUSE
	// by api_fleet_operation_drive.go:37-40,718-724. Neither pause
	// qualifies for an uninterrupted roll. Change only the control witness.
	for _, tt := range []struct{ evidence, want string }{
		{`{"activeWave":0}`, "ACTIVE_WAVE"},
		{`{"activeWave":-1}`, "ACTIVE_WAVE"},
		{`{"controls":null}`, "CONTROL_HISTORY"},
		{`{"controls":[{"kind":"CREATE"},{"kind":"START","epoch":1},{"kind":"DISPATCHED","epoch":3}]}`, "CONTROL_HISTORY"},
		{`{"controls":[{"kind":"CREATE"},{"kind":"START","epoch":1},{"kind":"HANDOVER","epoch":2}]}`, "CONTROL_HISTORY"},
		{`{"controls":[{"kind":"CREATE"},{"kind":"START","epoch":1},{"kind":"PAUSE","reason":"USER","epoch":2}]}`, "USER_PAUSE"},
		{`{"controls":[{"kind":"CREATE"},{"kind":"START","epoch":1},{"kind":"PAUSE","reason":"AUTHORITY_REVOKED","epoch":2}]}`, "CONTROL_HISTORY"},
		{`{"controls":[{"kind":"CREATE"},{"kind":"START","epoch":1},{"kind":"AUTO_PAUSE","reason":"AUTHORITY_REVOKED","epoch":2}]}`, "AUTO_PAUSE"},
	} {
		t.Run(tt.evidence, func(t *testing.T) {
			f, base, c := recorded(t, true)
			if err := json.Unmarshal([]byte(tt.evidence), &c.DB); err != nil {
				t.Fatal(err)
			}
			if got := judge(f, base, c, true, true).String(); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCheckpointVersions(t *testing.T) {
	for _, final := range []bool{false, true} {
		f, base, c := recorded(t, final)
		c.DB.ActiveWave = nil
		if got := judge(f, base, c, final, true).String(); got != "ACTIVE_WAVE" {
			t.Fatalf("missing wave field: %q", got)
		}
		// Archived v1.18 captures have neither of the additional fields.
		c.DB.Controls = nil
		if got := judge(f, base, c, final, false).String(); got != "" {
			t.Fatalf("legacy checkpoint: %q", got)
		}
		if !final {
			c.DB.Epoch++
			if got := judge(f, base, c, false, false).String(); got != "NOT_RUNNING" {
				t.Fatalf("legacy fence moved: %q", got)
			}
		}
	}
}

func TestUnexplainedStartEpoch(t *testing.T) {
	f, _, c := recorded(t, false)
	// The header and post agree across the fence. Keep START intact so
	// the event sequence itself is valid.
	c.DB.Epoch, c.DB.Rows[0].PostedEpoch = 2, 2
	if got := judge(f, c.DB, c, false, true).String(); got != "EPOCH" {
		t.Fatalf("unexplained start epoch: %q", got)
	}
}

func TestHandoff(t *testing.T) {
	for _, posted := range []int{0, 1, 2} {
		f, base, c := recorded(t, false)
		if posted < 2 {
			c.DB.Rows[0] = entry{line: line{Ordinal: 1, TargetToken: f.Devices[0], Posting: "PLANNED"}, Device: f.Seed[0]}
		}
		if posted > 0 {
			_, _, done := recorded(t, true)
			r := done.DB.Rows[1]
			r.Settlement, r.EvidenceBasis, r.EvidenceRevision = "", "", 0
			c.DB.Rows[1] = r
		}
		c.Lines = []line{c.DB.Rows[0].line, c.DB.Rows[1].line}
		p := c.Status.Progress
		p["posted"], p["planned"], p["awaitingEvidence"] = posted, 2-posted, posted
		want := "NO_HANDOFF"
		if posted == 1 {
			// Same totals, valid individual effects, different posted line.
			if got := judge(f, base, c, false, true).String(); got != "HELD_PROGRESS" {
				t.Fatalf("progress changed under fence: %q", got)
			}
			want = ""
		}
		if got := judge(f, c.DB, c, false, true).String(); got != want {
			t.Fatalf("%d posts: got %q, want %q", posted, got, want)
		}
	}
}

func TestOverlap(t *testing.T) {
	if key("tenant", 42) != rdb.AdvisoryLockKey("tenant\x00fleet-op\x0042") {
		t.Fatal("wrong operation fence")
	}
	a := fixture{Prefix: "brold", Devices: []string{"brold-00001"}}
	b := fixture{Prefix: "brnew", Devices: []string{"brnew-00001"}}
	if !writes("br", a, b) || writes("br", a, a) || writes("br", fixture{}, b) || writes("br", a, fixture{}) {
		t.Fatal("need both independent write receipts")
	}
}

func TestApprovalAtStart(t *testing.T) {
	for _, plant := range []func(*journal){
		func(j *journal) { j.Contracts[0].Body = "{}" },
		func(j *journal) { j.Contracts[0].Digest = "wrong" },
		func(j *journal) { j.Contracts[0].ApprovedAt = "" },
		func(j *journal) { j.Approval.EffectiveRate++ },
		func(j *journal) { j.Approval.ClaimsRequired = "" },
		func(j *journal) { j.Approval.Grantee = "eve" },
		func(j *journal) { j.Approval.GrantBoundAt += "1" },
	} {
		f, _, c := recorded(t, false)
		plant(&c.DB)
		if got := judge(f, c.DB, c, false, true).String(); got != "APPROVAL" {
			t.Fatalf("malformed baseline approval: %q", got)
		}
	}
}

func evidence(t *testing.T) map[string]any {
	t.Helper()
	f, base, held := recorded(t, false)
	_, _, done := recorded(t, true)
	first := base
	first.Controls = slices.Clone(base.Controls)
	r := done.DB.Rows[1]
	r.Settlement, r.EvidenceBasis, r.EvidenceRevision = "", "", 0
	first.Rows, first.ObservedUS, first.Owner = []entry{r}, 500, fence{}
	files := map[string]any{
		"bulk":          fixture{Prefix: f.Prefix, Devices: f.Devices},
		"seed":          f.Seed,
		"start":         f.Start,
		"write-old":     fixture{Prefix: "brold", Devices: []string{"brold-00001"}},
		"write-new":     fixture{Prefix: "brnew", Devices: []string{"brnew-00001"}},
		"release":       300,
		"first-journal": first,
	}
	for _, stage := range []string{"base", "old", "new", "held", "final"} {
		c := held
		if stage == "final" {
			c = done
		}
		files[stage+"-status"], files[stage+"-lines"], files[stage+"-journal"] = c.Status, c.Lines, c.DB
	}
	return files
}

const transcript = "start wait status lines status lines status lines status lines wait wait status lines"

func save(t *testing.T, dir string, files map[string]any, requests string) {
	t.Helper()
	for name, v := range files {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".json"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "requests.txt"), []byte(requests), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCandidateReplay(t *testing.T) {
	for _, tt := range []struct {
		name, want string
		plant      func(*journal)
	}{
		{"clean", "", func(*journal) {}},
		{"no progress", "CONTINUATION", func(j *journal) { j.Rows = nil }},
		{"still locked", "CONTINUATION", func(j *journal) { j.Owner.PID = 123 }},
		{"already posted", "CONTINUATION", func(j *journal) { j.Rows[0].Ordinal = 1 }},
		{"late", "LIVENESS", func(j *journal) { j.ObservedUS = 60000301 }},
		{"before release", "CONTINUATION,LIVENESS", func(j *journal) { j.Rows[0].PostedUS = 299 }},
		{"moved grant", "APPROVAL", func(j *journal) { j.Approval.Grantee = "eve" }},
		{"silent handover", "CONTROL_HISTORY", func(j *journal) { j.Controls[1].Kind = "HANDOVER" }},
		{"wrong effect", "CONTINUATION", func(j *journal) { j.Rows[0].Device.Generation++ }},
		{"post changed at closure", "CONTINUATION", func(j *journal) { j.Rows[0].PostedUS++ }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir, files := t.TempDir(), evidence(t)
			j := files["first-journal"].(journal)
			tt.plant(&j)
			files["first-journal"] = j
			save(t, dir, files, transcript)
			if got, err := check(dir, "final", true); err != nil || got.String() != tt.want {
				t.Fatalf("got %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestAllBarriers(t *testing.T) {
	dir, files := t.TempDir(), evidence(t)
	save(t, dir, files, "start wait status lines status lines status lines status lines")
	if got, err := check(dir, "first", true); err != nil || len(got) != 0 {
		t.Fatalf("first progress: %q %v", got, err)
	}
	held := files["held-journal"].(journal)
	first := files["first-journal"].(journal)
	first.Rows = slices.Clone(first.Rows)
	first.Rows[0].Device.Generation++
	save(t, dir, map[string]any{"first-journal": first}, "start wait status lines status lines status lines status lines")
	if got, err := check(dir, "first", true); err != nil || got.String() != "CONTINUATION" {
		t.Fatalf("first effect disagrees with device: %q %v", got, err)
	}
	first.Rows = []entry{held.Rows[0]}
	first.Rows[0].PostedUS = 400
	save(t, dir, map[string]any{"first-journal": first}, "start wait status lines status lines status lines status lines")
	if got, err := check(dir, "first", true); err != nil || got.String() != "CONTINUATION" {
		t.Fatalf("valid effect but already posted under the fence: %q %v", got, err)
	}
	save(t, dir, files, transcript+" RESUME")
	if got, err := check(dir, "final", true); err != nil || got.String() != "AUTOMATIC" {
		t.Fatalf("resume in transcript: %q %v", got, err)
	}
	files["write-new"] = fixture{Prefix: "brnew"}
	j := files["held-journal"].(journal)
	j.Owner.BackendStart = "replaced"
	files["held-journal"] = j
	s := files["final-status"].(status)
	s.Progress["posted"]--
	s.Progress["refused"]++
	save(t, dir, files, transcript)
	if got, err := check(dir, "final", true); err != nil || got.String() != "ACCOUNTING,FENCE_OWNER,OVERLAP_WRITE" {
		t.Fatalf("independent barriers: %q %v", got, err)
	}
}

func TestEvidenceRequired(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, evidence(t), transcript)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if _, err := check(dir, "final", true); err == nil {
			t.Fatalf("missing %s accepted", e.Name())
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := check(dir, "final", true); err == nil {
			t.Fatalf("empty %s accepted", e.Name())
		}
		if err := os.WriteFile(path, original, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"held-status.json", "held-lines.json", "held-journal.json", "release.json", "requests.txt", "first-journal.json"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := check(dir, "final", false); err != nil || len(got) != 0 {
		t.Fatalf("legacy replay: %q %v", got, err)
	}
}
