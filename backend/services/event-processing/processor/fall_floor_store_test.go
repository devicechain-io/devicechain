// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-event-processing/model"
)

const (
	acmeRule   = "acme/p@1/r1"
	globexRule = "globex/p@1/r1"
)

// floorRig is a checkpoint row with a floor-aware leader on it, and the database handle a pod of
// another release would write the same row through.
type floorRig struct {
	t     *testing.T
	db    *gorm.DB
	store *model.SnapshotStore
	feed  *floorFeed
}

// newFloorRig leaves acme holding three floors and globex two, every memo expired, and the lot
// checkpointed by a pod of this release.
func newFloorRig(t *testing.T) *floorRig {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := rdb.RegisterTenantScoping(db); err != nil {
		t.Fatalf("register tenant scoping: %v", err)
	}
	if err := db.AutoMigrate(&model.DetectSnapshot{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	store := model.NewSnapshotStore(&rdb.RdbManager{Database: db})
	rp := newTestProcessor(store, nil, 1)
	rp.engine = detectcore.NewEngine(rp.registry.Cores(), 0)
	for _, id := range []string{acmeRule, globexRule} {
		tenant, _ := runtime.RuleTenant(id)
		rp.applyRuleUpdate(ruleUpdate{upserts: []runtime.ScopedRule{scopedCoreThreshold(tenant, "p@1", id)}})
	}
	r := &floorRig{t: t, db: db, store: store, feed: &floorFeed{rp: rp, clock: testBase}}
	r.feed.cleared(acmeRule, "d1", "d2", "d3")
	r.feed.cleared(globexRule, "d1", "d2")
	r.feed.expire()
	r.commit(rp)
	return r
}

var rigFloors = map[string]int{acmeRule: 3, globexRule: 2}

// commit checkpoints rp, which must succeed.
func (r *floorRig) commit(rp *ResolvedEventsProcessor) {
	r.t.Helper()
	rp.dirty = true
	if !rp.forceCheckpoint(context.Background()) {
		r.t.Fatal("setup: the checkpoint did not commit")
	}
}

func (r *floorRig) row() *model.DetectSnapshot {
	r.t.Helper()
	snap, ok, err := r.store.Load(context.Background(), "singleton")
	if err != nil || !ok {
		r.t.Fatalf("load the checkpoint row: ok=%v err=%v", ok, err)
	}
	return snap
}

// recordCounts is the stored record's floors, per rule.
func (r *floorRig) recordCounts() map[string]int {
	r.t.Helper()
	floors, err := detectcore.DecodeFallFloors(r.row().FallFloors)
	if err != nil {
		r.t.Fatal(err)
	}
	out := map[string]int{}
	for _, f := range floors {
		out[f.Rule]++
	}
	return out
}

// withoutLastFall is a payload as a v1.10.0 pod writes it back: every section but lastFall.
func withoutLastFall(t *testing.T, payload []byte) []byte {
	t.Helper()
	var sections map[string]json.RawMessage
	if err := json.Unmarshal(payload, &sections); err != nil {
		t.Fatal(err)
	}
	if _, ok := sections["lastFall"]; !ok {
		t.Fatal("setup: the checkpoint carries no lastFall section to lose")
	}
	delete(sections, "lastFall")
	out, err := json.Marshal(sections)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// v1100Writes commits payload the way a v1.10.0 pod's Save does: the statement that release
// issues, which names three columns and not the floors' one. The position is left where it was
// (a checkpoint at an equal sequence and watermark is an ordinary one).
func (r *floorRig) v1100Writes(payload []byte) {
	r.t.Helper()
	row := r.row()
	res := r.db.Model(&model.DetectSnapshot{}).Where("partition_id = ?", "singleton").
		Updates(map[string]interface{}{
			"stream_seq": row.StreamSeq,
			"watermark":  row.Watermark,
			"payload":    payload,
		})
	if res.Error != nil || res.RowsAffected != 1 {
		r.t.Fatalf("setup: the v1.10.0 write: rows=%d err=%v", res.RowsAffected, res.Error)
	}
}

// successor is the pod of this release that leads next: the same rules, nothing in memory.
func (r *floorRig) successor(ruleIDs ...string) *ResolvedEventsProcessor {
	r.t.Helper()
	rp := newTestProcessor(r.store, nil, 1)
	for _, id := range ruleIDs {
		tenant, _ := runtime.RuleTenant(id)
		if !rp.registry.Upsert(scopedCoreThreshold(tenant, "p@1", id)) {
			r.t.Fatalf("setup: the registry refused %s", id)
		}
	}
	return rp
}

func (r *floorRig) restored(rp *ResolvedEventsProcessor) *ResolvedEventsProcessor {
	r.t.Helper()
	if err := rp.restore(context.Background()); err != nil {
		r.t.Fatalf("restore: %v", err)
	}
	return rp
}

func wantFloorCounts(t *testing.T, got, want map[string]int, when string) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: fall floors per rule\n  got:  %v\n  want: %v", when, got, want)
	}
}

// Every checkpoint writes the floors to their own column as well, and the column holds exactly
// what the engine held when the payload was taken.
func TestCheckpointStoresTheFallFloorsBesideThePayload(t *testing.T) {
	r := newFloorRig(t)
	floors, err := detectcore.DecodeFallFloors(r.row().FallFloors)
	if err != nil {
		t.Fatal(err)
	}
	if want := r.feed.rp.engine.FallFloors(); len(want) != 5 || !reflect.DeepEqual(floors, want) {
		t.Fatalf("the stored record is not the engine's floors\n  got:  %v\n  want: %v", floors, want)
	}

	// And it follows the engine: a later clear is in the next checkpoint's record.
	r.feed.cleared(acmeRule, "d4")
	r.commit(r.feed.rp)
	wantFloorCounts(t, r.recordCounts(), map[string]int{acmeRule: 4, globexRule: 2}, "after another clear")
}

// The handoff the column exists for. A v1.10.0 pod takes the lead back, restores the checkpoint
// without its floors and writes the next one without them. The pod of this release that leads
// after it still restores every floor, refuses what they exist to refuse, and its first
// checkpoint puts them back in the payload.
func TestRestoreKeepsTheFallFloorsAcrossAV1100Leader(t *testing.T) {
	r := newFloorRig(t)
	rewritten := withoutLastFall(t, r.row().Payload)
	r.v1100Writes(rewritten)

	// The control: the payload alone restores none, so what the successor holds below came from
	// the column.
	if bare, err := detectcore.Restore(nil, 0, rewritten); err != nil {
		t.Fatal(err)
	} else if got := bare.FallFloorCounts(); len(got) != 0 {
		t.Fatalf("control: the v1.10.0 payload restores floors by itself: %v", got)
	}

	rp := r.restored(r.successor(acmeRule, globexRule))
	wantFloorCounts(t, rp.engine.FallFloorCounts(), rigFloors, "after a v1.10.0 pod held the lead")
	if !rp.dirty {
		t.Fatal("the restored engine holds floors the payload does not: the loop must be dirty so the next checkpoint writes them back")
	}

	// d1 raised at +1s and cleared at +2s; a fresh match stamped between them is older than the clear.
	key := detectcore.SeriesKey{Rule: acmeRule, Series: "d1"}
	now := rp.engine.Watermark()
	at := testBase.Add(1500 * time.Millisecond)
	rp.engine.ProcessReceived(1000, at, detectcore.Receipt{Received: now, Stored: now},
		[]detectcore.Event{{Seq: 1000, Key: key, Time: at, Match: true}})
	if got := rp.engine.Drain(); len(got) != 0 {
		t.Fatalf("a match older than the clear must be refused after the handoff, got %v", got)
	}
	// And the refusal is the floor's, not an engine that does not know the rule: the next breach raises.
	later := now.Add(time.Hour)
	rp.engine.ProcessEvent(detectcore.Event{Seq: 1001, Key: key, Time: later, Match: true})
	if got := rp.engine.Drain(); len(got) != 1 || got[0].Edge != detectcore.EdgeRaised {
		t.Fatalf("the next breach must raise after the handoff, got %v", got)
	}

	r.commit(rp)
	if after, err := detectcore.Restore(nil, 0, r.row().Payload); err != nil {
		t.Fatal(err)
	} else {
		wantFloorCounts(t, after.FallFloorCounts(), rigFloors, "the payload of the successor's first checkpoint")
	}
	wantFloorCounts(t, r.recordCounts(), rigFloors, "the record after the successor's first checkpoint")
}

// A row that no pod of this release has written has no record. It restores from its payload,
// floors and all, and nothing is marked for rewriting.
func TestRestoreWithoutAStoredRecordUsesTheCheckpoint(t *testing.T) {
	r := newFloorRig(t)
	if err := r.db.Model(&model.DetectSnapshot{}).Where("partition_id = ?", "singleton").
		Update("fall_floors", nil).Error; err != nil {
		t.Fatal(err)
	}
	if got := r.row().FallFloors; got != nil {
		t.Fatalf("setup: the record must be absent, got %q", got)
	}
	rp := r.restored(r.successor(acmeRule, globexRule))
	wantFloorCounts(t, rp.engine.FallFloorCounts(), rigFloors, "from the payload alone")
	if rp.dirty {
		t.Fatal("nothing was adopted, nothing should be dirtied")
	}

	// The other old-data shape: the v1.10.0 payload and no record. Nothing to restore from, and
	// that is an empty engine, not an error.
	r.v1100Writes(withoutLastFall(t, r.row().Payload))
	rp = r.restored(r.successor(acmeRule, globexRule))
	wantFloorCounts(t, rp.engine.FallFloorCounts(), nil, "with neither section nor record")
}

// A healthy row (the record and the payload written together) restores without adopting
// anything, and without asking the rule projection about any floor.
func TestRestoreOfAnUnbrokenCheckpointAdoptsNothing(t *testing.T) {
	r := newFloorRig(t)
	rp := r.successor(acmeRule, globexRule)
	rp.RuleStore = newTestRuleStore(t) // empty: it would refuse every floor if it were asked
	r.restored(rp)
	wantFloorCounts(t, rp.engine.FallFloorCounts(), rigFloors, "an unbroken checkpoint")
	if rp.dirty {
		t.Fatal("the payload already held every stored floor: nothing should be dirtied")
	}
}

// Removing a tenant, a rule or a device clears the record with the payload, in the checkpoint
// that makes the removal durable.
func TestDeletionClearsTheStoredFallFloorsWithThePayload(t *testing.T) {
	names := func(r *floorRig, what string) bool {
		row := r.row()
		return strings.Contains(string(row.Payload), what) || strings.Contains(string(row.FallFloors), what)
	}

	t.Run("tenant", func(t *testing.T) {
		r := newFloorRig(t)
		if res := r.feed.rp.applyTenantPurge("globex"); res.err != nil || res.evicted == 0 {
			t.Fatalf("the eviction: %+v", res)
		}
		if names(r, "globex/") {
			t.Fatalf("the committed row still names the evicted tenant: payload %s, record %s", r.row().Payload, r.row().FallFloors)
		}
		wantFloorCounts(t, r.recordCounts(), map[string]int{acmeRule: 3}, "the other tenant keeps its floors")
	})

	t.Run("rule", func(t *testing.T) {
		r := newFloorRig(t)
		r.feed.rp.applyRuleUpdate(ruleUpdate{removals: []string{globexRule}})
		if !r.feed.rp.dirty {
			t.Fatal("setup: removing a rule dirties the loop")
		}
		r.commit(r.feed.rp)
		if names(r, globexRule) {
			t.Fatal("the committed row still names the removed rule")
		}
		wantFloorCounts(t, r.recordCounts(), map[string]int{acmeRule: 3}, "the other rule keeps its floors")
	})

	t.Run("device", func(t *testing.T) {
		r := newFloorRig(t)
		acmeOnly := func(ruleID string, _ time.Time, _ bool) bool { return strings.HasPrefix(ruleID, "acme/") }
		if r.feed.rp.engine.DropSeries("d1", acmeOnly) == 0 {
			t.Fatal("setup: the device held a floor to drop")
		}
		r.commit(r.feed.rp)
		wantFloorCounts(t, r.recordCounts(), map[string]int{acmeRule: 2, globexRule: 2}, "after the device was deleted")
		floors, _ := detectcore.DecodeFallFloors(r.row().FallFloors)
		for _, f := range floors {
			if f.Rule == acmeRule && f.Series == "d1" {
				t.Fatal("the record still holds the deleted device's floor")
			}
		}
	})

	t.Run("reset", func(t *testing.T) {
		r := newFloorRig(t)
		row := r.row()
		if err := r.store.Reset(context.Background(), "singleton", row.StreamSeq, row.Watermark); err != nil {
			t.Fatal(err)
		}
		var n int64
		if err := r.db.Model(&model.DetectSnapshot{}).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("a reset checkpoint leaves no row, and so no record: rows=%d err=%v", n, err)
		}
	})
}

// A pod that does not write the record cannot clear it. A tenant purged while a v1.10.0 pod led is
// gone from the payload and from the rule projection, and still in the record. The successor must
// not hand those floors back to the engine, and its first checkpoint must clear them from the row.
func TestRestoreRefusesStoredFloorsOfARuleThatNoLongerExists(t *testing.T) {
	r := newFloorRig(t)
	// The v1.10.0 pod evicts globex and checkpoints: no floors at all, and nothing of globex.
	payload := withoutLastFall(t, r.row().Payload)
	if strings.Contains(string(payload), "globex/") {
		t.Fatal("setup: with its floors gone the payload must hold nothing of globex")
	}
	r.v1100Writes(payload)
	if !strings.Contains(string(r.row().FallFloors), "globex/") {
		t.Fatal("setup: the record must still hold the purged tenant's floors, or there is nothing to refuse")
	}

	rules := newTestRuleStore(t)
	if err := rules.Upsert(context.Background(), []model.DetectRule{{
		RuleId: acmeRule, Tenant: "acme", ProfileVersionToken: "p@1", RuleToken: "r1", Definition: "{}",
	}}); err != nil {
		t.Fatal(err)
	}
	rp := r.successor(acmeRule)
	rp.RuleStore = rules
	r.restored(rp)
	wantFloorCounts(t, rp.engine.FallFloorCounts(), map[string]int{acmeRule: 3}, "with globex purged under the v1.10.0 pod")
	if !rp.dirty {
		t.Fatal("the record holds floors that were refused: the loop must be dirty so the next checkpoint clears them")
	}
	r.commit(rp)
	if row := r.row(); strings.Contains(string(row.FallFloors), "globex/") || strings.Contains(string(row.Payload), "globex/") {
		t.Fatalf("the successor's first checkpoint must clear the purged tenant from the row: payload %s, record %s", row.Payload, row.FallFloors)
	}

	// The counterweight: with the rule still in the projection, the same record is adopted whole.
	r2 := newFloorRig(t)
	r2.v1100Writes(payload)
	if err := rules.Upsert(context.Background(), []model.DetectRule{{
		RuleId: globexRule, Tenant: "globex", ProfileVersionToken: "p@1", RuleToken: "r1", Definition: "{}",
	}}); err != nil {
		t.Fatal(err)
	}
	rp2 := r2.successor(acmeRule, globexRule)
	rp2.RuleStore = rules
	r2.restored(rp2)
	wantFloorCounts(t, rp2.engine.FallFloorCounts(), rigFloors, "with both rules still published")
}

// A device deleted while a v1.10.0 pod led: its rule still exists, so its floor is adopted, and the
// reconcile that follows restore in every term build drops it with the rest of the device's state.
func TestAdoptedFloorsOfADeletedDeviceAreSweptByTheStateReconcile(t *testing.T) {
	r := newFloorRig(t)
	r.v1100Writes(withoutLastFall(t, r.row().Payload))
	rp := r.restored(r.successor(acmeRule, globexRule))
	rp.RosterStore = newProcRosterStore(t)
	if err := rp.RosterStore.Delete(context.Background(), "acme", "d1", testBase.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := rp.reconcileDetectionState(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantFloorCounts(t, rp.engine.FallFloorCounts(), map[string]int{acmeRule: 2, globexRule: 2}, "after the reconcile")
	r.commit(rp)
	wantFloorCounts(t, r.recordCounts(), map[string]int{acmeRule: 2, globexRule: 2}, "the record after the reconcile's checkpoint")
}

// A record in a later release's format is not a reason to refuse the term: the pod restores what
// the payload carries and says so. A damaged record of this format is, like a damaged payload.
func TestRestoreIgnoresARecordItCannotReadAndRefusesADamagedOne(t *testing.T) {
	r := newFloorRig(t)
	set := func(record string) {
		t.Helper()
		if err := r.db.Model(&model.DetectSnapshot{}).Where("partition_id = ?", "singleton").
			Update("fall_floors", []byte(record)).Error; err != nil {
			t.Fatal(err)
		}
	}
	set(`{"v":2,"series":{}}`)
	rp := r.restored(r.successor(acmeRule, globexRule))
	wantFloorCounts(t, rp.engine.FallFloorCounts(), rigFloors, "beside a record in a later format")

	set(`{"v":1,"floors":[`)
	if err := r.successor(acmeRule, globexRule).restore(context.Background()); err == nil {
		t.Fatal("a damaged record must fail the restore, as a damaged payload does")
	}
}
