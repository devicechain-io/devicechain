// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// Two targets stand in for the 2,000. The first was committed on the
// baseline; the second had no mode key and was still planned at handoff.
func recorded(t *testing.T, final bool) (fixture, journal, checkpoint) {
	t.Helper()
	a := device{"a", "seed-1", 11, 2, 17}
	b := device{"b", "", 22, 1, 0}
	s := status{Token: "op", ContractDigest: "digest", Dispatch: "RUNNING", Evidence: "OPEN", TargetCount: 2}
	f := fixture{Devices: []string{"a", "b"}, Seed: []device{a, b}, Start: s}
	id := identity{42, 1, "tenant", "op", "config.set", "DEVICE_LIST", "2026-12-15T00:00:00Z", "req", "plan", "digest"}
	var first entry
	if err := json.Unmarshal([]byte(`{"ordinal":1,"targetToken":"a","posting":"POSTED","postedRevision":3,
		"postedEpoch":1,"device":{"token":"a","id":11,"revision":3,"generation":93,"value":"bulk-op"}}`), &first); err != nil {
		t.Fatal(err)
	}
	first.Prior = `{"present":true,"value":"seed-1","generation":17}`
	first.PostedValue = `{"present":true,"value":"bulk-op","generation":93}`
	second := entry{line: line{Ordinal: 2, TargetToken: "b", Posting: "PLANNED"}, Device: b}
	base := journal{Identity: id, Dispatch: "RUNNING", Evidence: "OPEN", Epoch: 1,
		Targets: 2, Creates: 1, Starts: 1, Rows: []entry{first, second}}
	db := base
	db.Rows = slices.Clone(base.Rows)
	s.Progress = map[string]int{
		"planned": 1, "posted": 1, "refused": 0, "skipped": 0, "cancelled": 0, "confirmed": 0,
		"failed": 0, "superseded": 0, "ambiguous": 0, "resolved": 0, "awaitingEvidence": 1,
	}
	if final {
		s.Dispatch, s.Evidence = "DISPATCHED", "CLOSED"
		s.Progress["planned"], s.Progress["posted"] = 0, 2
		s.Progress["confirmed"], s.Progress["awaitingEvidence"] = 2, 0
		db.Dispatch, db.Evidence, db.Epoch = s.Dispatch, s.Evidence, 2
		second.Posting, second.PostedRevision, second.PostedEpoch = "POSTED", 2, 1
		second.Prior = `{"present":false,"generation":0}`
		second.PostedValue = `{"present":true,"value":"bulk-op","generation":154}`
		second.Device = device{"b", "bulk-op", 22, 2, 154}
		db.Rows[1] = second
		for i := range db.Rows {
			r := &db.Rows[i]
			r.Settlement, r.EvidenceBasis, r.EvidenceRevision = "CONFIRMED", "REPORT_LOG", r.PostedRevision
		}
	}
	return f, base, checkpoint{s, []line{db.Rows[0].line, db.Rows[1].line}, db}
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
		{"epoch moved", false, "NOT_RUNNING", func(c *checkpoint) { c.DB.Epoch++ }},
		{"moved under fence", false, "HELD_PROGRESS", func(c *checkpoint) { c.DB.Rows[1].Device.Revision++ }},
		{"restart", true, "OPERATION_IDENTITY", func(c *checkpoint) { c.DB.Starts++ }},
		{"replacement", true, "OPERATION_IDENTITY", func(c *checkpoint) { c.DB.Identity.ID++ }},
		{"different plan", true, "OPERATION_IDENTITY", func(c *checkpoint) { c.DB.Identity.PlanDigest = "changed" }},
		{"write error", false, "WRITE_ERROR", func(c *checkpoint) { c.Status.LastErrorCode = "ERROR" }},
		{"still open", true, "NOT_CLOSED", func(c *checkpoint) { c.DB.Evidence, c.Status.Evidence = "OPEN", "OPEN" }},
		{"lost", true, "CARDINALITY", func(c *checkpoint) { c.Lines = c.Lines[:1] }},
		{"N09", true, "ORDINAL_COVERAGE", func(c *checkpoint) { c.Lines[1] = c.Lines[0] }},
		{"wrong target", true, "TARGET_IDENTITY", func(c *checkpoint) { c.DB.Rows[1].Device.ID = 11 }},
		{"omitted counter", true, "ACCOUNTING", func(c *checkpoint) { delete(c.Status.Progress, "failed") }},
		{"stale counter", true, "ACCOUNTING", func(c *checkpoint) { c.Status.Progress["confirmed"]-- }},
		{"API vs journal", true, "JOURNAL_MISMATCH", func(c *checkpoint) { c.Lines[1].PostedRevision++ }},
		{"reposted", true, "REPOST", func(c *checkpoint) { c.DB.Rows[0].Device.Generation++ }},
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
			if got := judge(f, base, c, tt.final); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNoHandoff(t *testing.T) {
	for _, posted := range []int{0, 2} {
		f, _, c := recorded(t, false)
		if posted == 0 {
			c.DB.Rows[0] = entry{line: line{Ordinal: 1, TargetToken: "a", Posting: "PLANNED"}, Device: f.Seed[0]}
		} else {
			_, _, done := recorded(t, true)
			r := done.DB.Rows[1]
			r.Settlement, r.EvidenceBasis, r.EvidenceRevision = "", "", 0
			c.DB.Rows[1] = r
		}
		c.Lines = []line{c.DB.Rows[0].line, c.DB.Rows[1].line}
		p := c.Status.Progress
		p["posted"], p["planned"], p["awaitingEvidence"] = posted, 2-posted, posted
		if got := judge(f, c.DB, c, false); got != "NO_HANDOFF" {
			t.Fatalf("%d posts: %q", posted, got)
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
