// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/devicechain-io/dc-microservice/intent"
)

// Rulings are the answers to the questions the design left open (decision D5, recorded
// 2026-11-29 by taking the build plan's recommendation). Each field is read in exactly one place;
// flipping a ruling is changing one value in DefaultRulings and the rows of its test table.
type Rulings struct {
	// RejectedCandidateBlocks (D5-a): when device-management rejects an intersection, because
	// either target cannot be observed, the publish is refused CANDIDATE_TARGET_REJECTED naming
	// the other intent. False would count the pair as non-overlapping. Blocking is the fail-closed
	// answer: a rejection is not evidence the targets are disjoint, and the code names what must
	// change, where the plan's original mapping (DEPENDENCY_UNAVAILABLE) said "retry" for a
	// refusal no retry can clear.
	RejectedCandidateBlocks bool
	// TargetTooLargeIsRejected (D5-b): a target the seam refuses TARGET_TOO_LARGE is refused
	// TARGET_REJECTED with that code, the seam's own answer, rather than CEILING_EXCEEDED. The
	// seam refuses before any count exists, and the remedy (a smaller group) is not the
	// ceiling's remedy (a larger ceiling), which cannot exceed the same platform limit.
	TargetTooLargeIsRejected bool
	// SeamBusyRetries (D5-c): how many more times one seam call is made after it answers
	// SEAM_BUSY, inside the publish deadline. A publish beside an evaluation meets SEAM_BUSY in
	// normal operation, so zero would make publish flaky under load; one keeps the cost bounded.
	SeamBusyRetries int
}

// DefaultRulings are the rulings this build applies.
func DefaultRulings() Rulings {
	return Rulings{RejectedCandidateBlocks: true, TargetTooLargeIsRejected: true, SeamBusyRetries: 1}
}

// Draft is the intent being published, as Phase A loaded it.
type Draft struct {
	IntentID  int64
	Token     string
	Lifecycle intent.Lifecycle
	// Spec is the stored draft document.
	Spec []byte
	// PublishedDigest is the spec digest of the current published version; "" when never
	// published.
	PublishedDigest string
}

// Candidate is another intent of the tenant on the same (point key, class), as loaded.
type Candidate struct {
	IntentID         int64
	Token            string
	Lifecycle        intent.Lifecycle
	PublishedVersion int64
	// PublishedSpec is the document of its current published version; nil when never published.
	PublishedSpec []byte
}

// Request is everything Phase A decides from.
type Request struct {
	Intent Draft
	// ExpectedDraftDigest is the draft digest the caller saw and asks to publish. A draft that has
	// changed since is CONFLICT: what is published is what was reviewed.
	ExpectedDraftDigest string
	// Candidates are the tenant's observing intents on the draft's (point key, class).
	// The intent itself may be among them; it is ignored.
	Candidates []Candidate
}

// SnapshotEntry is one candidate as Phase A saw it.
type SnapshotEntry struct {
	IntentID         int64
	Lifecycle        intent.Lifecycle
	PublishedVersion int64
}

// Snapshot is the candidate group Phase A decided over, ascending by intent id. Phase B re-reads
// the group under its lock and refuses CONFLICT unless SnapshotOf the re-read Equals it.
type Snapshot []SnapshotEntry

// SnapshotOf is the snapshot of a loaded candidate group, leaving out selfID.
func SnapshotOf(candidates []Candidate, selfID int64) Snapshot {
	s := Snapshot{}
	for _, c := range candidates {
		if c.IntentID != selfID {
			s = append(s, SnapshotEntry{c.IntentID, c.Lifecycle, c.PublishedVersion})
		}
	}
	slices.SortFunc(s, func(a, b SnapshotEntry) int { return compareIDs(a.IntentID, b.IntentID) })
	return s
}

// Equal reports whether two snapshots hold the same intents in the same lifecycles and versions.
func (s Snapshot) Equal(o Snapshot) bool { return slices.Equal(s, o) }

func compareIDs(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Prepared is Phase A's decision to publish: what Phase B writes, and what it re-checks.
type Prepared struct {
	// Idempotent is true when the draft is already the published version: Phase B writes
	// nothing and bumps nothing, and the seam was not called.
	Idempotent bool
	Spec       intent.Spec
	SpecDigest string
	// MemberCount is the target's size when the seam was asked; 0 when Idempotent.
	MemberCount int64
	// StateDigest is device-management's digest of the target's devices and what they hold for the key.
	StateDigest string
	// Candidates is the group Phase A decided over.
	Candidates Snapshot
}

// ErrNoDeadline is returned when PhaseA is called with a context that has no deadline. It is a
// programming error, not a refusal: an unbounded publish is the cost the deadline exists to stop.
var ErrNoDeadline = errors.New("publish phase A needs a context with a deadline (WithPublishDeadline)")

type competitor struct {
	id     int64
	token  string
	target Target
}

// liveCompetitors is the candidate filter: the other intents that are SHADOW, SUSPENDED or
// ACTIVE, whose published spec is SameSubject with s, ascending by intent id. A live intent
// whose stored spec does not validate in this build refuses the publish, naming it.
func liveCompetitors(s intent.Spec, selfID int64, candidates []Candidate, parse storedSpecParser) ([]competitor, error) {
	var out []competitor
	for _, c := range candidates {
		if c.IntentID == selfID || !observed(c.Lifecycle) {
			continue
		}
		cs, err := parse.read(c.PublishedSpec)
		if err != nil {
			r := refuse(CodeStoredSpecInvalid, "intent %s's published spec is not valid in this build: %v", c.Token, err)
			r.OtherIntentToken = c.Token
			return nil, r
		}
		same, err := intent.SameSubject(s, cs)
		if err != nil {
			return nil, refuse(CodeInvalidSpec, "%v", err)
		}
		if same {
			out = append(out, competitor{c.IntentID, c.Token, Target{cs.Target.GroupToken, cs.Target.GroupVersion}})
		}
	}
	slices.SortFunc(out, func(a, b competitor) int { return compareIDs(a.id, b.id) })
	return out, nil
}

// PhaseA decides whether the request's draft may be published, with no transaction open. In
// order, so the first refusal that applies is the one returned:
//
//  1. the lifecycle must allow publish (NOT_IN_STATE);
//  2. the stored draft must parse and validate (INVALID_SPEC), and its digest must be the one
//     the caller asked to publish (CONFLICT);
//  3. a SHADOW intent whose draft is its published version is Idempotent, with no seam call;
//  4. every live candidate's stored spec must validate (STORED_SPEC_INVALID). This step and the
//     three after it are observeTarget;
//  5. with no seam, DEPENDENCY_UNAVAILABLE;
//  6. one digest call about the intent's own target, judged by judgeDigest;
//  7. one intersection per competing candidate, ascending by intent id, stopping at the first
//     that shares a device (OVERLAPPING_INTENT) or cannot be decided.
//
// The context's deadline covers every call and the decision itself: no seam call starts once it
// has passed, an answer that arrives after it is discarded, and no decision is returned after it;
// each is DEPENDENCY_UNAVAILABLE. Nothing here writes, so every refusal leaves no version and no epoch
// bump behind.
func PhaseA(ctx context.Context, req Request, seam Seam, r Rulings) (Prepared, error) {
	return phaseA(ctx, req, seam, r, admissionPolicy{}, nil)
}

func phaseA(ctx context.Context, req Request, seam Seam, r Rulings, policy admissionPolicy, parse storedSpecParser) (Prepared, error) {
	if _, ok := ctx.Deadline(); !ok {
		return Prepared{}, ErrNoDeadline
	}
	in := req.Intent
	if _, err := Transition(in.Lifecycle, OpPublish); err != nil {
		return Prepared{}, err
	}
	spec, err := policy.parse(in.Spec)
	if err != nil {
		return Prepared{}, refuse(CodeInvalidSpec, "the draft of intent %s is not valid in this build: %v", in.Token, err)
	}
	digest, err := intent.SpecDigest(spec)
	if err != nil {
		return Prepared{}, refuse(CodeInvalidSpec, "%v", err)
	}
	if digest != req.ExpectedDraftDigest {
		return Prepared{}, refuse(CodeConflict, "the draft of intent %s changed since it was read; re-read it and publish again", in.Token)
	}
	if in.Lifecycle == intent.LifecycleShadow && in.PublishedDigest == digest {
		return decided(ctx, Prepared{Idempotent: true, Spec: spec, SpecDigest: digest})
	}
	answer, err := observeTarget(ctx, spec, in.IntentID, req.Candidates, seam, r, policy.ceiling(), parse)
	if err != nil {
		return Prepared{}, err
	}
	state := ""
	if answer.Digest != nil {
		state = *answer.Digest
	}
	return decided(ctx, Prepared{
		Spec:        spec,
		SpecDigest:  digest,
		MemberCount: answer.MemberCount,
		StateDigest: state,
		Candidates:  SnapshotOf(req.Candidates, in.IntentID),
	})
}

// observeTarget is steps 4 to 7 of PhaseA: what device-management says about spec's target, its
// declarations and every live intent it would compete with. Publish and the read-only preview
// both decide through it, so a preview cannot disagree with a publish about the same answers.
//
// It returns the digest answer whenever device-management accepted the target and the answer is
// consistent, also beside a refusal that was decided from it or after it (CEILING_EXCEEDED,
// the declaration refusals, an overlap). A nil answer means no count may be reported.
func observeTarget(ctx context.Context, spec intent.Spec, selfID int64, candidates []Candidate, seam Seam, r Rulings, bound int64, parse storedSpecParser) (*DigestAnswer, error) {
	competitors, err := liveCompetitors(spec, selfID, candidates, parse)
	if err != nil {
		return nil, err
	}
	if seam == nil {
		return nil, refuse(CodeDependencyUnavailable, "this pod has no observation seam client (its device-management credential was unusable at startup), so no target can be checked")
	}

	self := Target{spec.Target.GroupToken, spec.Target.GroupVersion}
	answer, err := callSeam(ctx, r.SeamBusyRetries, func() (DigestAnswer, error) {
		return digestAtBound(ctx, seam, self, spec.Point.ConfigKey, bound)
	})
	if err != nil {
		return nil, unavailable(ctx, "the target digest", err)
	}
	if err := judgeDigest(spec, answer, r, bound); err != nil {
		if !answer.Rejected && checkDigestAnswer(spec, answer, bound) == nil {
			return &answer, err
		}
		return nil, err
	}

	for _, c := range competitors {
		what := "the intersection with intent " + c.token
		ia, err := callSeam(ctx, r.SeamBusyRetries, func() (IntersectAnswer, error) {
			return seam.Intersect(ctx, self, c.target)
		})
		if err != nil {
			return &answer, unavailable(ctx, what, err)
		}
		overlaps, err := judgeIntersect(c, ia, r)
		if err != nil {
			return &answer, err
		}
		if overlaps {
			e := &Error{Code: CodeOverlappingIntent}
			e.OtherIntentToken = c.token
			if ia.OverlapCount != nil && *ia.OverlapCount > 0 && ia.OverlapCountCapped != nil {
				e.OverlapCount = ia.OverlapCount
				e.OverlapCountCapped = *ia.OverlapCountCapped
			}
			e.Message = fmt.Sprintf("intent %s on the same key and class overlaps this target; desired-record overlap size: %s devices", c.token, e.overlapSize())
			return &answer, e
		}
	}
	return &answer, nil
}

// decided is every successful return of PhaseA: a decision reached once the deadline has passed
// is not one. It is refused DEPENDENCY_UNAVAILABLE with a zero Prepared, the idempotent answer
// (which asked the seam nothing) included.
func decided(ctx context.Context, p Prepared) (Prepared, error) {
	if err := ctx.Err(); err != nil {
		return Prepared{}, unavailable(ctx, "the publish decision", err)
	}
	return p, nil
}

// judgeIntersect reads one intersection answer: whether the two targets share a device, or the
// refusal. A missing answer is never read as "disjoint".
func judgeIntersect(c competitor, a IntersectAnswer, r Rulings) (bool, error) {
	if a.Rejected {
		if a.Code == nil || !KnownTargetCode(*a.Code) {
			return false, refuse(CodeDependencyUnavailable,
				"device-management rejected the intersection with intent %s with no code this build knows", c.token)
		}
		if !r.RejectedCandidateBlocks {
			return false, nil
		}
		e := refuse(CodeCandidateTargetRejected,
			"whether this target overlaps intent %s cannot be decided: device-management refused a target (%s)", c.token, *a.Code)
		e.OtherIntentToken, e.TargetCode = c.token, *a.Code
		return false, e
	}
	if a.Intersects == nil || a.Code != nil || a.Reason != nil {
		return false, refuse(CodeDependencyUnavailable,
			"device-management's answer about the intersection with intent %s is missing or inconsistent", c.token)
	}
	return *a.Intersects, nil
}
