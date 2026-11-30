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
// send-command or connector action can fire a second time, once. A graceful stop checkpoints
// the raise as well, so the replay finds it latched and emits nothing.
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

	// Ungraceful death: the replay is stamped T+1us, which is not the identity already published.
	got := replay(checkpoint)
	if len(got) != 1 || got[0].Edge != EdgeRaised || !got[0].At.Equal(at(2).Add(time.Microsecond)) {
		t.Fatalf("want Raised@T+1us re-emitted: %+v", got)
	}
	if got[0].At.Equal(published[0].At) {
		t.Fatal("the re-emission must differ from the published raise, or the downstream collapses it")
	}

	// Graceful stop: the checkpoint holds the raise, so the replay emits nothing.
	final, err := old.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if got := replay(final); len(got) != 0 {
		t.Fatalf("a checkpoint taken after the raise must absorb the replay: %+v", got)
	}
}
