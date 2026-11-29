// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package installtui

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// staleFrameKeys are the keys the frames before an approval invite (the choices, the
// escrow form, the review's own actions), less Esc and q, which leave the review without
// approving anything: what a person looking at an earlier frame presses. Enter on Back
// leaves the review too; the tests then return to it by the way a person would.
var staleFrameKeys = []string{"tab", "shift+tab", "enter", "up", "down", "space"}

// staleStream is a fixed stream of n such keys, led by the double Enter of habit.
func staleStream(n int) []string {
	r := rand.New(rand.NewPCG(3215, 1))
	out := []string{"tab", "enter", "enter", "tab", "enter", "enter"}
	for len(out) < n {
		out = append(out, staleFrameKeys[r.IntN(len(staleFrameKeys))])
	}
	return out
}

// windowsClock is an input clock as a Windows console has it: nothing reads the terminal
// for the screens, so each key is stamped only as its screen handles it. It is the case
// where only time protects a settle gate.
func windowsClock() (*inputClock, *time.Duration) {
	at := time.Hour
	return &inputClock{readerStamps: false, now: func() time.Duration { return at }}, &at
}

// 🔴 A KEY PRESSED FOR AN EARLIER FRAME NEVER APPROVES THE INSTALL, however late it is
// handled. The terminal may still show the previous frame when the review (or its
// question) is already up, and on a Windows console the settle gate cannot stamp reads,
// so every key below is handled on an ARMED screen, after a full quiet period: the
// timing gate admits each one (asserted), and the approval must still not happen,
// because the keys those frames invite never answer the question Approve asks.
//
// The control is the same harness answering y: it approves at once, so the stream was
// reaching an armed, approvable question, and was refused by its keys alone. With the
// confirm step removed (Approve proceeding at once) this test fails on the stream's
// second key (Tab, Enter).
func TestAStaleFrameKeyNeverApprovesTheInstall(t *testing.T) {
	clock, at := windowsClock()
	p, _ := reviewPrerun()
	p.rv.clock = clock
	toReview(t, p) // settles at once: the settle period is 0 here
	withSettle(t, 500*time.Millisecond)

	arm := func() {
		t.Helper()
		if p.screen == screenChoices { // a stale Enter on Back left the review: come back
			focusOn(t, p, chContinue)
			p.update(keyOf("enter"))
		}
		*at += time.Second // a full quiet period since the last key and the visit
		if !p.rv.armed {
			deliver(p, p.rv.ask())
		}
		if !p.rv.armed || p.screen != screenReview {
			t.Fatalf("not armed on the review (screen %v)", p.screen)
		}
	}
	asked := 0
	for i, k := range staleStream(300) {
		arm()
		if p.rv.confirming {
			asked++
		} else if k == "enter" && p.rv.focus == reviewExit {
			continue // Exit ends the program, approving nothing: its own tests cover it
		}
		if _, out := p.update(keyOf(k)); out != stay || p.approval != nil {
			t.Fatalf("stale key %d (%s) on an armed screen (confirming %v) gave %v, approval %v",
				i, k, p.rv.confirming, out, p.approval)
		}
	}
	t.Logf("%d stale keys reached the armed question", asked)
	if asked == 0 {
		t.Fatal("the stream never reached the question: this test proves nothing")
	}

	// A y buffered with the Enter that asked the question, before it was drawn: dropped.
	for !p.rv.confirming {
		arm()
		p.rv.focus = reviewApprove
		p.update(keyOf("enter"))
	}
	if _, out := p.update(keyOf("y")); out != stay || p.approval != nil {
		t.Fatalf("a y typed with the Enter that asked the question gave %v", out)
	}

	// The control: the question answered as it invites, on the same harness.
	arm()
	if _, out := p.update(keyOf("y")); out != proceed || p.approval == nil {
		t.Fatalf("y to the settled question gave %v: the stream above proves nothing", out)
	}
}

// The normal approval path: Tab to Approve, Enter asks the question, and y, once it has
// settled, installs. n, Esc and Enter each return to the review, focused on Back and
// settling again, with nothing approved.
func TestApproveAsksAndYInstalls(t *testing.T) {
	for _, no := range []string{"n", "N", "esc", "enter"} {
		p, _ := reviewPrerun()
		toReview(t, p)
		press(p, "tab", "enter")
		if !p.rv.confirming || p.approval != nil || !p.rv.armed {
			t.Fatalf("Approve: confirming %v, approval %v, armed %v", p.rv.confirming, p.approval, p.rv.armed)
		}
		if !strings.Contains(screenText(p), reviewConfirmTitle) {
			t.Fatalf("the question is not on screen:\n%s", screenText(p))
		}
		if out := press(p, no); out != stay || p.rv.confirming || p.screen != screenReview ||
			p.rv.focus != reviewBack || p.approval != nil {
			t.Fatalf("%s to the question: %v, confirming %v, screen %v, focus %d", no, out, p.rv.confirming,
				p.screen, p.rv.focus)
		}
		press(p, "tab", "enter")
		if out := press(p, "Y"); out != proceed || p.approval == nil {
			t.Fatalf("Y to the question gave %v", out)
		}
	}
}

// 🔴 A KEY PRESSED FOR AN EARLIER FRAME NEVER CREATES THE INSTANCE (setup's approval 2,
// and dcctl bootstrap --ui=tui): the same stream on the instance review, every key
// handled armed after a full quiet period on a Windows console's clock, then the y control.
func TestAStaleFrameKeyNeverApprovesTheInstance(t *testing.T) {
	keys := newFakeKeys()
	keys.clock.readerStamps = false
	d := instDriverOn(t, keys)
	arm := func() {
		t.Helper()
		if d.stage() == instChoices { // a stale Enter on Back left the review: come back
			d.toReviewFromEscrow()
		}
		keys.advance(time.Second)
		d.release()
		if !d.m.inst.gate.armed || d.stage() != instReview {
			t.Fatalf("not armed on the review (stage %d)", d.stage())
		}
	}
	asked := 0
	for i, k := range staleStream(300) {
		arm()
		if d.m.inst.confirming {
			asked++
		} else if k == "enter" && d.m.inst.focus == reviewExit {
			continue // Exit ends the program, approving nothing: its own tests cover it
		}
		d.keys(k)
		if len(d.chose) != 0 || d.started != 0 {
			t.Fatalf("stale key %d (%s) on an armed screen created the instance", i, k)
		}
	}
	t.Logf("%d stale keys reached the armed question", asked)
	if asked == 0 {
		t.Fatal("the stream never reached the question: this test proves nothing")
	}
	for !d.m.inst.confirming {
		arm()
		d.m.inst.focus = reviewApprove
		d.keys("enter")
	}
	d.keys("y") // buffered with the Enter that asked: dropped
	if len(d.chose) != 0 {
		t.Fatal("a y typed with the Enter that asked the question created the instance")
	}
	arm()
	d.keys("y")
	if len(d.chose) != 1 || d.stage() != instRun {
		t.Fatalf("y to the settled question: chose %d, stage %d: the stream above proves nothing", len(d.chose), d.stage())
	}
}
