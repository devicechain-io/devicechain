// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// captureAlarmPublisher records emitted alarm state-change events for assertion.
type captureAlarmPublisher struct{ events []*AlarmStateChangeEvent }

func (c *captureAlarmPublisher) PublishAlarmEvent(_ context.Context, e *AlarmStateChangeEvent) {
	c.events = append(c.events, e)
}

func newContributorTestApi(t *testing.T) (*Api, *captureAlarmPublisher) {
	t.Helper()
	return newContributorTestApiForTenant(t, "acme")
}

func newContributorTestApiForTenant(t *testing.T, tenant string) (*Api, *captureAlarmPublisher) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	controlTables(t, db)
	if err := rdb.RegisterTenantScoping(db); err != nil {
		t.Fatalf("register tenant scoping: %v", err)
	}
	api := NewApi(&rdb.RdbManager{Database: db})
	return api, attachAlarmFixture(t, api, tenant)
}

func attachAlarmFixture(t *testing.T, api *Api, tenant string) *captureAlarmPublisher {
	t.Helper()
	db := api.RDB.Database.WithContext(core.WithSystemContext(t.Context()))
	if err := db.AutoMigrate(&Device{}, &DeviceESIM{}, &DeviceType{}, &Alarm{}, &EntityRelationship{}, &PendingOwnershipFact{}, &PendingEntityDeletion{}, &PendingAlarmEvent{}, &EntityRelationshipType{}, &EntityGroup{}, &EntityGroupMembership{}, &AlarmSuppressionWindow{}, &AlarmCycleSuppression{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	seedBoiler(t, api, tenant)
	cap := &captureAlarmPublisher{}
	api.AlarmPublisher = cap
	return cap
}

const dev = uint(42)

func raiseEdge(t *testing.T, api *Api, ctx context.Context, key, rule, sev string, sec int) {
	t.Helper()
	v := 1.0
	if err := api.ApplyAlarmContributorEdge(ctx, dev, key, "temperature", rule, AlarmEdgeRaised, sev, &v, tsec(sec), new(bool)); err != nil {
		t.Fatalf("raise %s@%d: %v", rule, sec, err)
	}
}

func resolveEdge(t *testing.T, api *Api, ctx context.Context, key, rule string, sec int) {
	t.Helper()
	if err := api.ApplyAlarmContributorEdge(ctx, dev, key, "temperature", rule, AlarmEdgeResolved, "", nil, tsec(sec), new(bool)); err != nil {
		t.Fatalf("resolve %s@%d: %v", rule, sec, err)
	}
}

func tsec(sec int) time.Time { return time.Unix(int64(sec), 0).UTC() }

func loadAlarm(t *testing.T, api *Api, ctx context.Context, key string) *Alarm {
	t.Helper()
	a, err := api.alarmByOriginatorKey(ctx, string(entity.TypeDevice), dev, key)
	if err != nil {
		t.Fatalf("load alarm: %v", err)
	}
	return a
}

// TestIntegratorRaiseClearLifecycle proves the core ADR-057 lifecycle end-to-end through the DB: a
// rule's raise creates an ACTIVE alarm (one RAISED event); the same rule's resolve clears it (one
// CLEARED event). No alarm exists before, and after the clear the row is CLEARED.
func TestIntegratorRaiseClearLifecycle(t *testing.T) {
	api, cap := newContributorTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	raiseEdge(t, api, ctx, "over-temp", "r1", "MAJOR", 10)
	a := loadAlarm(t, api, ctx, "over-temp")
	if a == nil || a.State != string(AlarmStateActive) || a.Severity != "MAJOR" {
		t.Fatalf("raise must create an ACTIVE MAJOR alarm; got %+v", a)
	}
	if len(cap.events) != 1 || cap.events[0].EventType != AlarmEventRaised {
		t.Fatalf("one RAISED event expected; got %+v", cap.events)
	}

	resolveEdge(t, api, ctx, "over-temp", "r1", 20)
	a = loadAlarm(t, api, ctx, "over-temp")
	if a.State != string(AlarmStateCleared) || !a.ClearedTime.Valid {
		t.Fatalf("resolve must clear the alarm; got %+v", a)
	}
	if len(cap.events) != 2 || cap.events[1].EventType != AlarmEventCleared {
		t.Fatalf("a CLEARED event expected; got %+v", cap.events)
	}
}

// TestIntegratorMultiTierEscalation proves the emergent tiered "over-temp" UX from two rules sharing an
// alarm key: MAJOR raises, CRITICAL escalates in place (one ESCALATED event), CRITICAL resolves
// de-escalates back to MAJOR (DEESCALATED), MAJOR resolves clears (CLEARED) — one alarm throughout.
func TestIntegratorMultiTierEscalation(t *testing.T) {
	api, cap := newContributorTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	raiseEdge(t, api, ctx, "over-temp", "major", "MAJOR", 10)
	raiseEdge(t, api, ctx, "over-temp", "crit", "CRITICAL", 11)
	if a := loadAlarm(t, api, ctx, "over-temp"); a.Severity != "CRITICAL" || a.State != string(AlarmStateActive) {
		t.Fatalf("a CRITICAL contributor must escalate the alarm; got %+v", a)
	}
	resolveEdge(t, api, ctx, "over-temp", "crit", 12)
	if a := loadAlarm(t, api, ctx, "over-temp"); a.Severity != "MAJOR" || a.State != string(AlarmStateActive) {
		t.Fatalf("with CRITICAL gone, the alarm de-escalates to MAJOR and stays active; got %+v", a)
	}
	resolveEdge(t, api, ctx, "over-temp", "major", 13)
	if a := loadAlarm(t, api, ctx, "over-temp"); a.State != string(AlarmStateCleared) {
		t.Fatalf("both rules resolved → cleared; got %+v", a)
	}
	// Exactly one alarm row exists for the key (escalation in place, not a second row).
	var count int64
	api.RDB.DB(ctx).Model(&Alarm{}).Where("alarm_key = ?", "over-temp").Count(&count)
	if count != 1 {
		t.Fatalf("escalation must reuse ONE alarm row; got %d rows", count)
	}
	types := eventTypes(cap.events)
	want := []AlarmEventType{AlarmEventRaised, AlarmEventEscalated, AlarmEventDeescalated, AlarmEventCleared}
	if !sameEvents(types, want) {
		t.Fatalf("event sequence wrong: got %v want %v", types, want)
	}
}

// TestIntegratorReactivationResetsAck proves a cleared alarm reactivates in place on a new raise,
// resetting the acknowledgment (a fresh cycle has not been seen), and emits RAISED.
func TestIntegratorReactivationResetsAck(t *testing.T) {
	api, cap := newContributorTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	raiseEdge(t, api, ctx, "k", "r1", "MAJOR", 10)
	resolveEdge(t, api, ctx, "k", "r1", 20)
	// Operator acknowledges the cleared alarm.
	a := loadAlarm(t, api, ctx, "k")
	api.RDB.DB(ctx).Model(a).Update("acknowledged", true)

	raiseEdge(t, api, ctx, "k", "r1", "MAJOR", 30)
	a = loadAlarm(t, api, ctx, "k")
	if a.State != string(AlarmStateActive) || a.Acknowledged {
		t.Fatalf("reactivation must go ACTIVE and reset ack; got %+v", a)
	}
	if !a.RaisedTime.Equal(tsec(30)) {
		t.Fatalf("reactivation must stamp the new raised time; got %v", a.RaisedTime)
	}
	if last := cap.events[len(cap.events)-1]; last.EventType != AlarmEventRaised {
		t.Fatalf("reactivation must emit RAISED; got %v", last.EventType)
	}
}

// TestIntegratorIdempotentReRaise proves a duplicate raise (at-least-once redelivery) neither writes
// again nor emits again — the contributor reduction reports no change.
func TestIntegratorIdempotentReRaise(t *testing.T) {
	api, cap := newContributorTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	raiseEdge(t, api, ctx, "k", "r1", "MAJOR", 10)
	raiseEdge(t, api, ctx, "k", "r1", "MAJOR", 10) // exact duplicate
	if len(cap.events) != 1 {
		t.Fatalf("a duplicate raise must not emit a second event; got %v", eventTypes(cap.events))
	}
}

// TestIntegratorStaleResolveIgnored proves an out-of-order resolve OLDER than the raise it would undo
// is ignored — the alarm stays raised, no spurious CLEARED.
func TestIntegratorStaleResolveIgnored(t *testing.T) {
	api, cap := newContributorTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	raiseEdge(t, api, ctx, "k", "r1", "MAJOR", 10)
	resolveEdge(t, api, ctx, "k", "r1", 5) // stale (older than the raise)
	if a := loadAlarm(t, api, ctx, "k"); a.State != string(AlarmStateActive) {
		t.Fatalf("a stale resolve must not clear the alarm; got %+v", a)
	}
	if len(cap.events) != 1 {
		t.Fatalf("a stale resolve must emit nothing; got %v", eventTypes(cap.events))
	}
}

// TestIntegratorResolveBeforeRaiseStaysCleared proves the reordering guard: a resolve arriving before
// its (event-time-older) raise creates a CLEARED tombstone row, and the later stale raise is rejected —
// the alarm never wrongly (re)raises. No event is emitted (the alarm never became visibly active).
func TestIntegratorResolveBeforeRaiseStaysCleared(t *testing.T) {
	api, cap := newContributorTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	resolveEdge(t, api, ctx, "k", "r1", 25) // resolve first (redelivery reordering), no prior alarm
	a := loadAlarm(t, api, ctx, "k")
	if a == nil || a.State != string(AlarmStateCleared) {
		t.Fatalf("a lone resolve must persist a CLEARED tombstone row; got %+v", a)
	}
	raiseEdge(t, api, ctx, "k", "r1", "MAJOR", 20) // the older raise arrives late → stale
	if a := loadAlarm(t, api, ctx, "k"); a.State != string(AlarmStateCleared) {
		t.Fatalf("a raise older than the resolve must not reactivate; got %+v", a)
	}
	if len(cap.events) != 0 {
		t.Fatalf("a raise/resolve that never nets active must emit nothing; got %v", eventTypes(cap.events))
	}
}

// TestIntegratorCASConflictRetries proves the optimistic-concurrency guard: an update whose read
// snapshot's contributor_version is stale (a concurrent fold bumped the row in between) LOSES the CAS
// and returns the retryable conflict error rather than clobbering the concurrent write.
func TestIntegratorCASConflictRetries(t *testing.T) {
	api, _ := newContributorTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	raiseEdge(t, api, ctx, "k", "r1", "MAJOR", 10) // creates the row at contributor_version 1
	stale := loadAlarm(t, api, ctx, "k")           // snapshot at version 1
	// A concurrent fold bumps the row to version 2 after our snapshot was read.
	if err := api.RDB.DB(ctx).Model(&Alarm{}).Where("id = ?", stale.ID).Update("contributor_version", 2).Error; err != nil {
		t.Fatalf("simulate concurrent fold: %v", err)
	}
	// Folding another edge onto the STALE snapshot must lose the CAS and signal retry.
	cs := contributorSet{"r1": {Tier: "MAJOR", DecisionTs: tsec(10), Active: true}, "r2": {Tier: "CRITICAL", DecisionTs: tsec(15), Active: true}}
	enc, _ := cs.encode()
	err := api.updateAlarmFromContributors(ctx, stale, "CRITICAL", true, sql.NullFloat64{}, enc, tsec(15), new(bool))
	if !errors.Is(err, errAlarmContributorConflict) {
		t.Fatalf("a stale-version write must return the retryable conflict error; got %v", err)
	}
}

// TestIntegratorResolvePreservesLastValue proves a resolve (which carries no value) does NOT null the
// row's last reading when other contributors remain active — a de-escalation must keep the real value.
func TestIntegratorResolvePreservesLastValue(t *testing.T) {
	api, _ := newContributorTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	// MAJOR (no value), then CRITICAL carrying value 91 → row last_value 91, severity CRITICAL.
	raiseEdge(t, api, ctx, "k", "major", "MAJOR", 10)
	v := 91.0
	if err := api.ApplyAlarmContributorEdge(ctx, dev, "k", "temperature", "crit", AlarmEdgeRaised, "CRITICAL", &v, tsec(11), new(bool)); err != nil {
		t.Fatalf("raise crit: %v", err)
	}
	if a := loadAlarm(t, api, ctx, "k"); !a.LastValue.Valid || a.LastValue.Float64 != 91 {
		t.Fatalf("row must carry the CRITICAL reading 91; got %+v", a.LastValue)
	}
	// CRITICAL resolves (no value) → de-escalate to MAJOR; last_value must STAY 91, not become NULL.
	resolveEdge(t, api, ctx, "k", "crit", 12)
	a := loadAlarm(t, api, ctx, "k")
	if a.Severity != "MAJOR" {
		t.Fatalf("must de-escalate to MAJOR; got %q", a.Severity)
	}
	if !a.LastValue.Valid || a.LastValue.Float64 != 91 {
		t.Fatalf("a value-less resolve must preserve the last reading (91), not NULL it; got %+v", a.LastValue)
	}
}

// TestIntegratorLoneResolveSeverityIndeterminate proves the lone-resolve tombstone CLEARED row carries
// a valid AlarmSeverity (INDETERMINATE) rather than an empty string, so the `severity: String!` API and
// severity filters always see a known tier.
func TestIntegratorLoneResolveSeverityIndeterminate(t *testing.T) {
	api, _ := newContributorTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")

	resolveEdge(t, api, ctx, "k", "r1", 25) // lone resolve → CLEARED tombstone row
	a := loadAlarm(t, api, ctx, "k")
	if a == nil || a.State != string(AlarmStateCleared) || a.Severity != string(AlarmSeverityIndeterminate) {
		t.Fatalf("a lone-resolve CLEARED row must carry INDETERMINATE severity; got %+v", a)
	}
}

func eventTypes(evs []*AlarmStateChangeEvent) []AlarmEventType {
	out := make([]AlarmEventType, len(evs))
	for i, e := range evs {
		out[i] = e.EventType
	}
	return out
}

func sameEvents(a, b []AlarmEventType) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (c *captureAlarmPublisher) PublishAlarmEventDedup(ctx context.Context, e *AlarmStateChangeEvent, _ string) error {
	c.PublishAlarmEvent(ctx, e)
	return nil
}

func cycleRequest(key string, i int) *RaiseAlarmRequest {
	req := &RaiseAlarmRequest{AlarmKey: key, RuleID: "r", Severity: "major", RequiresPosition: new(bool),
		Edge: AlarmEdgeRaised, OccurredTime: tsec(10 + i*10)}
	if i >= 2 {
		req.PreviousClearedTime = tsec(i / 2 * 20)
	}
	if i%2 == 1 {
		req.Edge, req.RaisedTime = AlarmEdgeResolved, tsec(i*10)
	}
	return req
}

// newCycleTestApi is newContributorTestApi with a device older than the tests' 1970 edges.
func newCycleTestApi(t *testing.T) (*Api, *captureAlarmPublisher) {
	t.Helper()
	api, pub := newContributorTestApi(t)
	setDeviceCreated(t, api, 0)
	return api, pub
}

func setDeviceCreated(t *testing.T, api *Api, sec int) {
	t.Helper()
	res := api.RDB.DB(core.WithTenant(t.Context(), "acme")).Model(&Device{}).Where("id = ?", dev).Update("created_at", tsec(sec))
	if res.Error != nil || res.RowsAffected != 1 {
		t.Fatalf("set device creation time: %v, %d rows", res.Error, res.RowsAffected)
	}
}

// A clear left over from a deleted device must not raise an alarm on the device that took its token.
func TestAlarmCycleRaiseOlderThanTheDevice(t *testing.T) {
	api, pub := newContributorTestApi(t)
	ctx := core.WithTenant(t.Context(), "acme")
	setDeviceCreated(t, api, 11)
	if err := api.ApplyRaiseAlarmRequest(ctx, dev, cycleRequest("reused", 1), "MAJOR"); err != nil {
		t.Fatal(err)
	}
	if a := loadAlarm(t, api, ctx, "reused"); a.State != string(AlarmStateCleared) || a.ContributorVersion != 1 || len(pub.events) != 0 {
		t.Fatalf("want one silent cleared row, got %+v, events %v", a, eventTypes(pub.events))
	}
	// A raise at the instant of creation is this device's own.
	setDeviceCreated(t, api, 10)
	if err := api.ApplyRaiseAlarmRequest(ctx, dev, cycleRequest("own", 1), "MAJOR"); err != nil {
		t.Fatal(err)
	}
	if got := eventTypes(pub.events); !slices.Equal(got, []AlarmEventType{AlarmEventRaised, AlarmEventCleared}) {
		t.Fatalf("own raise: events %v", got)
	}
}

// r2 held the alarm across r1's missed clear, so the alarm never cleared: one cycle, and the
// acknowledgement stays.
func TestAlarmCycleSharedKeyStaysOneAlarm(t *testing.T) {
	api, pub := newCycleTestApi(t)
	ctx := core.WithTenant(t.Context(), "acme")
	edge := func(rule, kind, severity string, at, raised, previousClear int) {
		t.Helper()
		req := &RaiseAlarmRequest{AlarmKey: "hot", RuleID: rule, Edge: kind, OccurredTime: tsec(at), RequiresPosition: new(bool)}
		if raised > 0 {
			req.RaisedTime = tsec(raised)
		}
		if previousClear > 0 {
			req.PreviousClearedTime = tsec(previousClear)
		}
		if err := api.ApplyRaiseAlarmRequest(ctx, dev, req, severity); err != nil {
			t.Fatal(err)
		}
	}
	edge("r1", AlarmEdgeRaised, "MAJOR", 10, 0, 0)
	edge("r2", AlarmEdgeRaised, "CRITICAL", 12, 0, 0)
	if err := api.RDB.DB(ctx).Model(loadAlarm(t, api, ctx, "hot")).Update("acknowledged", true).Error; err != nil {
		t.Fatal(err)
	}
	edge("r2", AlarmEdgeResolved, "CRITICAL", 25, 12, 0)
	edge("r1", AlarmEdgeRaised, "MAJOR", 22, 0, 20)
	edge("r1", AlarmEdgeResolved, "MAJOR", 20, 10, 0)
	want := []AlarmEventType{AlarmEventRaised, AlarmEventEscalated, AlarmEventDeescalated}
	if got := eventTypes(pub.events); !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	if a := loadAlarm(t, api, ctx, "hot"); a.State != string(AlarmStateActive) || !a.Acknowledged || !a.RaisedTime.Equal(tsec(10)) {
		t.Fatalf("one acknowledged alarm expected, got %+v", a)
	}
}

// A previous clear at the raise's own instant is impossible, and must not turn the raise into a clear.
func TestAlarmCyclePreviousClearAtTheRaise(t *testing.T) {
	api, pub := newCycleTestApi(t)
	ctx := core.WithTenant(t.Context(), "acme")
	raiseEdge(t, api, ctx, "tie", "r", "MAJOR", 10)
	req := cycleRequest("tie", 2)
	req.PreviousClearedTime = req.OccurredTime
	if err := api.ApplyRaiseAlarmRequest(ctx, dev, req, "MAJOR"); err != nil {
		t.Fatal(err)
	}
	if a := loadAlarm(t, api, ctx, "tie"); a.State != string(AlarmStateActive) || len(pub.events) != 1 {
		t.Fatalf("the raise became a clear: %+v, events %v", a, eventTypes(pub.events))
	}
}

// Delay each edge to each later slot, duplicating every delivery.
func TestAlarmCycleOneLate(t *testing.T) {
	api, pub := newCycleTestApi(t)
	ctx := core.WithTenant(t.Context(), "acme")
	for late := range 6 {
		for dest := late; dest < 6; dest++ {
			key := fmt.Sprintf("late-%d-to-%d", late, dest)
			order := []int{0, 1, 2, 3, 4, 5}
			copy(order[late:dest], order[late+1:])
			order[dest] = late
			pub.events = nil
			for _, i := range order {
				req := cycleRequest(key, i)
				for range 2 {
					if err := api.ApplyRaiseAlarmRequest(ctx, dev, req, "MAJOR"); err != nil {
						t.Fatal(err)
					}
				}
				row := loadAlarm(t, api, ctx, key)
				if err := api.RDB.DB(ctx).Model(row).Update("acknowledged", true).Error; err != nil {
					t.Fatal(err)
				}
			}
			if row := loadAlarm(t, api, ctx, key); row.ContributorVersion != 6 {
				t.Fatalf("%s: duplicate write or missed edge, version %d", key, row.ContributorVersion)
			}
			if len(pub.events) != 6 {
				t.Fatalf("%s: got %v", key, eventTypes(pub.events))
			}
			for i, ev := range pub.events {
				want := AlarmEventRaised
				if i%2 == 1 {
					want = AlarmEventCleared
				}
				if ev.EventType != want || !ev.OccurredTime.Equal(tsec(10+i*10)) ||
					!ev.RaisedTime.Equal(tsec(10+i/2*20)) || (i%2 == 0 && ev.Acknowledged) {
					t.Fatalf("%s transition %d: %+v", key, i, ev)
				}
			}
		}
	}
}

func TestAlarmCyclePermutations(t *testing.T) {
	api, _ := newCycleTestApi(t)
	ctx := core.WithTenant(t.Context(), "acme")
	order := []int{0, 1, 2, 3, 4, 5}
	var visit func(int)
	visit = func(start int) {
		if start < len(order) {
			for i := start; i < len(order); i++ {
				order[start], order[i] = order[i], order[start]
				visit(start + 1)
				order[start], order[i] = order[i], order[start]
			}
			return
		}
		key := fmt.Sprint(order)
		for _, i := range order {
			if err := api.ApplyRaiseAlarmRequest(ctx, dev, cycleRequest(key, i), "MAJOR"); err != nil {
				t.Fatal(err)
			}
		}
		a := loadAlarm(t, api, ctx, key)
		if a.State != string(AlarmStateCleared) || !a.ClearedTime.Time.Equal(tsec(60)) || !a.RaisedTime.Equal(tsec(50)) {
			t.Fatalf("%s: %+v", key, a)
		}
	}
	visit(0)
}

func TestAlarmCyclePredecessors(t *testing.T) {
	api, pub := newCycleTestApi(t)
	ctx := core.WithTenant(t.Context(), "acme")
	apply := func(r *RaiseAlarmRequest, severity string, want ...AlarmEventType) {
		t.Helper()
		pub.events = nil
		if err := api.ApplyRaiseAlarmRequest(ctx, dev, r, severity); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(eventTypes(pub.events), want) {
			t.Fatalf("%s: events %v, want %v", r.AlarmKey, eventTypes(pub.events), want)
		}
	}
	apply(cycleRequest("first", 1), "MAJOR", AlarmEventRaised, AlarmEventCleared)
	apply(cycleRequest("first", 1), "MAJOR")
	if a := loadAlarm(t, api, ctx, "first"); a.ContributorVersion != 2 {
		t.Fatalf("resolve redelivery repeated a write: %+v", a)
	}
	apply(cycleRequest("first", 0), "MAJOR")
	apply(cycleRequest("missing", 2), "MAJOR", AlarmEventRaised)
	if a := loadAlarm(t, api, ctx, "missing"); a.ContributorVersion != 1 {
		t.Fatal("previous clear created a tombstone")
	}
	zero := cycleRequest("equal", 0)
	zero.OccurredTime = tsec(20)
	apply(zero, "MAJOR", AlarmEventRaised)
	apply(cycleRequest("equal", 2), "MAJOR", AlarmEventCleared, AlarmEventRaised)

	apply(cycleRequest("manual", 0), "MAJOR", AlarmEventRaised)
	if _, err := api.ClearAlarm(ctx, loadAlarm(t, api, ctx, "manual").Token); err != nil {
		t.Fatal(err)
	}
	apply(cycleRequest("manual", 1), "MAJOR")
	raiseEdge(t, api, ctx, "shared", "other", "CRITICAL", 5)
	apply(cycleRequest("shared", 0), "MAJOR")
	apply(cycleRequest("shared", 2), "MAJOR")
	apply(cycleRequest("shared", 3), "MAJOR")
	if a := loadAlarm(t, api, ctx, "shared"); a.State != string(AlarmStateActive) || a.Severity != "CRITICAL" {
		t.Fatalf("other contributor lost: %+v", a)
	}

	apply(cycleRequest("inactive", 0), "MAJOR", AlarmEventRaised)
	apply(cycleRequest("inactive", 1), "MAJOR", AlarmEventCleared)
	apply(cycleRequest("inactive", 3), "MAJOR", AlarmEventRaised, AlarmEventCleared)
	apply(cycleRequest("invalid", 1), "UNKNOWN")
	future := cycleRequest("future", 1)
	future.RaisedTime = tsec(21)
	apply(future, "MAJOR")
	apply(cycleRequest("bad-clear", 0), "MAJOR", AlarmEventRaised)
	bad := cycleRequest("bad-clear", 3)
	bad.PreviousClearedTime = tsec(31)
	apply(bad, "MAJOR", AlarmEventCleared)
}

func TestAlarmEdgeRollingJSON(t *testing.T) {
	old := []byte(`{"edge":"resolved","ruleId":"r","occurredTime":"2026-01-01T00:00:00Z"}`)
	req, err := UnmarshalRaiseAlarmRequest(old)
	if err != nil || !req.RaisedTime.IsZero() || !req.PreviousClearedTime.IsZero() {
		t.Fatalf("old producer: %+v %v", req, err)
	}
	raw, err := MarshalRaiseAlarmRequest(req)
	if err != nil || strings.Contains(string(raw), "raisedTime") || strings.Contains(string(raw), "previousClearedTime") {
		t.Fatalf("zero stamps: %s %v", raw, err)
	}
	req.RaisedTime, req.PreviousClearedTime = tsec(30), tsec(20)
	raw, err = MarshalRaiseAlarmRequest(req)
	var legacy struct {
		Edge         string
		RuleID       string
		OccurredTime time.Time
	}
	if err != nil || json.Unmarshal(raw, &legacy) != nil || legacy.Edge != AlarmEdgeResolved ||
		legacy.RuleID != "r" || !legacy.OccurredTime.Equal(req.OccurredTime) {
		t.Fatalf("old consumer: %+v %v", legacy, err)
	}
}
