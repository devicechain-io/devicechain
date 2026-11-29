// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"testing"
	"time"
)

// During a rolling upgrade from a release that does not stamp a same-instant raise one
// microsecond past the fall, a pod of that release can publish Raised@T and die before its next
// checkpoint. The checkpoint it left holds the fall (the falling-edge memo is written by that
// release too), so the pod that takes over replays the rising reading and, being current,
// stamps the raise T+1us. The two raises differ in their dedup identity (the instant is part of
// it), so the downstream does not collapse them: the alarm ends active, but a rule's
// send-command or connector action can fire a second time, once.
//
// A graceful stop checkpoints the raise as well, and acks it, so nothing is replayed: the next
// message the current pod sees has a NEW sequence. That checkpoint holds the old release's latch
// at T over its fall at T, which the alarm fold ignores (a resolve wins an equal-time raise), so
// the alarm is cleared. The current engine recovers that latch on restore (latch_recovery.go): it
// emits the raise again at T+1us, which the fold applies, and the next match is absorbed by it.
//
// The previous release's engine is the current one with noSameInstantBump set; a real v1.9
// engine was run against the same sequence when this was written and gave the same stamps.
func TestRollingUpgradeReplayOfSameInstantRaiseReEmitsOnce(t *testing.T) {
	rules := []Rule{{ID: "r", Kind: Threshold}}
	old := legacyEngine(NewEngine(rules, time.Minute))
	feedEvent(old, 1, "r", "d", 2, 90, true)
	if fall := feedEvent(old, 2, "r", "d", 2, 70, false); len(fall) != 1 || fall[0].Edge != EdgeResolved {
		t.Fatalf("want a resolve: %+v", fall)
	}
	checkpoint, err := old.Snapshot() // the last checkpoint before the old pod dies
	if err != nil {
		t.Fatal(err)
	}
	published := feedEvent(old, 3, "r", "d", 2, 95, true)
	if len(published) != 1 || !published[0].At.Equal(at(2)) {
		t.Fatalf("the old pod publishes Raised@T: %+v", published)
	}

	replay := func(data []byte) []Detection {
		e, err := Restore(rules, time.Minute, data)
		if err != nil {
			t.Fatalf("the current engine must start on the old pod's checkpoint: %v", err)
		}
		return feedEvent(e, 3, "r", "d", 2, 95, true)
	}

	// Every edge the old pod published, in order: Raised@T, Resolved@T, Raised@T.
	var oldEdges []Detection
	{
		e := legacyEngine(NewEngine(rules, time.Minute))
		oldEdges = append(oldEdges, feedEvent(e, 1, "r", "d", 2, 90, true)...)
		oldEdges = append(oldEdges, feedEvent(e, 2, "r", "d", 2, 70, false)...)
		oldEdges = append(oldEdges, feedEvent(e, 3, "r", "d", 2, 95, true)...)
	}
	if foldEdges(oldEdges) {
		t.Fatalf("setup: the old pod's own edges must fold to a cleared alarm: %s", edges(oldEdges))
	}

	// Ungraceful death: the replay is stamped T+1us, which is not the identity already published.
	got := replay(checkpoint)
	if len(got) != 1 || got[0].Edge != EdgeRaised || !got[0].At.Equal(at(2).Add(time.Microsecond)) {
		t.Fatalf("want Raised@T+1us re-emitted: %+v", got)
	}
	if got[0].At.Equal(published[0].At) {
		t.Fatal("the re-emission must differ from the published raise, or the downstream collapses it")
	}
	if all := append(append([]Detection(nil), oldEdges...), got...); !foldEdges(all) {
		t.Fatalf("the re-emitted raise must leave the alarm active: %s", edges(all))
	}

	// Graceful stop: sequence 3 was checkpointed and acked, so the current pod's next message is
	// sequence 4, a match at the same instant.
	final, err := old.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	e, err := Restore(rules, time.Minute, final)
	if err != nil {
		t.Fatalf("the current engine must start on the old pod's checkpoint: %v", err)
	}
	if e.LastSeq() != 3 {
		t.Fatalf("setup: the graceful checkpoint must hold sequence 3, holds %d", e.LastSeq())
	}
	recovered := e.Drain()
	if len(recovered) != 1 || recovered[0].Edge != EdgeRaised || !recovered[0].At.Equal(at(2).Add(time.Microsecond)) {
		t.Fatalf("the restore must re-emit the raise past the fall the old latch could not supersede: %+v", recovered)
	}
	if all := append(append([]Detection(nil), oldEdges...), recovered...); !foldEdges(all) {
		t.Fatalf("the alarm must be active after the restore: %s", edges(all))
	}
	if next := feedEvent(e, 4, "r", "d", 2, 96, true); len(next) != 0 {
		t.Fatalf("the series is raised now, so the next match (sequence 4) is absorbed: %+v", next)
	}
}
