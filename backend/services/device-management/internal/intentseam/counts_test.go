// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intentseam

import (
	"context"
	"errors"
	"fmt"
	"github.com/devicechain-io/dc-microservice/controljournal/controltest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func countsTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	controltest.Tables(t, db)
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	return db
}

func execCountsTest(t *testing.T, db *gorm.DB, q string, args ...any) {
	t.Helper()
	if err := db.Exec(q, args...).Error; err != nil {
		t.Fatal(err)
	}
}

func countsTestSpec() intent.Spec {
	value := "9223372036854775807"
	return intent.Spec{
		Target:  intent.Target{GroupToken: "fleet", GroupVersion: 2},
		Point:   intent.Point{ConfigKey: "limit"},
		Value:   intent.Value{ValueType: "LONG", Value: &value},
		Class:   intent.ClassOptimization,
		Ceiling: intent.Ceiling{MaxDevices: 100},
		Reconcile: intent.Reconcile{
			MinIntervalSeconds: 60, MaxLinesPerReconcile: 1, MaxActuationsPerDevicePerDay: 1, ManualDwellSeconds: 3600,
		},
	}
}

// The ledger records what each live member last claimed, independently of the joins,
// document cache and desired classifier. Its reports include deliberately broken references.
func TestCountEvidenceAgainstLedger(t *testing.T) {
	db := countsTestDB(t)
	execCountsTest(t, db, `CREATE TABLE count_members (id INTEGER, token TEXT, declared_value_type TEXT, profile_token TEXT, present BOOLEAN, value_type TEXT, value_digest TEXT)`)
	execCountsTest(t, db, `CREATE TABLE device_configuration_states (tenant_id TEXT, device_id INTEGER, reported_revision INTEGER, reported_digest TEXT, reported_status TEXT, reported_at DATETIME, last_sync_at DATETIME)`)
	execCountsTest(t, db, `CREATE TABLE device_configuration_revisions (id INTEGER PRIMARY KEY, tenant_id TEXT, device_id INTEGER, revision INTEGER, digest TEXT, document TEXT, profile_version_id INTEGER)`)
	execCountsTest(t, db, `CREATE TABLE device_configuration_reports (device_id INTEGER, revision INTEGER, status TEXT)`)
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	old := now.Add(-73 * time.Hour)
	edge := now.Add(-72 * time.Hour)
	match := `{"limit":9223372036854775807}`
	near := `{"limit":9223372036854775806}`
	mint := `{"limit":1}`
	absent := `{"other":true}`
	invalid := `{"limit":`
	oversize := `{"limit":9223372036854775807,"padding":"` + strings.Repeat("x", 4096) + `"}`
	digest, err := intent.ValueDigest("LONG", "9223372036854775807")
	if err != nil {
		t.Fatal(err)
	}

	type member struct {
		name, profile, doc, status, tenant, revisionTenant string
		desired                                            intent.Code
		bucket                                             reportedBucket
		report, sync                                       *time.Time
		quiet                                              bool
	}
	ledger := []member{
		{name: "set-then-declare", profile: "current", doc: absent, status: "APPLIED", desired: intent.CodeInSync, bucket: reportedPending, report: &old, quiet: true},
		{name: "rollback", profile: "current", doc: near, status: "APPLIED", desired: intent.CodeInSync, bucket: reportedPending, report: &old, sync: &now},
		{name: "newer-mint", profile: "current", doc: match, status: "APPLIED", desired: intent.CodeDrifted, bucket: reportedConfirmed, report: &edge},
		{name: "rejected-other-value", profile: "current", doc: near, status: "REJECTED", desired: intent.CodeDeclaredTypeMismatch, bucket: reportedPending, report: &now},
		{name: "rejected-match", profile: "current", doc: match, status: "REJECTED", desired: intent.CodeDrifted, bucket: reportedRejected, report: &old, quiet: true},
		{name: "received-match", profile: "current", doc: match, status: "RECEIVED", desired: intent.CodeDrifted, bucket: reportedPending, report: &now},
		{name: "sync-only", profile: "current", desired: intent.CodeDrifted, bucket: reportedNever, sync: &old, quiet: true},
		{name: "no-state-or-profile", desired: intent.CodeKeyUndeclared, bucket: reportedNever},
		{name: "missing-revision", profile: "current", status: "APPLIED", desired: intent.CodeDrifted, bucket: reportedUnverified, report: &now},
		{name: "foreign-state", profile: "current", doc: match, status: "APPLIED", tenant: "b", desired: intent.CodeDrifted, bucket: reportedNever, report: &old},
		{name: "foreign-revision", profile: "current", doc: match, status: "APPLIED", revisionTenant: "b", desired: intent.CodeDrifted, bucket: reportedUnverified, report: &now},
		{name: "malformed-body", profile: "current", doc: invalid, status: "RECEIVED", desired: intent.CodeDrifted, bucket: reportedUnverified, report: &now},
		{name: "oversize-body", profile: "current", doc: oversize, status: "APPLIED", desired: intent.CodeDrifted, bucket: reportedUnverified, report: &now},
		{name: "wrong-stored-digest", profile: "current", doc: match, status: "APPLIED", desired: intent.CodeDrifted, bucket: reportedUnverified, report: &now},
		{name: "wrong-report-digest", profile: "current", doc: match, status: "APPLIED", desired: intent.CodeDrifted, bucket: reportedUnverified, report: &now},
	}
	for i, m := range ledger {
		id := i + 1
		var decl, profile any
		if m.profile != "" {
			profile = m.profile
			decl = "LONG"
		}
		if m.desired == intent.CodeDeclaredTypeMismatch {
			decl = "STRING"
		}
		present := m.desired == intent.CodeInSync
		var valueType, valueDigest string
		if present {
			valueType, valueDigest = "LONG", digest
		}
		execCountsTest(t, db, `INSERT INTO count_members VALUES (?,?,?,?,?,?,?)`, id, m.name, decl, profile, present, valueType, valueDigest)
		bodyDigest := documentDigest(m.doc)
		reportDigest := bodyDigest
		if m.name == "wrong-stored-digest" {
			bodyDigest, reportDigest = documentDigest(mint), documentDigest(mint)
		}
		if m.name == "wrong-report-digest" {
			reportDigest = documentDigest(mint)
		}
		if m.doc != "" {
			tenant := m.revisionTenant
			if tenant == "" {
				tenant = "a"
			}
			execCountsTest(t, db, `INSERT INTO device_configuration_revisions (id, tenant_id, device_id, revision, digest, document) VALUES (?,?,?,?,?,?)`, id, tenant, id, 1, bodyDigest, m.doc)
		}
		if m.name == "newer-mint" {
			execCountsTest(t, db, `INSERT INTO device_configuration_revisions (id, tenant_id, device_id, revision, digest, document) VALUES (?,?,?,?,?,?)`, 1000, "a", id, 2, documentDigest(mint), mint)
			execCountsTest(t, db, `INSERT INTO device_configuration_reports VALUES (?,?,?), (?,?,?)`, id, 1, "APPLIED", id, 1, "REJECTED")
		}
		if m.status != "" {
			tenant := m.tenant
			if tenant == "" {
				tenant = "a"
			}
			execCountsTest(t, db, `INSERT INTO device_configuration_states VALUES (?,?,?,?,?,?,?)`, tenant, id, 1, reportDigest, m.status, m.report, m.sync)
		} else if m.sync != nil {
			execCountsTest(t, db, `INSERT INTO device_configuration_states (tenant_id, device_id, last_sync_at) VALUES (?,?,?)`, "a", id, m.sync)
		}
	}
	// Deleted and nonmember devices have evidence but do not appear in the membership projection.
	execCountsTest(t, db, `INSERT INTO device_configuration_states VALUES (?,?,?,?,?,?,?)`, "a", 100, 1, documentDigest(match), "APPLIED", now, nil)

	execCountsTest(t, db, `UPDATE device_configuration_revisions SET profile_version_id = 99`)
	q := `WITH r AS (SELECT *, false AS broken FROM count_members) ` + countEvidenceJoins
	var rows []countRow
	if err := db.Raw(q, "a", "a").Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(ledger) {
		t.Fatalf("joined %d rows for %d live members", len(rows), len(ledger))
	}
	spec := countsTestSpec()
	evidence, work, err := readCountEvidence(db, "a", spec.Point.ConfigKey, []byte("9223372036854775807"), rows, countDocumentBytes, countBodyBudget)
	if err != nil {
		t.Fatal(err)
	}
	if work.BodyReads != 5 || work.Parses != 4 {
		t.Errorf("body work = %+v, want five distinct bounded reads and four parses", work)
	}
	results := make(map[string]countRow)
	for _, row := range rows {
		results[row.Token] = row
	}
	for _, m := range ledger {
		t.Run(m.name, func(t *testing.T) {
			row, ok := results[m.name]
			if !ok {
				t.Fatal("member missing from observation")
			}
			desired, got, quiet, err := classifyCountRow(spec, row, evidence, now)
			if err != nil {
				t.Fatal(err)
			}
			if desired != m.desired || got != m.bucket || quiet != m.quiet || row.ProfileToken != m.profile {
				t.Fatalf("got (%s, %v, %v, %q), want (%s, %v, %v, %q)", desired, got, quiet, row.ProfileToken, m.desired, m.bucket, m.quiet, m.profile)
			}
		})
	}

	snapshot, err := tallyCountRows(t.Context(), spec, rows, evidence, now, 1)
	if err != nil {
		t.Fatal(err)
	}
	wantReported := ReportedCounts{NeverReported: 3, Confirmed: 1, Rejected: 1, Pending: 4, Unverified: 6}
	if got := snapshot.Group.Reported; got != wantReported {
		t.Errorf("group reported counts = %+v, want %+v", got, wantReported)
	}
	wantReported.NeverReported-- // The member with no state or profile is only in the group.
	if got := snapshot.Profiles["current"].Reported; got != wantReported {
		t.Errorf("current profile reported counts = %+v, want %+v", got, wantReported)
	}
}

func TestCountComparisonUsesCanonicalRawObject(t *testing.T) {
	for _, tc := range []struct {
		doc, want        string
		checked, matches bool
	}{
		{`{"limit":"\u0000😀"}`, `"\u0000😀"`, true, true},
		{`{"limit":1e+21}`, `1e+21`, true, true},
		{`{"limit":9223372036854775807}`, `9223372036854775807`, true, true},
		{`{"limit":9223372036854775806}`, `9223372036854775807`, true, false},
		{`{"other":true}`, "", true, true},
		{`{"limit":null}`, "", true, false},
		{`null`, "", false, false},
		{`[]`, "", false, false},
		{`{"limit":1}{}`, "", false, false},
	} {
		t.Run(fmt.Sprintf("%s/%s", tc.doc, tc.want), func(t *testing.T) {
			var want []byte
			if tc.want != "" {
				want = []byte(tc.want)
			}
			got := checkCountDocument(tc.doc, "limit", want)
			if got.checked != tc.checked || got.matches != tc.matches {
				t.Fatalf("comparison = %+v, want checked=%v matches=%v", got, tc.checked, tc.matches)
			}
		})
	}
}

func TestCountEvidenceWorkBudgetPrefersSharedDocuments(t *testing.T) {
	db := countsTestDB(t)
	execCountsTest(t, db, `CREATE TABLE device_configuration_revisions (id INTEGER PRIMARY KEY, tenant_id TEXT, digest TEXT, document TEXT)`)
	shared, unique := `{"limit":1}`, `{"limit":2}`
	rows := []countRow{
		{EvidenceID: 1, EvidenceDigest: documentDigest(unique)},
		{EvidenceID: 9, EvidenceDigest: documentDigest(shared)},
		{EvidenceID: 8, EvidenceDigest: documentDigest(shared)},
	}
	for _, row := range rows {
		body := shared
		if row.EvidenceID == 1 {
			body = unique
		}
		execCountsTest(t, db, `INSERT INTO device_configuration_revisions VALUES (?,?,?,?)`, row.EvidenceID, "a", row.EvidenceDigest, body)
	}
	evidence, work, err := readCountEvidence(db, "a", "limit", []byte("1"), rows, countDocumentBytes, len(shared))
	if err != nil {
		t.Fatal(err)
	}
	if !evidence[documentDigest(shared)].matches || evidence[documentDigest(unique)].checked ||
		work.BodyBytes != int64(len(shared)) || work.BodyReads != 1 || work.Parses != 1 {
		t.Fatalf("bounded evidence=%+v, work=%+v", evidence, work)
	}
}

func TestCountBusyAndTimeoutHaveNoSnapshot(t *testing.T) {
	assertUnavailable := func(t *testing.T, out *CountAnswer, err error, code string) {
		t.Helper()
		var seam *Error
		if out != nil || !errors.As(err, &seam) || seam.Code != code {
			t.Fatalf("snapshot=%+v error=%v, want no snapshot and %s", out, err, code)
		}
	}
	t.Run("busy", func(t *testing.T) {
		s := New()
		s.busyWait = time.Millisecond
		for range MaxDigestStatements {
			release, err := s.acquire(context.Background(), OpDigest)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
		}
		out, err := s.runCounts(context.Background(), countsTestDB(t), func(*gorm.DB) (*CountAnswer, error) {
			t.Fatal("count ran while all heavy slots were held")
			return nil, nil
		})
		assertUnavailable(t, out, err, CodeSeamBusy)
	})
	t.Run("timeout", func(t *testing.T) {
		s := New()
		s.timeouts[OpCounts] = time.Millisecond
		out, err := s.runCounts(context.Background(), countsTestDB(t), func(tx *gorm.DB) (*CountAnswer, error) {
			<-tx.Statement.Context.Done()
			return &CountAnswer{Snapshot: &CountSnapshot{}}, tx.Statement.Context.Err()
		})
		assertUnavailable(t, out, err, CodeSeamTimeout)
	})
}

func TestCountProfileCapPreservesExhaustiveGroup(t *testing.T) {
	spec := countsTestSpec()
	rows := []countRow{
		{Row: intent.Row{DeviceID: 1, Token: "a"}, ProfileToken: "one"},
		{Row: intent.Row{DeviceID: 2, Token: "b"}, ProfileToken: "two"},
		{Row: intent.Row{DeviceID: 3, Token: "c"}},
	}
	want := CohortCounts{MemberCount: 3, DesiredRecord: intent.Counts{KeyUndeclared: 3}, Reported: ReportedCounts{NeverReported: 3}}
	out, err := tallyCountRows(context.Background(), spec, rows, nil, time.Now(), 1)
	if err != nil || out.Group != want || !out.ProfileUnavailable || out.Profiles != nil {
		t.Fatalf("cap result = %+v, error = %v", out, err)
	}
	out, err = tallyCountRows(context.Background(), spec, rows, nil, time.Now(), 2)
	if err != nil || out.Group != want || out.ProfileUnavailable || len(out.Profiles) != 2 ||
		out.Profiles["one"].MemberCount != 1 || out.Profiles["two"].MemberCount != 1 {
		t.Fatalf("two-profile result = %+v, error = %v", out, err)
	}
}

func TestCountEvidenceDoesNotEnterPlanObservation(t *testing.T) {
	frozen := &frozenTarget{frag: "TRUE"}
	digest, _ := digestSQL("a", "limit", frozen, 10, false)
	page, _ := pageSQL("a", "limit", frozen, 0, 10)
	count, _ := countSQL("a", "limit", frozen, 10)
	for _, table := range []string{"device_configuration_states", "device_configuration_revisions"} {
		if !strings.Contains(count, table) || strings.Contains(digest, table) || strings.Contains(page, table) {
			t.Fatalf("report evidence %s must only enter the count projection", table)
		}
	}
}
