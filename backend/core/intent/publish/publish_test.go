// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package publish

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-microservice/intent"
)

func run(t *testing.T, req Request, seam Seam, r Rulings) (Prepared, error) {
	t.Helper()
	ctx, cancel := deadlineCtx(t)
	defer cancel()
	return PhaseA(ctx, req, seam, r)
}

func TestPhaseAPublishesADisjointTarget(t *testing.T) {
	f := &fakeSeam{digests: []reply{{digest: accepted(7)}}}
	req := draftRequest(t, intent.LifecycleDraft, competing(30, "pier", intent.LifecycleShadow), competing(20, "dock", intent.LifecycleSuspended))
	p, err := run(t, req, f, DefaultRulings())
	if err != nil {
		t.Fatal(err)
	}
	if p.Idempotent || p.MemberCount != 7 || p.SpecDigest != req.ExpectedDraftDigest {
		t.Fatalf("prepared %+v", p)
	}
	want := []call{"digest quay-lamps", "intersect quay-lamps dock", "intersect quay-lamps pier"}
	if !slices.Equal(f.calls, want) {
		t.Fatalf("calls %v, want %v (one digest, then ascending intent id)", f.calls, want)
	}
	if !p.Candidates.Equal(Snapshot{{20, intent.LifecycleSuspended, 1}, {30, intent.LifecycleShadow, 1}}) {
		t.Fatalf("snapshot %v", p.Candidates)
	}
}

// TestPhaseARefusesBeforeAnySeamCall: the refusals decided from what was loaded spend no seam call.
func TestPhaseARefusesBeforeAnySeamCall(t *testing.T) {
	bad := competing(20, "dock", intent.LifecycleShadow)
	bad.PublishedSpec = []byte(`{"target":{}}`)
	cases := []struct {
		name string
		req  func(*Request)
		want string
	}{
		{"suspended", func(r *Request) { r.Intent.Lifecycle = intent.LifecycleSuspended }, CodeNotInState},
		{"retired", func(r *Request) { r.Intent.Lifecycle = intent.LifecycleRetired }, CodeNotInState},
		{"active", func(r *Request) { r.Intent.Lifecycle = intent.LifecycleActive }, CodeNotInState},
		{"draft does not parse", func(r *Request) { r.Intent.Spec = []byte(`{}`) }, CodeInvalidSpec},
		{"draft changed since it was read", func(r *Request) { r.ExpectedDraftDigest = digestOf(t, spec{value: "41"}) }, CodeConflict},
		{"a live candidate's stored spec is invalid", func(r *Request) { r.Candidates = []Candidate{bad} }, CodeStoredSpecInvalid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeSeam{digests: []reply{{digest: accepted(1)}}}
			req := draftRequest(t, intent.LifecycleDraft)
			c.req(&req)
			_, err := run(t, req, f, DefaultRulings())
			e := wantCode(t, err, c.want)
			if len(f.calls) != 0 {
				t.Errorf("seam called %v", f.calls)
			}
			if c.want == CodeStoredSpecInvalid && e.OtherIntentToken != "other-20" {
				t.Errorf("the refusal does not name the intent: %v", e.Extensions())
			}
		})
	}
}

// TestStoredSpecInvalidOnlyForLiveCandidates: a DRAFT or RETIRED intent is not a candidate, so its
// stored spec is not read.
func TestStoredSpecInvalidOnlyForLiveCandidates(t *testing.T) {
	for _, l := range []intent.Lifecycle{intent.LifecycleDraft, intent.LifecycleRetired} {
		bad := competing(20, "dock", l)
		bad.PublishedSpec = []byte(`{"target":{}}`)
		f := &fakeSeam{digests: []reply{{digest: accepted(1)}}}
		if _, err := run(t, draftRequest(t, intent.LifecycleDraft, bad), f, DefaultRulings()); err != nil {
			t.Errorf("%s: %v", l, err)
		}
	}
}

func TestPhaseAIdempotentRepublish(t *testing.T) {
	req := draftRequest(t, intent.LifecycleShadow)
	req.Intent.PublishedDigest = req.ExpectedDraftDigest
	f := &fakeSeam{digests: []reply{{err: errors.New("must not be called")}}}
	p, err := run(t, req, f, DefaultRulings())
	if err != nil || !p.Idempotent || p.SpecDigest != req.ExpectedDraftDigest {
		t.Fatalf("got %+v, %v", p, err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("seam called %v", f.calls)
	}
	// With no seam at all it is still idempotent: nothing needs asking.
	if p, err := run(t, req, nil, DefaultRulings()); err != nil || !p.Idempotent {
		t.Fatalf("nil seam: %+v, %v", p, err)
	}
	// A SHADOW intent with a different draft is a new version, and asks.
	req.Intent.PublishedDigest = digestOf(t, spec{value: "41"})
	f = &fakeSeam{digests: []reply{{digest: accepted(1)}}}
	if p, err := run(t, req, f, DefaultRulings()); err != nil || p.Idempotent || len(f.calls) != 1 {
		t.Fatalf("new version: %+v, %v, calls %v", p, err, f.calls)
	}
}

func TestPhaseANilSeamRefusesAndDoesNotPanic(t *testing.T) {
	_, err := run(t, draftRequest(t, intent.LifecycleDraft), nil, DefaultRulings())
	wantCode(t, err, CodeDependencyUnavailable)
}

func TestPhaseANeedsADeadline(t *testing.T) {
	f := &fakeSeam{digests: []reply{{digest: accepted(1)}}}
	if _, err := PhaseA(context.Background(), draftRequest(t, intent.LifecycleDraft), f, DefaultRulings()); !errors.Is(err, ErrNoDeadline) {
		t.Fatalf("got %v", err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("seam called %v", f.calls)
	}
}

// TestCandidateFilter: who is asked about. Only live intents on the same key and class with a
// different value compete; the intent itself never does.
func TestCandidateFilter(t *testing.T) {
	mk := func(id int64, l intent.Lifecycle, s spec) Candidate {
		s.group = fmt.Sprintf("g%d", id)
		return Candidate{IntentID: id, Token: fmt.Sprintf("i%d", id), Lifecycle: l, PublishedVersion: 1, PublishedSpec: doc(s)}
	}
	candidates := []Candidate{
		mk(1, intent.LifecycleShadow, spec{value: "41"}),                                          // competes
		mk(2, intent.LifecycleSuspended, spec{value: "41"}),                                       // competes: SUSPENDED is live
		mk(3, intent.LifecycleActive, spec{value: "41"}),                                          // competes: ACTIVE would be observed
		mk(4, intent.LifecycleShadow, spec{}),                                                     // same value: no competition
		mk(5, intent.LifecycleShadow, spec{key: "bright", value: "41"}),                           // another key
		mk(6, intent.LifecycleShadow, spec{class: string(intent.ClassOptimization), value: "41"}), // another class
		mk(7, intent.LifecycleDraft, spec{value: "41"}),                                           // not published
		mk(8, intent.LifecycleRetired, spec{value: "41"}),                                         // retired
		mk(9, intent.LifecycleShadow, spec{unset: true}),                                          // unset vs set competes
		mk(10, intent.LifecycleShadow, spec{value: "41"}),                                         // itself
	}
	f := &fakeSeam{digests: []reply{{digest: accepted(1)}}}
	if _, err := run(t, draftRequest(t, intent.LifecycleDraft, candidates...), f, DefaultRulings()); err != nil {
		t.Fatal(err)
	}
	want := []call{"digest quay-lamps", "intersect quay-lamps g1", "intersect quay-lamps g2", "intersect quay-lamps g3", "intersect quay-lamps g9"}
	if !slices.Equal(f.calls, want) {
		t.Fatalf("calls %v\nwant  %v", f.calls, want)
	}
}

// TestOverlapStopsAtTheFirstHitInIDOrder: two overlapping candidates, given out of order; the
// lower intent id is named, and nothing after it is asked.
func TestOverlapStopsAtTheFirstHitInIDOrder(t *testing.T) {
	f := &fakeSeam{
		digests:    []reply{{digest: accepted(3)}},
		intersects: map[string][]reply{"b": {overlapping()}, "c": {overlapping()}},
	}
	req := draftRequest(t, intent.LifecycleShadow,
		competing(40, "d", intent.LifecycleShadow), competing(30, "c", intent.LifecycleShadow),
		competing(20, "b", intent.LifecycleSuspended), competing(15, "a", intent.LifecycleShadow))
	_, err := run(t, req, f, DefaultRulings())
	e := wantCode(t, err, CodeOverlappingIntent)
	if e.OtherIntentToken != "other-20" {
		t.Fatalf("named %s", e.OtherIntentToken)
	}
	want := []call{"digest quay-lamps", "intersect quay-lamps a", "intersect quay-lamps b"}
	if !slices.Equal(f.calls, want) {
		t.Fatalf("calls %v, want %v", f.calls, want)
	}
	ext := e.Extensions()
	if ext["otherIntentToken"] != "other-20" {
		t.Fatalf("extensions %v", ext)
	}
	// The seam serves no count, so the refusal carries none: an always-empty count would be a
	// plausible value.
	for _, k := range []string{"overlapCount", "overlapCountCapped"} {
		if _, ok := ext[k]; ok {
			t.Errorf("extensions carry %s", k)
		}
	}
}

// TestSeamFailuresAtEveryPosition: every failure, on the digest and on each intersection of
// three, is DEPENDENCY_UNAVAILABLE and asks nothing after it.
func TestSeamFailuresAtEveryPosition(t *testing.T) {
	failures := []struct {
		name      string
		r         reply
		calls     int // calls the failing position makes, retries included
		wantSeam  string
		digestOK  bool // the failure has a digest form
		intersect bool // the failure has an intersection form
	}{
		{"an error", reply{err: errors.New("connection reset")}, 1, "", true, true},
		{"SEAM_TIMEOUT is not retried", reply{err: &SeamError{Code: SeamTimeout, Message: "slow"}}, 1, SeamTimeout, true, true},
		{"SEAM_BUSY after its retry", reply{err: fmt.Errorf("wrapped: %w", &SeamError{Code: SeamBusy})}, 2, SeamBusy, true, true},
		{"a null intersects", reply{intersect: IntersectAnswer{}}, 1, "", false, true},
		{"a code on an answered intersection", reply{intersect: IntersectAnswer{Intersects: ptr(false), Code: ptr(TargetTooLarge)}}, 1, "", false, true},
		{"a rejection with no code", reply{intersect: IntersectAnswer{Rejected: true}}, 1, "", false, true},
		{"a rejection with an unknown code", reply{intersect: IntersectAnswer{Rejected: true, Code: ptr("NEW_CODE")}}, 1, "", false, true},
	}
	groups := []string{"a", "b", "c"}
	for _, fl := range failures {
		positions := []int{}
		if fl.digestOK {
			positions = append(positions, -1)
		}
		if fl.intersect {
			positions = append(positions, 0, 1, 2)
		}
		for _, pos := range positions {
			t.Run(fmt.Sprintf("%s at %d", fl.name, pos), func(t *testing.T) {
				f := &fakeSeam{digests: []reply{{digest: accepted(3)}}, intersects: map[string][]reply{}}
				if pos == -1 {
					f.digests = []reply{fl.r}
				} else {
					f.intersects[groups[pos]] = []reply{fl.r}
				}
				req := draftRequest(t, intent.LifecycleDraft)
				for i, g := range groups {
					req.Candidates = append(req.Candidates, competing(int64(20+i), g, intent.LifecycleShadow))
				}
				p, err := run(t, req, f, DefaultRulings())
				e := wantCode(t, err, CodeDependencyUnavailable)
				if e.SeamCode != fl.wantSeam {
					t.Errorf("seamCode %q, want %q", e.SeamCode, fl.wantSeam)
				}
				if p.SpecDigest != "" || p.Candidates != nil {
					t.Errorf("a refusal returned a decision: %+v", p)
				}
				// one digest, every intersection up to the failing one, the failing one's calls.
				want := 1 + (pos + 1) + fl.calls - 1
				if pos == -1 {
					want = fl.calls
				}
				if len(f.calls) != want {
					t.Errorf("%d calls %v, want %d", len(f.calls), f.calls, want)
				}
			})
		}
	}
}

// TestSeamBusyRetry is ruling D5-c: one SEAM_BUSY is retried and the publish succeeds; with the
// ruling at zero it is refused at once.
func TestSeamBusyRetry(t *testing.T) {
	busy := reply{err: &SeamError{Code: SeamBusy}}
	f := &fakeSeam{
		digests:    []reply{busy, {digest: accepted(3)}},
		intersects: map[string][]reply{"a": {busy, disjoint()}},
	}
	req := draftRequest(t, intent.LifecycleDraft, competing(20, "a", intent.LifecycleShadow))
	if _, err := run(t, req, f, DefaultRulings()); err != nil {
		t.Fatalf("one SEAM_BUSY each was not retried: %v", err)
	}
	if len(f.calls) != 4 {
		t.Fatalf("calls %v", f.calls)
	}

	r := DefaultRulings()
	r.SeamBusyRetries = 0
	f = &fakeSeam{digests: []reply{busy, {digest: accepted(3)}}}
	e := wantCode(t, func() error { _, err := run(t, req, f, r); return err }(), CodeDependencyUnavailable)
	if e.SeamCode != SeamBusy || len(f.calls) != 1 {
		t.Fatalf("seamCode %q, calls %v", e.SeamCode, f.calls)
	}
}

// TestRejectedIntersection is ruling D5-a: by default a rejected intersection blocks, naming the
// other intent and the reason; flipped, the pair counts as disjoint and the walk goes on.
func TestRejectedIntersection(t *testing.T) {
	rej := reply{intersect: IntersectAnswer{Rejected: true, Code: ptr(TargetGroupVersionNotFound), Reason: ptr("gone")}}
	mk := func() (*fakeSeam, Request) {
		f := &fakeSeam{
			digests:    []reply{{digest: accepted(3)}},
			intersects: map[string][]reply{"a": {rej}, "b": {overlapping()}},
		}
		return f, draftRequest(t, intent.LifecycleDraft, competing(20, "a", intent.LifecycleShadow), competing(30, "b", intent.LifecycleShadow))
	}
	f, req := mk()
	_, err := run(t, req, f, DefaultRulings())
	e := wantCode(t, err, CodeCandidateTargetRejected)
	if ext := e.Extensions(); ext["otherIntentToken"] != "other-20" || ext["targetCode"] != TargetGroupVersionNotFound {
		t.Fatalf("extensions %v", ext)
	}
	if len(f.calls) != 2 {
		t.Fatalf("calls %v", f.calls)
	}

	r := DefaultRulings()
	r.RejectedCandidateBlocks = false
	f, req = mk()
	_, err = run(t, req, f, r)
	if e := wantCode(t, err, CodeOverlappingIntent); e.OtherIntentToken != "other-30" {
		t.Fatalf("named %s", e.OtherIntentToken)
	}
}

// TestDeadline: once the context is done, the next step refuses DEPENDENCY_UNAVAILABLE and asks
// nothing more; a SEAM_BUSY is not retried past it. 49 candidates, the deadline passing during
// the third intersection.
func TestDeadline(t *testing.T) {
	ctx, cancel := deadlineCtx(t)
	defer cancel()
	f := &fakeSeam{digests: []reply{{digest: accepted(3)}}, intersects: map[string][]reply{}}
	req := draftRequest(t, intent.LifecycleDraft)
	for i := range 49 {
		g := fmt.Sprintf("g%02d", i)
		req.Candidates = append(req.Candidates, competing(int64(100+i), g, intent.LifecycleShadow))
		f.intersects[g] = []reply{disjoint()}
	}
	// The third answers in time but the deadline passes while it does.
	f.intersects["g02"] = []reply{{intersect: IntersectAnswer{Intersects: ptr(false)}, hook: cancel}}
	_, err := PhaseA(ctx, req, f, DefaultRulings())
	wantCode(t, err, CodeDependencyUnavailable)
	if len(f.calls) != 4 {
		t.Fatalf("%d calls after the deadline: %v", len(f.calls), f.calls)
	}

	// SEAM_BUSY while the deadline passes: no retry.
	ctx, cancel = deadlineCtx(t)
	defer cancel()
	f = &fakeSeam{digests: []reply{{err: &SeamError{Code: SeamBusy}, hook: cancel}, {digest: accepted(3)}}}
	_, err = PhaseA(ctx, draftRequest(t, intent.LifecycleDraft), f, DefaultRulings())
	wantCode(t, err, CodeDependencyUnavailable)
	if len(f.calls) != 1 {
		t.Fatalf("retried past the deadline: %v", f.calls)
	}

	// Already done before the first call.
	ctx, cancel = deadlineCtx(t)
	cancel()
	f = &fakeSeam{digests: []reply{{digest: accepted(3)}}}
	_, err = PhaseA(ctx, draftRequest(t, intent.LifecycleDraft), f, DefaultRulings())
	wantCode(t, err, CodeDependencyUnavailable)
	if len(f.calls) != 0 {
		t.Fatalf("called after the deadline: %v", f.calls)
	}
}

// TestPhaseADigestRefusalsStopTheWalk: a refused digest asks no intersection.
func TestPhaseADigestRefusalsStopTheWalk(t *testing.T) {
	for _, a := range []DigestAnswer{rejected(TargetGroupNotFound), accepted(2001), answerWith(decl("", 3))} {
		f := &fakeSeam{digests: []reply{{digest: a}}}
		_, err := run(t, draftRequest(t, intent.LifecycleDraft, competing(20, "a", intent.LifecycleShadow)), f, DefaultRulings())
		if err == nil || len(f.calls) != 1 {
			t.Errorf("answer %+v: %v, calls %v", a, err, f.calls)
		}
	}
}

func TestSnapshot(t *testing.T) {
	a := []Candidate{competing(30, "c", intent.LifecycleShadow), competing(20, "b", intent.LifecycleSuspended), competing(10, "self", intent.LifecycleShadow)}
	s := SnapshotOf(a, 10)
	if !s.Equal(SnapshotOf([]Candidate{a[1], a[0]}, 10)) {
		t.Fatal("order changes the snapshot")
	}
	if len(s) != 2 || s[0].IntentID != 20 {
		t.Fatalf("snapshot %v", s)
	}
	moved := slices.Clone(a)
	moved[0].PublishedVersion = 2
	if s.Equal(SnapshotOf(moved, 10)) {
		t.Error("a new published version is not a difference")
	}
	moved = slices.Clone(a)
	moved[1].Lifecycle = intent.LifecycleShadow
	if s.Equal(SnapshotOf(moved, 10)) {
		t.Error("a lifecycle change is not a difference")
	}
	if s.Equal(SnapshotOf(append(slices.Clone(a), competing(40, "d", intent.LifecycleDraft)), 10)) {
		t.Error("a new intent in the group is not a difference")
	}
	if !SnapshotOf(nil, 10).Equal(SnapshotOf([]Candidate{a[2]}, 10)) {
		t.Error("the intent itself is part of the snapshot")
	}
}

// TestALateAnswerDecidesNothing: an answer that arrives after the deadline is discarded, whether
// it would publish or refuse, on the digest-only path (no candidates) and on the final
// intersection. Each is DEPENDENCY_UNAVAILABLE with no decision.
func TestALateAnswerDecidesNothing(t *testing.T) {
	cases := []struct {
		name  string
		seam  func(cancel func()) *fakeSeam
		cands []Candidate
	}{
		{"accepted digest, no candidates", func(c func()) *fakeSeam {
			return &fakeSeam{digests: []reply{{digest: accepted(3), hook: c}}}
		}, nil},
		{"refusing digest, no candidates", func(c func()) *fakeSeam {
			return &fakeSeam{digests: []reply{{digest: answerWith(decl("", 3)), hook: c}}}
		}, nil},
		{"final intersection disjoint", func(c func()) *fakeSeam {
			return &fakeSeam{digests: []reply{{digest: accepted(3)}}, intersects: map[string][]reply{
				"a": {disjoint()}, "b": {{intersect: IntersectAnswer{Intersects: ptr(false)}, hook: c}}}}
		}, []Candidate{competing(20, "a", intent.LifecycleShadow), competing(30, "b", intent.LifecycleShadow)}},
		{"final intersection overlapping", func(c func()) *fakeSeam {
			return &fakeSeam{digests: []reply{{digest: accepted(3)}}, intersects: map[string][]reply{
				"a": {{intersect: IntersectAnswer{Intersects: ptr(true)}, hook: c}}}}
		}, []Candidate{competing(20, "a", intent.LifecycleShadow)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := deadlineCtx(t)
			defer cancel()
			f := c.seam(cancel)
			p, err := PhaseA(ctx, draftRequest(t, intent.LifecycleDraft, c.cands...), f, DefaultRulings())
			wantCode(t, err, CodeDependencyUnavailable)
			if p.SpecDigest != "" || p.Candidates != nil {
				t.Fatalf("a late answer produced a decision: %+v", p)
			}
		})
	}
}

// flipCtx is a context with a deadline whose Err turns to Canceled on a condition the test
// controls, so a cancellation can land between two checks deterministically.
type flipCtx struct {
	context.Context
	done func() bool
}

func (c flipCtx) Err() error {
	if c.done() {
		return context.Canceled
	}
	return nil
}

// TestCallSeamStartsNoCallPastTheDeadline: a context that is done before an attempt starts no
// call, the first or a retry. Here it turns done after the first attempt's post-call check (the
// cancellation lands while the SEAM_BUSY is classified), so the retry must not be made.
func TestCallSeamStartsNoCallPastTheDeadline(t *testing.T) {
	base, cancel := deadlineCtx(t)
	defer cancel()
	var errs, calls atomic.Int32
	ctx := flipCtx{base, func() bool { return errs.Add(1) > 2 }} // top, post; done from the next
	_, err := callSeam(ctx, 5, func() (int, error) {
		calls.Add(1)
		return 0, &SeamError{Code: SeamBusy}
	})
	if !errors.Is(err, context.Canceled) || calls.Load() != 1 {
		t.Fatalf("err %v after %d calls; want Canceled after 1", err, calls.Load())
	}
	errs.Store(0)
	calls.Store(0)
	done := flipCtx{base, func() bool { return true }}
	if _, err := callSeam(done, 5, func() (int, error) { calls.Add(1); return 1, nil }); !errors.Is(err, context.Canceled) || calls.Load() != 0 {
		t.Fatalf("a done context: err %v after %d calls; want Canceled after 0", err, calls.Load())
	}
}

// TestNoDecisionPastTheDeadline: an idempotent republish asks the seam nothing, and still is not
// decided once the deadline has passed; and a cancellation that lands after the last seam answer
// was checked (here: the first context check after the final call's post-call check) turns a
// would-be publish into DEPENDENCY_UNAVAILABLE.
func TestNoDecisionPastTheDeadline(t *testing.T) {
	base, cancel := deadlineCtx(t)
	defer cancel()
	req := draftRequest(t, intent.LifecycleShadow)
	req.Intent.PublishedDigest = req.ExpectedDraftDigest
	expired := flipCtx{base, func() bool { return true }}
	p, err := PhaseA(expired, req, nil, DefaultRulings())
	wantCode(t, err, CodeDependencyUnavailable)
	if p.Idempotent || p.SpecDigest != "" {
		t.Fatalf("an expired idempotent republish was decided: %+v", p)
	}

	f := &fakeSeam{digests: []reply{{digest: accepted(3)}}}
	var after atomic.Int32
	ctx := flipCtx{base, func() bool {
		if len(f.calls) < 2 { // the digest and the one intersection
			return false
		}
		return after.Add(1) > 1 // the final post-call check passes; done from the next check
	}}
	p, err = PhaseA(ctx, draftRequest(t, intent.LifecycleDraft, competing(20, "a", intent.LifecycleShadow)), f, DefaultRulings())
	wantCode(t, err, CodeDependencyUnavailable)
	if p.SpecDigest != "" || p.Candidates != nil {
		t.Fatalf("a decision returned past the deadline: %+v", p)
	}
	if len(f.calls) != 2 {
		t.Fatalf("calls %v", f.calls)
	}
}
