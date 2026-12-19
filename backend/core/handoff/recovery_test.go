// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package handoff

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOnlyConfirmedMayFollow(t *testing.T) {
	assumed := Disposition{Kind: OperatorAssumed, DecisionID: "decision", Quiescence: NodeOffOrIsolated, DecisionHash: Digest{1}}
	s := Status{State: HandedOff, Disposition: assumed}
	require.True(t, s.Valid())
	require.False(t, s.MayFollow(), "an assumption must never authorize a downstream step")
	for _, d := range []Disposition{
		{}, {Kind: NoHandoff}, {Kind: "OTHER"},
		{Kind: OperatorAssumed, DecisionHash: Digest{1}, Quiescence: NodeOffOrIsolated},
		{Kind: OperatorAssumed, DecisionID: "decision", Quiescence: NodeOffOrIsolated},
		{Kind: OperatorAssumed, DecisionID: "decision", DecisionHash: Digest{1}, Quiescence: "NODE_LOST"},
		{Kind: Confirmed, DecisionID: "decision"},
	} {
		s.Disposition = d
		require.False(t, s.Valid(), d)
		require.False(t, s.MayFollow(), d)
	}
	s.Disposition = Disposition{Kind: Confirmed}
	require.True(t, s.Valid())
	require.True(t, s.MayFollow())
	for _, state := range []AttemptState{"", Unknown, InFlight, Reserved, NotSent} {
		s.State = state
		require.False(t, s.Valid())
		require.False(t, s.MayFollow())
		require.False(t, Status{State: state, Disposition: assumed}.Valid())
	}
}

func TestAssumptionRequiresMatchingDecision(t *testing.T) {
	by := Producer{Workload: WorkloadReconciler}
	d := OperatorDecision{
		Attempt:         reconciliation().Attempt,
		DecisionID:      "decision",
		SendHash:        Digest{7},
		Quiescence:      NodeOffOrIsolated,
		Actor:           "operator",
		Reason:          "node powered off",
		Incident:        "INC-7",
		EvidenceChecked: "receipt outbox lost",
	}
	d.Attempt.Holder.PodUID = "pod"
	d.Attempt.Request.Binding.Activation.Tenant = "tenant"
	d.Attempt.Request.Binding.Incarnation = 1
	r := Reconciliation{
		Attempt:     d.Attempt,
		Outcome:     AssumedHandoff,
		Disposition: Disposition{Kind: OperatorAssumed, DecisionID: d.DecisionID, Quiescence: d.Quiescence, DecisionHash: Digest{1}},
		Decision:    &SignedOperatorDecision{Body: d, Signature: "signature"},
	}
	require.True(t, r.Valid(by))
	require.Equal(t, HandedOff, r.FinalState())
	for name, change := range map[string]func(*Reconciliation){
		"missing decision": func(r *Reconciliation) { r.Decision = nil },
		"unsigned":         func(r *Reconciliation) { r.Decision.Signature = "" },
		"attempt":          func(r *Reconciliation) { r.Decision.Body.Attempt.Number++ },
		"boot":             func(r *Reconciliation) { r.Decision.Body.Attempt.Holder.BootID = "restart" },
		"pod":              func(r *Reconciliation) { r.Decision.Body.Attempt.Holder.PodUID = "another" },
		"tenant":           func(r *Reconciliation) { r.Attempt.Request.Binding.Activation.Tenant = "other" },
		"incarnation":      func(r *Reconciliation) { r.Decision.Body.Attempt.Request.Binding.Incarnation++ },
		"no begin":         func(r *Reconciliation) { r.Decision.Body.SendHash = Digest{} },
		"no reason":        func(r *Reconciliation) { r.Decision.Body.Reason = " " },
		"other id":         func(r *Reconciliation) { r.Disposition.DecisionID = "other" },
		"other kind":       func(r *Reconciliation) { r.Disposition.Quiescence = NodeConfirmedTermination },
		"rejected":         func(r *Reconciliation) { r.Rejected = true },
		"mixed evidence":   func(r *Reconciliation) { r.Delivery = reconciliation().Delivery },
		"no disposition":   func(r *Reconciliation) { r.Disposition = Disposition{} },
	} {
		t.Run(name, func(t *testing.T) {
			bad, decision := r, *r.Decision
			bad.Decision = &decision
			change(&bad)
			require.False(t, bad.Valid(by))
		})
	}
	r.Disposition.Quiescence = NodeConfirmedTermination
	r.Decision.Body.Quiescence = NodeConfirmedTermination
	require.False(t, r.Valid(by), "missing termination record")
	exact := reconciliation()
	exact.Decision = r.Decision
	require.False(t, exact.Valid(by))
	exact.Decision, exact.Disposition = nil, Disposition{}
	require.False(t, exact.Valid(by))
}

func TestUnresolvedBounds(t *testing.T) {
	q := ListUnresolvedRequest{Binding: Binding{RequestID: "page", Incarnation: 1}, Limit: MaxUnresolvedAttempts}
	require.True(t, q.Valid())
	for _, limit := range []int{-1, 0, MaxUnresolvedAttempts + 1} {
		bad := q
		bad.Limit = limit
		require.False(t, bad.Valid())
	}
	q.Cursor = strings.Repeat("c", MaxCursorBytes+1)
	require.False(t, q.Valid())
	q.Cursor, q.Limit = "first", 1
	p := ListUnresolvedReply{Request: q, References: []Binding{{RequestID: "attempt", Incarnation: 1}}}
	require.True(t, p.Answers(q))
	for _, cursor := range []string{q.Cursor, " ", strings.Repeat("c", MaxCursorBytes+1)} {
		p.NextCursor = cursor
		require.False(t, p.Answers(q))
	}
	p.NextCursor = "next"
	p.References = append(p.References, Binding{RequestID: "other", Incarnation: 1})
	require.False(t, p.Answers(q))
}
