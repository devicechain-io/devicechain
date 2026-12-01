// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"reflect"
	"strings"
	"testing"
	"time"

	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
)

// floorFeed drives raises and clears into a test processor's engine with one running sequence and
// one clock that only moves forward, so nothing it feeds is late.
type floorFeed struct {
	rp    *ResolvedEventsProcessor
	seq   uint64
	clock time.Time
}

func newFloorFeed(t *testing.T, liveKeyBudget int, ruleIDs ...string) *floorFeed {
	t.Helper()
	rp := newTestProcessor(newTestStore(t), nil, 1)
	rp.engine = detectcore.NewEngine(rp.registry.Cores(), 0)
	rp.cfg.MaxLiveKeysPerTenant = liveKeyBudget
	for _, id := range ruleIDs {
		tenant, ok := runtime.RuleTenant(id)
		if !ok {
			t.Fatalf("setup: %q has no tenant prefix", id)
		}
		rp.applyRuleUpdate(ruleUpdate{upserts: []runtime.ScopedRule{scopedCoreThreshold(tenant, "p@1", id)}})
	}
	return &floorFeed{rp: rp, clock: testBase}
}

func (f *floorFeed) event(rule, dev string, match bool) {
	f.seq++
	f.clock = f.clock.Add(time.Second)
	f.rp.engine.ProcessEvent(detectcore.Event{Seq: f.seq, Key: detectcore.SeriesKey{Rule: rule, Series: dev},
		Time: f.clock, Match: match})
}

// cleared raises and clears rule on each device: one floor each, and no live key once expire ran.
func (f *floorFeed) cleared(rule string, devs ...string) {
	for _, dev := range devs {
		f.event(rule, dev, true)
		f.event(rule, dev, false)
	}
}

// raised leaves rule raised on each device: one live key each, and no floor.
func (f *floorFeed) raised(rule string, devs ...string) {
	for _, dev := range devs {
		f.event(rule, dev, true)
	}
}

// expire moves the frontier an hour on, past every fall's bounded memo. The floors stay.
func (f *floorFeed) expire() {
	f.rp.engine.Drain()
	f.clock = f.clock.Add(time.Hour)
	f.rp.engine.Advance(f.clock)
	f.rp.engine.Drain()
}

// A tenant whose alarms have all cleared, long ago, holds no live key and one floor per device
// that cleared. The live-key count still reads it as holding nothing (that count's meaning is
// unchanged), and the keyed-state count reports it against the same ceiling.
func TestStateBudgetCountsAClearedOnlyTenantsFloors(t *testing.T) {
	f := newFloorFeed(t, 2, "acme/p@1/r1")
	f.cleared("acme/p@1/r1", "d1", "d2", "d3")
	f.expire()

	s := f.rp.computeStateBudget()
	if s.totalLiveKeys != 0 || s.tenantsOverKeys != 0 {
		t.Fatalf("setup: the cleared tenant must hold no live key, or this is not the cleared-only case: %+v", s)
	}
	if s.totalFallFloors != 3 {
		t.Fatalf("three cleared devices hold three floors; got %d", s.totalFallFloors)
	}
	if s.tenantsOverKeyedState != 1 {
		t.Fatalf("acme holds 3 floors against a budget of 2 and must be reported; got %+v", s)
	}
}

// The counterweight: floors within the ceiling flag nobody, and an unmeasured ceiling (the
// non-positive default) flags nobody however many are held.
func TestStateBudgetFloorsWithinTheBudgetAreSilent(t *testing.T) {
	for _, budget := range []int{3, 100, 0} {
		f := newFloorFeed(t, budget, "acme/p@1/r1")
		f.cleared("acme/p@1/r1", "d1", "d2", "d3")
		f.expire()
		s := f.rp.computeStateBudget()
		if s.totalFallFloors != 3 {
			t.Fatalf("budget %d: the total is reported whatever the ceiling; got %d", budget, s.totalFallFloors)
		}
		if s.tenantsOverKeyedState != 0 {
			t.Fatalf("budget %d: 3 floors must not be flagged; got %+v", budget, s)
		}
	}
}

// Floors and live keys add up per tenant, and a tenant over on live keys alone is over on keyed
// state too: the keyed-state count is never the smaller of the two.
func TestStateBudgetKeyedStateIsLiveKeysPlusFloors(t *testing.T) {
	f := newFloorFeed(t, 3, "acme/p@1/r1", "beta/p@1/r1")
	f.cleared("acme/p@1/r1", "c1", "c2") // 2 floors
	f.raised("acme/p@1/r1", "r1", "r2")  // 2 live keys: 4 > 3 only together
	f.raised("beta/p@1/r1", "r1", "r2", "r3", "r4")
	f.expire()

	s := f.rp.computeStateBudget()
	if s.totalLiveKeys != 6 || s.totalFallFloors != 2 {
		t.Fatalf("setup: want 6 live keys and 2 floors; got %+v", s)
	}
	if s.tenantsOverKeys != 1 {
		t.Fatalf("only beta (4 live keys) is over the budget of 3 on live keys; got %+v", s)
	}
	if s.tenantsOverKeyedState != 2 {
		t.Fatalf("beta (4 live) and acme (2 live + 2 floors) are both over on keyed state; got %+v", s)
	}
}

// One tenant's floors are charged to that tenant and to no other. The ceiling here is one no
// tenant reaches on its own share, while the instance total and any misattribution (to the wrong
// tenant, or lumped together) exceed it.
func TestStateBudgetFloorsAreChargedToTheirOwnTenant(t *testing.T) {
	f := newFloorFeed(t, 3, "acme/p@1/r1", "acme/p@1/r2", "globex/p@1/r1")
	f.raised("acme/p@1/r1", "r1", "r2")          // acme: 2 live keys
	f.cleared("acme/p@1/r2", "c1")               // acme: 1 floor
	f.cleared("globex/p@1/r1", "c1", "c2", "c3") // globex: 3 floors, no live key
	f.expire()

	byTenant, total := rollUpToTenants(f.rp.engine.FallFloorCounts())
	if want := map[string]int{"acme": 1, "globex": 3}; !reflect.DeepEqual(byTenant, want) || total != 4 {
		t.Fatalf("per-tenant floors: got %v (total %d), want %v (total 4)", byTenant, total, want)
	}
	s := f.rp.computeStateBudget()
	if s.totalFallFloors != 4 {
		t.Fatalf("want 4 floors in the aggregate; got %d", s.totalFallFloors)
	}
	if s.tenantsOverKeyedState != 0 {
		t.Fatalf("acme holds 2+1 and globex 0+3 against a budget of 3: neither is over, and a floor "+
			"charged to the other tenant would put one over; got %+v", s)
	}

	// One more floor for globex puts globex over, and only globex.
	f.cleared("globex/p@1/r1", "c4")
	f.expire()
	if s := f.rp.computeStateBudget(); s.tenantsOverKeyedState != 1 || s.tenantsOverKeys != 0 {
		t.Fatalf("globex now holds 4 floors against 3; acme is unchanged; got %+v", s)
	}
}

// The report survives a restart: a checkpoint taken after the memos expired carries the floors,
// and the restored engine reports the same tenant.
func TestStateBudgetFloorsAreReportedAfterRestore(t *testing.T) {
	f := newFloorFeed(t, 2, "acme/p@1/r1")
	f.cleared("acme/p@1/r1", "d1", "d2", "d3")
	f.expire()
	before := f.rp.computeStateBudget()

	data, err := f.rp.engine.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := detectcore.Restore(f.rp.registry.Cores(), 0, data)
	if err != nil {
		t.Fatal(err)
	}
	f.rp.engine = restored
	after := f.rp.computeStateBudget()
	if after != before || after.tenantsOverKeyedState != 1 || after.totalFallFloors != 3 {
		t.Fatalf("the restored engine must report the same floors\n  before: %+v\n  after:  %+v", before, after)
	}
}

// A descope keeps the floor, so the tenant is still reported. Deleting a device releases its
// floors, and removing the rule releases the rest: the report follows what is actually held.
func TestStateBudgetFloorsFollowDescopeAndDeletion(t *testing.T) {
	f := newFloorFeed(t, 2, "acme/p@1/r1", "globex/p@1/r1")
	f.cleared("acme/p@1/r1", "d1", "d2", "d3", "d4")
	f.cleared("globex/p@1/r1", "d1", "d2", "d3")
	f.expire()
	if s := f.rp.computeStateBudget(); s.tenantsOverKeyedState != 2 || s.totalFallFloors != 7 {
		t.Fatalf("setup: both tenants are over; got %+v", s)
	}

	f.rp.engine.Descope("acme/p@1/r1", "d1", f.clock.Add(time.Hour))
	f.rp.engine.Drain()
	if s := f.rp.computeStateBudget(); s.tenantsOverKeyedState != 2 || s.totalFallFloors != 7 {
		t.Fatalf("a descoped series keeps its floor and stays counted; got %+v", s)
	}

	// Two of acme's devices are deleted: 4 floors become 2, inside the budget. globex's devices
	// of the same name are another tenant's and are untouched.
	acmeOnly := func(ruleID string, _ time.Time, _ bool) bool { return strings.HasPrefix(ruleID, "acme/") }
	f.rp.engine.DropSeries("d1", acmeOnly)
	f.rp.engine.DropSeries("d2", acmeOnly)
	if s := f.rp.computeStateBudget(); s.tenantsOverKeyedState != 1 || s.totalFallFloors != 5 {
		t.Fatalf("acme is back inside the budget and globex is not; got %+v", s)
	}

	f.rp.applyRuleUpdate(ruleUpdate{removals: []string{"globex/p@1/r1"}})
	if s := f.rp.computeStateBudget(); s.tenantsOverKeyedState != 0 || s.totalFallFloors != 2 {
		t.Fatalf("removing globex's rule releases its floors; got %+v", s)
	}
}

// The report is only a report. A tenant over the ceiling on floors keeps every one of them, and
// the engine goes on refusing what the floors exist to refuse: a floor dropped to fit the budget
// would let a match older than the clear latch the rule over an alarm the fold holds cleared, and
// every later breach on that device would then be absorbed.
func TestStateBudgetNeverDropsAFloorToMeetTheBudget(t *testing.T) {
	f := newFloorFeed(t, 1, "acme/p@1/r1")
	f.cleared("acme/p@1/r1", "d1", "d2", "d3") // d1 raised at +1s, cleared at +2s
	f.expire()

	for i := 0; i < 3; i++ {
		if s := f.rp.computeStateBudget(); s.tenantsOverKeyedState != 1 || s.totalFallFloors != 3 {
			t.Fatalf("sample %d: acme stays over, holding all three floors; got %+v", i, s)
		}
	}
	if got := f.rp.engine.FallFloorCounts()["acme/p@1/r1"]; got != 3 {
		t.Fatalf("the over-budget tenant must keep its 3 floors; got %d", got)
	}

	key := detectcore.SeriesKey{Rule: "acme/p@1/r1", Series: "d1"}
	// The old match arrives as a fresh delivery (Received and Stored equal and nonzero). Without a
	// receipt the engine treats it as a possible redelivery and refuses it for sitting behind the
	// frontier, before the floor is consulted; with one, and the fall memo expired, the floor is
	// the only thing that refuses it.
	old := testBase.Add(1500 * time.Millisecond)
	now := f.rp.engine.Watermark()
	f.rp.engine.DrainLateSamples()
	f.rp.engine.ProcessReceived(1000, old, detectcore.Receipt{Received: now, Stored: now},
		[]detectcore.Event{{Seq: 1000, Key: key, Time: old, Match: true}})
	if got := f.rp.engine.Drain(); len(got) != 0 {
		t.Fatalf("a freshly delivered match older than the clear must still be refused; got %v", got)
	}
	if late := f.rp.engine.DrainLateSamples(); late != 1 {
		t.Fatalf("the refused match is counted late once; got %d", late)
	}
	f.rp.engine.ProcessEvent(detectcore.Event{Seq: 1001, Key: key, Time: testBase.Add(2 * time.Hour), Match: true})
	if got := f.rp.engine.Drain(); len(got) != 1 || got[0].Edge != detectcore.EdgeRaised {
		t.Fatalf("the next breach must raise; got %v", got)
	}
}

// With several DETECT groups each group's loop samples its own engine, and the one exported
// gauge is the instance's: a group with nothing to report must not hide another group's tenants,
// whichever of them sampled last.
func TestStateBudgetFloorsAreSummedAcrossGroups(t *testing.T) {
	ms, reg := metricService()
	root := NewDetectMetrics(ms)

	g0 := newFloorFeed(t, 2, "acme/p@1/r1")
	g0.rp.metrics = root.ForGroup(0, 2)
	g0.cleared("acme/p@1/r1", "d1") // one floor, inside the budget
	g0.expire()

	g1 := newFloorFeed(t, 2, "globex/p@1/r1", "initech/p@1/r1")
	g1.rp.metrics = root.ForGroup(1, 2)
	g1.cleared("globex/p@1/r1", "d1", "d2", "d3")
	g1.cleared("initech/p@1/r1", "d1", "d2", "d3", "d4")
	g1.expire()

	g0.rp.recordStateBudget()
	g1.rp.recordStateBudget()
	assertMetric(t, reg, "tenants_over_keyed_state_budget", nil, 2)
	assertMetric(t, reg, "fall_floors", nil, 8)
	assertMetric(t, reg, "tenants_over_live_key_budget", nil, 0)

	g0.rp.recordStateBudget() // group zero samples last, and holds no over-budget tenant
	assertMetric(t, reg, "tenants_over_keyed_state_budget", nil, 2)
	assertMetric(t, reg, "fall_floors", nil, 8)

	// Group zero's tenant goes over too.
	g0.cleared("acme/p@1/r1", "d2", "d3")
	g0.expire()
	g0.rp.recordStateBudget()
	assertMetric(t, reg, "tenants_over_keyed_state_budget", nil, 3)
	assertMetric(t, reg, "fall_floors", nil, 10)
}
