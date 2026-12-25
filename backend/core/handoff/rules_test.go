// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package handoff

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDecisionAdvances(t *testing.T) {
	for _, c := range []struct {
		name                 string
		kind                 DecisionKind
		generation, coverage int64
		want                 bool
	}{
		{"placement", Committed, 6, 9, true},
		{"membership change keeps its generation", Committed, 5, 10, true},
		{"nothing moved", Committed, 5, 9, false},
		{"generation goes back", Committed, 4, 10, false},
		{"coverage goes back", Committed, 6, 8, false},
		{"cancelled installs nothing", Cancelled, 6, 10, false},
	} {
		d := Decision{Kind: c.kind, Generation: c.generation, CoverageEpoch: c.coverage}
		require.Equal(t, c.want, d.Advances(5, 9), c.name)
	}
}

func TestAuthorizationGrantsOnlyItsOwnBegin(t *testing.T) {
	holder := Producer{Workload: "event-sources", BootID: "boot"}
	good := Authorization{SendHash: Digest{1}, Holder: holder, Remaining: time.Second}
	require.True(t, good.Grants(Digest{1}, holder))
	require.False(t, good.Grants(Digest{2}, holder), "another begin")
	require.False(t, good.Grants(Digest{1}, Producer{Workload: "event-sources", BootID: "restart"}), "another holder")
	spent := good
	spent.Remaining = 0
	require.False(t, spent.Grants(Digest{1}, holder), "no budget")
	require.False(t, Authorization{Holder: holder, Remaining: time.Second}.Grants(Digest{}, holder), "unsigned begin")
	require.False(t, Authorization{SendHash: Digest{1}, Remaining: time.Second}.Grants(Digest{1}, Producer{}), "no holder")
}

func TestSettlementValid(t *testing.T) {
	sent, evidence := Digest{1}, Digest{2}
	for _, c := range []struct {
		name string
		s    Settlement
		want bool
	}{
		{"cancelled before begin", Settlement{Outcome: DefinitiveNoSend, EvidenceHash: evidence}, true},
		{"failed before the wire", Settlement{Outcome: DefinitiveNoSend, SendHash: sent, EvidenceHash: evidence}, true},
		{"refused by the server", Settlement{Outcome: DefinitiveNoSend, Rejected: true, SendHash: sent, EvidenceHash: evidence}, true},
		{"refused without a send", Settlement{Outcome: DefinitiveNoSend, Rejected: true, EvidenceHash: evidence}, false},
		{"handed off", Settlement{Outcome: ConfirmedHandoff, SendHash: sent, EvidenceHash: evidence}, true},
		{"handed off and refused", Settlement{Outcome: ConfirmedHandoff, Rejected: true, SendHash: sent, EvidenceHash: evidence}, false},
		{"operator assumption by holder", Settlement{Outcome: AssumedHandoff, SendHash: sent, EvidenceHash: evidence}, false},
		{"unknown", Settlement{Outcome: Indeterminate, SendHash: sent, EvidenceHash: evidence}, true},
		{"unknown and refused", Settlement{Outcome: Indeterminate, Rejected: true, SendHash: sent, EvidenceHash: evidence}, false},
		{"handed off without a send", Settlement{Outcome: ConfirmedHandoff, EvidenceHash: evidence}, false},
		{"no evidence, not sent", Settlement{Outcome: DefinitiveNoSend, SendHash: sent}, false},
		{"no evidence, handed off", Settlement{Outcome: ConfirmedHandoff, SendHash: sent}, false},
		{"not an outcome", Settlement{Outcome: Outcome(InFlight), SendHash: sent, EvidenceHash: evidence}, false},
	} {
		require.Equal(t, c.want, c.s.Valid(), c.name)
	}
}

func TestStatusAnswersOneRead(t *testing.T) {
	q := AttemptQuery{Binding: Binding{RequestID: "request"}, Nonce: "read"}
	s := Status{State: Unknown, Disposition: Disposition{Kind: NoHandoff}, Attempt: Attempt{Request: ReserveRequest{Binding: q.Binding}}, Nonce: "read"}
	require.True(t, s.Answers(q))
	replayed := s
	replayed.Nonce = "earlier"
	require.False(t, replayed.Answers(q))
	other := s
	other.Attempt.Request.Binding.GateSequence++
	require.False(t, other.Answers(q))

	// A holder's lookup has no nonce. It must not satisfy a read without one.
	q.Nonce, s.Nonce = "", ""
	require.False(t, q.Valid())
	require.False(t, s.Answers(q))
	q.Nonce = q.Binding.RequestID
	require.False(t, q.Valid())
	require.False(t, AttemptQuery{Nonce: "read"}.Valid())
}

func reconciliation() Reconciliation {
	stopped := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	return Reconciliation{
		Attempt:       Attempt{Holder: Producer{Workload: "outbound-connectors", BootID: "lost"}},
		Outcome:       DefinitiveNoSend,
		Disposition:   Disposition{Kind: NoHandoff},
		Delivery:      Proof{Source: "receipt", Record: "pre-wire failure", ReadAt: stopped.Add(time.Second)},
		HolderStopped: Proof{Source: "cluster", Record: "pod terminated", ReadAt: stopped},
	}
}

func TestReconciliationValid(t *testing.T) {
	reconciler := Producer{Workload: WorkloadReconciler, BootID: "boot"}
	require.True(t, reconciliation().Valid(reconciler))
	require.False(t, reconciliation().Valid(Producer{Workload: "outbound-connectors", BootID: "replacement"}), "a sender")
	for name, c := range map[string]struct {
		mutate func(*Reconciliation)
		want   bool
	}{
		"server refused it":           {func(r *Reconciliation) { r.Rejected = true }, true},
		"handed off":                  {func(r *Reconciliation) { r.Outcome = ConfirmedHandoff }, true},
		"handed off and refused":      {func(r *Reconciliation) { r.Outcome, r.Rejected = ConfirmedHandoff, true }, false},
		"still unknown":               {func(r *Reconciliation) { r.Outcome = Indeterminate }, false},
		"its own attempt":             {func(r *Reconciliation) { r.Attempt.Holder.Workload = WorkloadReconciler }, false},
		"no delivery record":          {func(r *Reconciliation) { r.Delivery.Record = " " }, false},
		"no delivery source":          {func(r *Reconciliation) { r.Delivery.Source = "" }, false},
		"holder may still send":       {func(r *Reconciliation) { r.HolderStopped = Proof{} }, false},
		"undated record":              {func(r *Reconciliation) { r.HolderStopped.ReadAt = time.Time{} }, false},
		"absence read before the end": {func(r *Reconciliation) { r.Delivery.ReadAt = r.HolderStopped.ReadAt }, false},
		"oversize record":             {func(r *Reconciliation) { r.Delivery.Record = strings.Repeat("x", MaxProofBytes) }, false},
	} {
		r := reconciliation()
		c.mutate(&r)
		if r.Outcome == ConfirmedHandoff {
			r.Disposition.Kind = Confirmed
		}
		require.Equal(t, c.want, r.Valid(reconciler), name)
	}
	// Handed off is a positive record, so its order against the holder's end is free.
	r := reconciliation()
	r.Outcome, r.Disposition.Kind, r.Delivery.ReadAt = ConfirmedHandoff, Confirmed, r.HolderStopped.ReadAt.Add(-time.Second)
	require.True(t, r.Valid(reconciler))
}

// FinalState answers only for an outcome that carries its own disposition.
func TestFinalStateNeedsItsDisposition(t *testing.T) {
	assumed := Disposition{Kind: OperatorAssumed, DecisionID: "decision", Quiescence: NodeOffOrIsolated, DecisionHash: Digest{1}}
	nameless := assumed
	nameless.DecisionID = ""
	none, confirmed := Disposition{Kind: NoHandoff}, Disposition{Kind: Confirmed}
	want := map[Outcome]struct {
		disposition Disposition
		state       AttemptState
	}{
		DefinitiveNoSend: {none, NotSent},
		ConfirmedHandoff: {confirmed, HandedOff},
		AssumedHandoff:   {assumed, HandedOff},
	}
	for _, outcome := range []Outcome{DefinitiveNoSend, ConfirmedHandoff, AssumedHandoff, Indeterminate, "", "HANDED-OFF", "IN_FLIGHT"} {
		for _, d := range []Disposition{{}, {Kind: "BOGUS"}, none, confirmed, assumed, nameless} {
			state := AttemptState("")
			if w, ok := want[outcome]; ok && d == w.disposition {
				state = w.state
			}
			require.Equal(t, state, Reconciliation{Outcome: outcome, Disposition: d}.FinalState(), "%q with %+v", outcome, d)
		}
	}
}

// The canonical form is compact JSON in declared order (slice 4A). These
// vectors fix the bytes a signature covers, empty fields included.
func TestRevisedBodiesGoldenVectors(t *testing.T) {
	var attempt = func() string {
		data, err := json.Marshal(Attempt{})
		require.NoError(t, err)
		return string(data)
	}()
	zero := strings.TrimSuffix(strings.Repeat("0,", 32), ",")
	none := `"Disposition":{"Kind":"NONE","DecisionID":"","Quiescence":"","DecisionHash":[` + zero + `]}`
	confirmed := strings.Replace(none, "NONE", "CONFIRMED", 1)
	for _, c := range []struct {
		name, want, sum string
		body            any
	}{
		{"settlement", `{"Attempt":` + attempt + `,"SendHash":[` + zero + `],"Outcome":"NOT_SENT","Rejected":false,"EvidenceHash":[` + zero + `]}`,
			"8b36c5f4b625c859f05aed6284e169edb766642cd90db42cd133c94afb9c661b", Settlement{Outcome: DefinitiveNoSend}},
		{"rejected settlement", `{"Attempt":` + attempt + `,"SendHash":[` + zero + `],"Outcome":"NOT_SENT","Rejected":true,"EvidenceHash":[` + zero + `]}`,
			"4969e0bb592b94283b7d0d9c2bc34890124e202f39d8a632f684cfbe093d16ac", Settlement{Outcome: DefinitiveNoSend, Rejected: true}},
		{"holder status", `{"Attempt":` + attempt + `,"State":"UNKNOWN","Nonce":"",` + none + `}`, "c9a2c06ccf6285a6be8c18dc3040a12f21b2d5a14e7cb7c8070865087342894d", Status{State: Unknown, Disposition: Disposition{Kind: NoHandoff}}},
		{"inspected status", `{"Attempt":` + attempt + `,"State":"UNKNOWN","Nonce":"read",` + none + `}`, "2032539de47c5e1bd23f4cac704b74a843b4ce82bb70b3b9c479c6814a989188", Status{State: Unknown, Nonce: "read", Disposition: Disposition{Kind: NoHandoff}}},
		{"query", `{"Binding":{"Activation":{"Tenant":"","Epoch":0,"Revision":0},"Incarnation":0,"PlacementGroup":0,"PlacementEpoch":0,` +
			`"DMErasureEpoch":0,"CDErasureEpoch":0,"GateSequence":0,"RequestID":"request"},"Nonce":"read"}`,
			"2157c2c9ee4c48a8e3e205c6af845d31acdc6a75852dc286cd1029d45d2cb701", AttemptQuery{Binding: Binding{RequestID: "request"}, Nonce: "read"}},
		{"begin review", `{"Query":{"Binding":{"Activation":{"Tenant":"","Epoch":0,"Revision":0},"Incarnation":0,"PlacementGroup":0,"PlacementEpoch":0,` +
			`"DMErasureEpoch":0,"CDErasureEpoch":0,"GateSequence":0,"RequestID":"request"},"Nonce":"read"},"SendHash":[` + zero + `],"WireHash":[` + zero + `],"Attempts":[` + attempt + `]}`,
			"dd4673d09379692c14bdf20e21d02f93f60e11aceeb62941194410e66c526b8e", BeginReview{Query: AttemptQuery{Binding: Binding{RequestID: "request"}, Nonce: "read"}, Attempts: []Attempt{{}}}},
		{"reconciliation", `{"Attempt":` + attempt + `,"Outcome":"HANDED_OFF","Rejected":false,` +
			`"Delivery":{"Source":"s","Record":"r","ReadAt":"2026-12-18T12:00:01Z"},"HolderStopped":{"Source":"","Record":"","ReadAt":"0001-01-01T00:00:00Z"},` + confirmed + `,"Decision":null}`,
			"d73f0136d37ceb3d936539d4f1813638af8a7052baab4bb0090d2624d5f0947e", Reconciliation{Outcome: ConfirmedHandoff, Disposition: Disposition{Kind: Confirmed},
				Delivery: Proof{Source: "s", Record: "r", ReadAt: time.Date(2026, 12, 18, 12, 0, 1, 0, time.UTC)}}},
	} {
		data, err := json.Marshal(c.body)
		require.NoError(t, err, c.name)
		require.Equal(t, c.want, string(data), c.name)
		sum := sha256.Sum256(data)
		require.Equal(t, c.sum, hex.EncodeToString(sum[:]), c.name)
	}
}
