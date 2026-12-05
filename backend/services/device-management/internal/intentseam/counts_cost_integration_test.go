// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package intentseam_test

import (
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/intent"
)

const countDenseSelector = `!("excluded" in attr)`

type countCostShape struct {
	name, document string
	bodyBytes      int
	distinct       int
}

var countCostShapes = []countCostShape{
	{"shared", `'{"dim":1}'`, 9, 1},
	{"unique-1k", `'{"dim":1,"pad":"' || rpad(d.id::text, 1006, md5(d.id::text)) || '"}'`, 1024, intent.MaxCompatibleDevicesPerIntent},
	{"unique-64k", `'{"dim":1,"pad":"' || rpad(d.id::text, 65518, md5(d.id::text)) || '"}'`, 0, 0},
}

// TestCostReportedCounts reuses the seam's migrated PostgreSQL fixture and report writer.
// Nightly runs seed and measure on opposite sides of a PostgreSQL restart. With the single
// phase run the first observation is recorded as first-use because seeding warms the database.
func TestCostReportedCounts(t *testing.T) {
	phase := os.Getenv("DC_IT_INTENT_COUNTS_COST")
	if phase == "" {
		t.Skip("set DC_IT_INTENT_COUNTS_COST to seed, measure, or both")
	}
	if phase != "seed" && phase != "measure" && phase != "both" {
		t.Fatalf("unknown cost phase %q", phase)
	}
	api := newSeamApi(t)
	foreign := countCostFleet(t, api, "foreign")
	if phase != "measure" {
		seedCountCostFleet(foreign, intent.MaxDevicesPerIntent, `'{"dim":2}'`, false)
		for _, shape := range countCostShapes {
			seedCountCostFleet(countCostFleet(t, api, shape.name), intent.MaxCompatibleDevicesPerIntent, shape.document, shape.name == "shared")
		}
		for _, table := range []string{"devices", "entity_attributes", "device_configuration_states", "device_configuration_revisions"} {
			foreign.must(api.RDB.Database.Exec("ANALYZE "+table).Error, "analyze "+table)
		}
		if phase == "seed" {
			return
		}
	}

	report := newCostReport(t)
	bound := intent.MaxCompatibleDevicesPerIntent
	slowerThan := time.Duration(0)
	for _, shape := range countCostShapes {
		t.Run(shape.name, func(t *testing.T) {
			f := countCostFleet(t, api, shape.name)
			spec := countSpec("all", 1, bound)
			for run := range 4 {
				label := "warm"
				if run == 0 {
					label = "first-use"
					if phase == "measure" {
						label = "post-restart"
					}
				}
				start := time.Now()
				out, err := api.ConfigurationKeyStateCounts(f.ctx, spec, 1, bound)
				elapsed := time.Since(start)
				f.must(err, "observe "+shape.name)
				checkCountCostSnapshot(t, out, bound, shape)
				report.record(t, fmt.Sprintf("counts/%s/%s-%d", shape.name, label, run), map[string]any{
					"ms": ms(elapsed), "members": out.Snapshot.Group.MemberCount,
					"bodyBytes": out.Snapshot.Work.BodyBytes, "parses": out.Snapshot.Work.Parses,
					"bodyReads": out.Snapshot.Work.BodyReads, "snapshotAgeMs": ms(time.Since(out.Snapshot.ObservedAt)),
				}, nil)
				budget := intentseam.CountTimeout
				switch {
				case shape.name == "shared" && run == 0:
					budget = 10 * time.Second
				case shape.name == "shared":
					budget = 2 * time.Second
				case shape.name == "unique-1k" && run > 0:
					budget = 5 * time.Second
					slowerThan = max(slowerThan, elapsed)
				case shape.name == "unique-64k" && run > 0 && slowerThan > 0:
					budget = slowerThan * 5 / 4
				}
				if elapsed > budget {
					t.Errorf("%s %s: %s exceeds %s", shape.name, label, elapsed, budget)
				}
			}
			recordCountPlan(t, f, report, shape.name+"/dense", countDenseSelector, bound)
		})
	}

	foreignAnswer, err := api.ConfigurationKeyStateCounts(foreign.ctx, countSpec("all", 1, intent.MaxDevicesPerIntent), 1, intent.MaxDevicesPerIntent)
	foreign.must(err, "observe second tenant")
	if foreignAnswer.Snapshot == nil || foreignAnswer.Snapshot.Group.MemberCount != intent.MaxDevicesPerIntent ||
		foreignAnswer.Snapshot.Group.Reported != (intentseam.ReportedCounts{Pending: intent.MaxDevicesPerIntent}) {
		t.Fatalf("second tenant's evidence changed: %+v", foreignAnswer.Snapshot)
	}
	f := countCostFleet(t, api, "shared")
	runCountCostConcurrency(t, f, foreign, report)
	recordCountPlan(t, f, report, "shared/sparse", `attr["count-shard"] == "0"`, intent.MaxDevicesPerIntent)
}

func checkCountCostSnapshot(t *testing.T, out *intentseam.CountAnswer, members int, shape countCostShape) {
	t.Helper()
	if out == nil || out.Rejected || out.Snapshot == nil {
		t.Fatalf("unavailable count: %+v", out)
	}
	want := intentseam.ReportedCounts{Confirmed: int64(members)}
	if shape.distinct == 0 {
		want = intentseam.ReportedCounts{Unverified: int64(members)}
	}
	shot := out.Snapshot
	if shot.Group.MemberCount != int64(members) || shot.Group.DesiredRecord.Total() != int64(members) || shot.Group.Reported != want ||
		shot.Work.BodyReads != shape.distinct || shot.Work.Parses != shape.distinct || shot.Work.BodyBytes != int64(shape.distinct*shape.bodyBytes) {
		t.Fatalf("shape %s: snapshot=%+v, want %d members, %+v, %d documents of %d bytes", shape.name, shot, members, want, shape.distinct, shape.bodyBytes)
	}
}

func countCostFleet(t *testing.T, api *model.Api, shape string) *fleet {
	tenant := "count-cost-" + shape
	return &fleet{t: t, api: api, tenant: tenant, ctx: fixtureCtx(tenant)}
}

func seedCountCostFleet(f *fleet, n int, document string, shards bool) {
	f.must(seedCostTenant(f.api, f.ctx, f.tenant, n, costScale{sparse: 10}, false), "seed device membership")
	f.exec(`INSERT INTO device_configuration_revisions (created_at, tenant_id, device_id, revision, digest, document)
SELECT now(), tenant_id, id, 1, 'sha256:' || encode(sha256(convert_to(doc, 'UTF8')), 'hex'), doc
FROM (SELECT d.tenant_id, d.id, `+document+` AS doc FROM devices d WHERE d.tenant_id = ?) d`, f.tenant)
	f.exec(`INSERT INTO device_configuration_states (created_at, updated_at, tenant_id, device_id, reported_revision, reported_digest, reported_status, reported_at)
SELECT now(), now(), tenant_id, device_id, revision, digest, 'APPLIED', now()
FROM device_configuration_revisions WHERE tenant_id = ?`, f.tenant)
	f.group("all", countDenseSelector)
	if !shards {
		return
	}
	f.exec(`INSERT INTO entity_attributes (created_at, updated_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
SELECT now(), now(), d.tenant_id, 'device', d.id, 'SHARED', 'count-shard', 'STRING', (substr(d.token, 5)::int % 10)::text, now()
FROM devices d WHERE d.tenant_id = ?`, f.tenant)
	for shard := range 10 {
		f.group(fmt.Sprintf("part-%d", shard), fmt.Sprintf(`attr["count-shard"] == "%d"`, shard))
	}
}

func recordCountPlan(t *testing.T, f *fleet, report *costReport, name, selector string, bound int) {
	t.Helper()
	q, args, err := intentseam.CountSQL(f.tenant, "dim", selector, bound)
	f.must(err, "build count metadata query")
	plan := explain(t, f.api.RDB.Database, f.ctx, q, args, "4")
	report.record(t, "counts/plan/"+name, map[string]any{
		"ms": plan.ExecutionMs, "rowsExamined": plan.RowsExamined, "buffers": plan.Buffers,
		"tempWritten": plan.TempWritten, "reviewRowsExamined": plan.RowsExamined > 4*intent.MaxCompatibleDevicesPerIntent,
	}, plan.Plan)

	var ids []int64
	err = f.api.RDB.Database.Raw(`SELECT id FROM device_configuration_revisions WHERE tenant_id = ? ORDER BY id LIMIT 512`, f.tenant).Scan(&ids).Error
	f.must(err, "sample evidence IDs")
	sizeSQL, bodySQL := intentseam.CountEvidenceSQL()
	queries := map[string]string{"size": sizeSQL}
	if name != "unique-64k/dense" {
		queries["body"] = bodySQL
	}
	if name == "shared/dense" || name == "shared/sparse" {
		ids = ids[:1]
	}
	for step, query := range queries {
		p := explain(t, f.api.RDB.Database, f.ctx, query, []any{f.tenant, ids}, "4")
		report.record(t, "counts/plan/"+name+"/"+step, map[string]any{
			"ms": p.ExecutionMs, "rowsExamined": p.RowsExamined, "buffers": p.Buffers, "tempWritten": p.TempWritten,
		}, p.Plan)
	}
}

func runCountCostConcurrency(t *testing.T, f, foreign *fleet, report *costReport) {
	t.Helper()
	var held, peak atomic.Int32
	intentseam.SetHeldHook(f.api.IntentSeam, func(op string) {
		if op != intentseam.OpCounts {
			return
		}
		inUse := held.Add(1)
		for old := peak.Load(); old < inUse && !peak.CompareAndSwap(old, inUse); old = peak.Load() {
		}
	})
	intentseam.SetReleaseHook(f.api.IntentSeam, func(op string) {
		if op == intentseam.OpCounts {
			held.Add(-1)
		}
	})
	defer intentseam.SetHeldHook(f.api.IntentSeam, nil)
	defer intentseam.SetReleaseHook(f.api.IntentSeam, nil)

	var revision model.DeviceConfigurationRevision
	foreign.must(foreign.api.RDB.Database.Raw(`SELECT rev.revision, rev.digest FROM device_configuration_revisions rev
JOIN devices d ON d.tenant_id = ? AND d.id = rev.device_id WHERE rev.tenant_id = ? AND d.token = 'dev-1'`,
		foreign.tenant, foreign.tenant).Scan(&revision).Error, "load report fixture")
	probe := func() (time.Duration, time.Duration) {
		const samples = 200
		read, ingest := make([]time.Duration, 0, samples), make([]time.Duration, 0, samples)
		for i := range samples {
			start := time.Now()
			var token string
			err := foreign.api.RDB.Database.Raw(`SELECT token FROM devices WHERE tenant_id = ? AND deleted_at IS NULL AND token = 'dev-1'`, foreign.tenant).Row().Scan(&token)
			foreign.must(err, "foreground read")
			read = append(read, time.Since(start))
			status := model.ConfigurationApplied
			if i%2 == 0 {
				status = model.ConfigurationRejected
			}
			start = time.Now()
			foreign.reportForCounts(token, &revision, status)
			ingest = append(ingest, time.Since(start))
			time.Sleep(10 * time.Millisecond)
		}
		slices.Sort(read)
		slices.Sort(ingest)
		return read[samples*99/100-1], ingest[samples*99/100-1]
	}
	before, ingestBefore := probe()
	stop := make(chan struct{})
	var workers sync.WaitGroup
	var evaluations atomic.Int64
	for slot := range intentseam.MaxDigestStatements {
		workers.Go(func() {
			bound := intent.MaxDevicesPerIntent
			for shard := slot; ; shard = (shard + intentseam.MaxDigestStatements) % 10 {
				select {
				case <-stop:
					return
				default:
				}
				spec := countSpec(fmt.Sprintf("part-%d", shard), 1, bound)
				out, err := f.api.ConfigurationKeyStateCounts(f.ctx, spec, 1, bound)
				if err != nil || out == nil || out.Snapshot == nil || out.Snapshot.Group.MemberCount != int64(bound) ||
					out.Snapshot.Group.Reported != (intentseam.ReportedCounts{Confirmed: int64(bound)}) {
					t.Errorf("concurrent target %d: %+v, %v", shard, out, err)
					return
				}
				evaluations.Add(1)
			}
		})
	}
	during, ingestDuring := func() (time.Duration, time.Duration) {
		defer func() {
			close(stop)
			workers.Wait()
		}()
		return probe()
	}()
	report.record(t, "counts/concurrency", map[string]any{
		"foregroundBaselineP99Ms": ms(before), "foregroundLoadedP99Ms": ms(during),
		"reportBaselineP99Ms": ms(ingestBefore), "reportLoadedP99Ms": ms(ingestDuring),
		"peakHeavySlots": peak.Load(), "observations": evaluations.Load(),
	}, nil)
	if peak.Load() != intentseam.MaxDigestStatements || evaluations.Load() < 10 || during > before*6/5 {
		t.Errorf("loaded foreground p99 %s (baseline %s), peak slots %d, observations %d", during, before, peak.Load(), evaluations.Load())
	}
}
