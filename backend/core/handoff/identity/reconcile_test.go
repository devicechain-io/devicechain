// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	h "github.com/devicechain-io/dc-microservice/handoff"
)

const reconciler = h.WorkloadReconciler

func (f fixture) attempt(holder h.Producer) h.Attempt {
	return h.Attempt{
		Request:        h.ReserveRequest{Binding: f.binding, CommandToken: "cmd", Transport: h.LPWAN, Site: h.SiteLPWAN},
		ReservationID:  "cd34d735-89cb-41b2-89b4-31ea38986401",
		Number:         1,
		Holder:         holder,
		CommandID:      22,
		CreatedAt:      f.now,
		DeviceID:       54,
		DeviceToken:    "device",
		Point:          "point",
		Effect:         control.Effect{Stamp: control.Stamp{Class: control.ClassManual, Writer: "principal:caller"}, Kind: control.KindDirect},
		PayloadHash:    h.Digest{1},
		PreviousStatus: "SENT",
		WinningNonce:   "nonce",
		Admission:      h.Admission{Result: control.OutcomeAdmitted, ObservedAt: f.now, ValidUntil: f.now.Add(time.Second)},
		StartBefore:    f.now.Add(time.Second),
	}
}

var allOperations = []h.Operation{h.OpSeal, h.OpDrained, h.OpDecision, h.OpReserve, h.OpReserved, h.OpBegin,
	h.OpAuthorize, h.OpSettle, h.OpGetAttempt, h.OpStatus, h.OpInspect, h.OpReconcile}

// Every operation has one direction. Walk all of them for every pair, so a
// new one is refused everywhere until it is placed here.
func TestOperationScope(t *testing.T) {
	f := setup(t)
	workloads := []string{dm, cd, lwm, spark, lpwan, pull, reconciler, "user-management", ""}
	transport := func(s string) bool { return s == cd || s == lwm || s == spark || s == lpwan || s == pull }
	for _, op := range append([]h.Operation{"", "OTHER"}, allOperations...) {
		for _, from := range workloads {
			for _, to := range workloads {
				allowed := false
				switch op {
				case h.OpSeal, h.OpDecision:
					allowed = from == dm && to == cd
				case h.OpDrained:
					allowed = from == cd && to == dm
				case h.OpReserve, h.OpBegin, h.OpSettle, h.OpGetAttempt:
					allowed = transport(from) && to == cd
				case h.OpReserved, h.OpAuthorize:
					allowed = from == cd && transport(to)
				case h.OpStatus:
					allowed = from == cd && (transport(to) || to == reconciler)
				case h.OpInspect, h.OpReconcile:
					allowed = from == reconciler && to == cd
				}
				g, _ := f.grant(t, from, to, op)
				_, err := f.issuer.Certify(f.projection(t, g), g, f.now)
				if allowed {
					require.NoError(t, err, "%s %s -> %s", op, from, to)
				} else {
					require.ErrorIs(t, err, ErrWorkload, "%s %s -> %s", op, from, to)
				}
			}
		}
	}
}

// A tenant being purged may close its gate and settle what is outstanding. It
// may start nothing, and any other lifecycle gets nothing at all.
func TestPurgingTenantOnlyCloses(t *testing.T) {
	f := setup(t)
	direction := func(op h.Operation) (string, string) {
		switch op {
		case h.OpSeal, h.OpDecision:
			return dm, cd
		case h.OpDrained:
			return cd, dm
		case h.OpReserved, h.OpAuthorize, h.OpStatus:
			return cd, lpwan
		case h.OpInspect, h.OpReconcile:
			return reconciler, cd
		}
		return lpwan, cd
	}
	for _, op := range allOperations {
		from, to := direction(op)
		g, _ := f.grant(t, from, to, op)
		token := f.projection(t, g)
		for lifecycle, want := range map[Lifecycle]bool{
			TenantActive:  true,
			TenantPurging: op != h.OpReserve && op != h.OpReserved && op != h.OpBegin && op != h.OpAuthorize,
			"":            false,
			"FENCED":      false,
		} {
			g.Lifecycle = lifecycle
			_, err := f.issuer.Certify(token, g, f.now)
			if want {
				require.NoError(t, err, "%s while %q", op, lifecycle)
			} else {
				require.ErrorIs(t, err, ErrWorkload, "%s while %q", op, lifecycle)
			}
		}
	}
}

func TestSettlementRejection(t *testing.T) {
	f := setup(t)
	ctx, _ := f.service(t, lpwan, auth.CommandClaim)
	holder, key := f.grant(t, lpwan, cd, h.OpSettle)
	_, want := f.certify(t, holder)
	want.Attempts, want.SendHash = []h.Attempt{f.attempt(holder.Producer)}, h.Digest{7}
	refused, _ := roundTrip(t, ctx, f, holder, key, h.Settlement{Attempt: want.Attempts[0], SendHash: want.SendHash,
		Outcome: h.DefinitiveNoSend, Rejected: true, EvidenceHash: h.Digest{4}}, want)
	recovery, _ := f.service(t, lpwan, auth.CommandReconcile)
	_, err := Verify(recovery, refused, want, f.now, nil)
	require.ErrorIs(t, err, auth.ErrForbidden, "the recovery authority settles nothing for a holder")
	for _, outcome := range []h.Outcome{h.ConfirmedHandoff, h.Indeterminate, "IN_FLIGHT"} {
		bad := refused
		bad.Body.Outcome = outcome
		_, err := Verify(ctx, resign(t, key, bad), want, f.now, nil)
		require.ErrorIs(t, err, ErrEnvelope, "rejected with %s", outcome)
		_, err = Sign(key, bad.Certificate, bad.Body, f.now, bad.ValidUntil)
		require.ErrorIs(t, err, ErrEnvelope)
	}
	bad := refused
	bad.Body.SendHash, want.SendHash = h.Digest{}, h.Digest{}
	_, err = Verify(ctx, resign(t, key, bad), want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope, "rejected without a send")
}

func TestReconcilerMessages(t *testing.T) {
	f := setup(t)
	ctx, _ := f.service(t, reconciler, auth.CommandReconcile)
	holder, _ := f.grant(t, lpwan, cd, h.OpBegin)
	a := f.attempt(holder.Producer)
	g, key := f.grant(t, reconciler, cd, h.OpInspect)
	_, want := f.certify(t, g)
	query := h.AttemptQuery{Binding: f.binding, Nonce: "2a3b1c6d-85fb-4b36-9d7a-0c5f3b1f9a11"}
	inspect, _ := roundTrip(t, ctx, f, g, key, query, want)
	for _, nonce := range []string{"", "next", f.binding.RequestID, "00000000-0000-0000-0000-000000000000", strings.ToUpper(query.Nonce)} {
		bad := inspect
		bad.Body.Nonce = nonce
		_, err := Verify(ctx, resign(t, key, bad), want, f.now, nil)
		require.ErrorIs(t, err, ErrEnvelope, "query nonce %q", nonce)
	}
	other := want
	other.Binding.GateSequence++
	_, err := Verify(ctx, inspect, other, f.now, nil)
	require.ErrorIs(t, err, ErrBinding)

	g.Operation = h.OpReconcile
	want.Attempts = []h.Attempt{a}
	found := h.Reconciliation{Attempt: a, Disposition: h.Disposition{Kind: h.NoHandoff}, Outcome: h.DefinitiveNoSend, Rejected: true,
		HolderStopped: h.Proof{Source: "node", Record: "containers terminated", ReadAt: f.now.Add(-time.Second)},
		Delivery:      h.Proof{Source: "receipt", Record: "enqueue refused", ReadAt: f.now}}
	report, _ := roundTrip(t, ctx, f, g, key, found, want)
	for name, spoil := range map[string]func(*h.Reconciliation){
		"unknown":          func(r *h.Reconciliation) { r.Outcome = h.Indeterminate },
		"rejected handoff": func(r *h.Reconciliation) { r.Outcome = h.ConfirmedHandoff },
		"one proof":        func(r *h.Reconciliation) { r.Delivery.Record = "" },
		"read too early":   func(r *h.Reconciliation) { r.Delivery.ReadAt = r.HolderStopped.ReadAt },
		"own attempt":      func(r *h.Reconciliation) { r.Attempt.Holder = g.Producer },
		"no holder boot":   func(r *h.Reconciliation) { r.Attempt.Holder.BootID = "" },
		"other site":       func(r *h.Reconciliation) { r.Attempt.Request.Site = h.SiteMQTT },
		"other tenant":     func(r *h.Reconciliation) { r.Attempt.Request.Binding.Activation.Tenant = "other" },
	} {
		bad := report
		spoil(&bad.Body)
		w := want
		w.Attempts = []h.Attempt{bad.Body.Attempt}
		_, err := Verify(ctx, resign(t, key, bad), w, f.now, nil)
		require.ErrorIs(t, err, ErrEnvelope, name)
	}
	// Another attempt than the one in the owner's locked row.
	moved := a
	moved.WinningNonce = "rotated"
	for _, attempts := range [][]h.Attempt{nil, {moved}, {a, a}} {
		w := want
		w.Attempts = attempts
		_, err := Verify(ctx, report, w, f.now, nil)
		require.ErrorIs(t, err, ErrBinding)
	}
	// Neither call accepts another caller's token.
	read, _ := f.service(t, reconciler, auth.DeviceRead)
	sender, _ := f.service(t, lpwan, auth.CommandClaim)
	claims, _ := f.service(t, reconciler, auth.CommandClaim)
	posing, _ := f.service(t, lpwan, auth.CommandReconcile)
	inspectWant := want
	for _, caller := range []struct {
		name string
		err  func() error
	}{
		{"inspect", func() error { _, err := Verify(f.ctx, inspect, inspectWant, f.now, nil); return err }},
		{"reconcile", func() error { _, err := Verify(f.ctx, report, want, f.now, nil); return err }},
		{"inspect read", func() error { _, err := Verify(read, inspect, inspectWant, f.now, nil); return err }},
		{"reconcile read", func() error { _, err := Verify(read, report, want, f.now, nil); return err }},
		{"inspect with the senders' authority", func() error { _, err := Verify(claims, inspect, inspectWant, f.now, nil); return err }},
		{"reconcile with the senders' authority", func() error { _, err := Verify(claims, report, want, f.now, nil); return err }},
		{"inspect under a sender's name", func() error { _, err := Verify(posing, inspect, inspectWant, f.now, nil); return err }},
		{"reconcile under a sender's name", func() error { _, err := Verify(posing, report, want, f.now, nil); return err }},
		{"inspect sender", func() error { _, err := Verify(sender, inspect, inspectWant, f.now, nil); return err }},
		{"reconcile sender", func() error { _, err := Verify(sender, report, want, f.now, nil); return err }},
	} {
		require.ErrorIs(t, caller.err(), auth.ErrForbidden, caller.name)
	}
}

// The review names the begin digest and, in order, every command sent with the
// attempt. It is made for one read and for the reconciler only.
func TestBeginReview(t *testing.T) {
	f := setup(t)
	require.Equal(t, auth.DispatchReconcilerCaller, reconciler)
	holder, _ := f.grant(t, pull, cd, h.OpBegin)
	first := f.attempt(holder.Producer)
	first.Request.Transport, first.Request.Site = h.HTTPPull, h.SiteHTTPPull
	second := first
	second.Request.Binding.RequestID = "5b1e1d64-1640-4000-8800-55efeada196c"
	second.ReservationID, second.CommandID, second.WinningNonce = "77de1d64-1640-4000-8800-55efeada196c", 23, "nonce 2"
	gate, key := f.grant(t, cd, reconciler, h.OpStatus)
	_, want := f.certify(t, gate)
	query := h.AttemptQuery{Binding: f.binding, Nonce: "2a3b1c6d-85fb-4b36-9d7a-0c5f3b1f9a11"}
	want.Query = &query
	review, _ := roundTrip(t, f.ctx, f, gate, key, h.BeginReview{Query: query, SendHash: h.Digest{1}, WireHash: h.Digest{2},
		Attempts: []h.Attempt{second, first}}, want)
	require.Equal(t, []h.Attempt{second, first}, review.Body.Attempts, "the signed order")
	// A well-formed pull response of n commands, the queried one first.
	response := func(n int) []h.Attempt {
		list := []h.Attempt{first}
		for i := 1; i < n; i++ {
			a := first
			a.Request.Binding.RequestID, a.ReservationID = uuid.NewString(), uuid.NewString()
			a.CommandID, a.WinningNonce = first.CommandID+uint(i), uuid.NewString()
			list = append(list, a)
		}
		return list
	}
	roundTrip(t, f.ctx, f, gate, key, h.BeginReview{Query: query, SendHash: h.Digest{1}, WireHash: h.Digest{2}, Attempts: response(h.MaxPullBatch)}, want)
	for name, spoil := range map[string]func(*h.BeginReview){
		"no begin":         func(r *h.BeginReview) { r.SendHash = h.Digest{} },
		"no bytes":         func(r *h.BeginReview) { r.WireHash = h.Digest{} },
		"no attempts":      func(r *h.BeginReview) { r.Attempts = nil },
		"another attempt":  func(r *h.BeginReview) { r.Attempts = r.Attempts[:1] },
		"a member twice":   func(r *h.BeginReview) { r.Attempts = []h.Attempt{first, first} },
		"too many":         func(r *h.BeginReview) { r.Attempts = response(h.MaxPullBatch + 1) },
		"two holders":      func(r *h.BeginReview) { r.Attempts[0].Holder.BootID = "other" },
		"two devices":      func(r *h.BeginReview) { r.Attempts[0].DeviceID++ },
		"two tenants":      func(r *h.BeginReview) { r.Attempts[0].Request.Binding.Activation.Tenant = "other" },
		"no nonce":         func(r *h.BeginReview) { r.Query.Nonce = "" },
		"not a read nonce": func(r *h.BeginReview) { r.Query.Nonce = "next" },
	} {
		bad := review
		bad.Body.Attempts = []h.Attempt{second, first}
		spoil(&bad.Body)
		w, q := want, bad.Body.Query
		w.Query = &q
		_, err := Verify(f.ctx, resign(t, key, bad), w, f.now, nil)
		require.ErrorIs(t, err, ErrEnvelope, name)
	}
	later := query
	later.Nonce = "f0e1d2c3-85fb-4b36-9d7a-0c5f3b1f9a11"
	for _, q := range []*h.AttemptQuery{nil, &later} {
		w := want
		w.Query = q
		_, err := Verify(f.ctx, review, w, f.now, nil)
		require.ErrorIs(t, err, ErrBinding, "an answer to another read")
	}
	// Only a pull response carries several commands, and no holder gets a review.
	adapter, _ := f.grant(t, lpwan, cd, h.OpBegin)
	batch := review
	batch.Body.Attempts = []h.Attempt{f.attempt(adapter.Producer), f.attempt(adapter.Producer)}
	batch.Body.Attempts[1].Request.Binding.RequestID, batch.Body.Attempts[1].ReservationID = second.Request.Binding.RequestID, second.ReservationID
	batch.Body.Attempts[1].CommandID, batch.Body.Attempts[1].WinningNonce = 23, "nonce 2"
	_, err := Verify(f.ctx, resign(t, key, batch), want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope)
	gate.Audience = pull
	cert, _ := f.certify(t, gate)
	_, err = Sign(key, cert, review.Body, f.now, cert.ValidUntil)
	require.ErrorIs(t, err, ErrEnvelope)
}

// A status must be made for exactly this reader and this read. The nonce is
// present only when it answers a query.
func TestStatusNonce(t *testing.T) {
	f := setup(t)
	holder, _ := f.grant(t, lpwan, cd, h.OpBegin)
	a := f.attempt(holder.Producer)
	gate, key := f.grant(t, cd, reconciler, h.OpStatus)
	_, want := f.certify(t, gate)
	query := h.AttemptQuery{Binding: f.binding, Nonce: "2a3b1c6d-85fb-4b36-9d7a-0c5f3b1f9a11"}
	want.Query = &query
	status, _ := roundTrip(t, f.ctx, f, gate, key, h.Status{Attempt: a, Disposition: h.Disposition{Kind: h.NoHandoff}, State: h.Unknown, Nonce: query.Nonce}, want)
	for nonce, refusal := range map[string]error{
		"":                                     ErrBinding,
		"next":                                 ErrEnvelope,
		"f0e1d2c3-85fb-4b36-9d7a-0c5f3b1f9a11": ErrBinding,
		f.binding.RequestID:                    ErrEnvelope,
	} {
		bad := status
		bad.Body.Nonce = nonce
		_, err := Verify(f.ctx, resign(t, key, bad), want, f.now, nil)
		require.ErrorIs(t, err, refusal, "answer nonce %q", nonce)
	}
	bad := status
	bad.Body.Attempt.Holder.KeyID = ""
	_, err := Verify(f.ctx, resign(t, key, bad), want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope, "an answer that names no holder process")
	// The reply to a reconciliation answers no query.
	want.Query, want.Holder = nil, holder.Producer
	_, err = Verify(f.ctx, status, want, f.now, nil)
	require.ErrorIs(t, err, ErrBinding)
	reply, _ := roundTrip(t, f.ctx, f, gate, key, h.Status{Attempt: a, Disposition: h.Disposition{Kind: h.NoHandoff}, State: h.NotSent}, want)
	want.Holder.BootID = "other"
	_, err = Verify(f.ctx, reply, want, f.now, nil)
	require.ErrorIs(t, err, ErrBinding)

	// A holder's own status never carries one.
	gate, key = f.grant(t, cd, lpwan, h.OpStatus)
	_, want = f.certify(t, gate)
	want.Holder = holder.Producer
	own, _ := roundTrip(t, f.ctx, f, gate, key, h.Status{Attempt: a, Disposition: h.Disposition{Kind: h.NoHandoff}, State: h.Unknown}, want)
	own.Body.Nonce = query.Nonce
	want.Query = &query
	_, err = Verify(f.ctx, resign(t, key, own), want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope)
}

// Only a placement has a claim token, and a membership change moves only the
// coverage epoch. This verifier cannot tell which one a decision is.
func TestCommittedCoordinates(t *testing.T) {
	f := setup(t)
	g, key := f.grant(t, dm, cd, h.OpDecision)
	_, want := f.certify(t, g)
	want.Intent, want.SealHash, want.DrainedHash = intent(f), h.Digest{1}, h.Digest{2}
	d := h.Decision{Intent: want.Intent, SealHash: want.SealHash, DrainedHash: want.DrainedHash, Kind: h.Committed, CoverageEpoch: 1}
	e, _ := roundTrip(t, f.ctx, f, g, key, d, want)
	for name, spoil := range map[string]func(*h.Decision){
		"no coordinates":      func(d *h.Decision) { d.CoverageEpoch = 0 },
		"negative generation": func(d *h.Decision) { d.Generation = -1 },
		"negative coverage":   func(d *h.Decision) { d.Generation, d.CoverageEpoch = 5, -1 },
		"no drain":            func(d *h.Decision) { d.DrainedHash = h.Digest{} },
	} {
		bad := e
		spoil(&bad.Body)
		_, err := Verify(f.ctx, resign(t, key, bad), want, f.now, nil)
		require.ErrorIs(t, err, ErrEnvelope, name)
	}
}
