// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var testReconciler = h.Producer{Workload: h.WorkloadReconciler, BootID: "reconciler"}

func reconciled(a h.Attempt, outcome h.Outcome) h.Envelope[h.Reconciliation] {
	read := time.Now().UTC().Truncate(time.Microsecond)
	disposition := h.Disposition{Kind: h.NoHandoff}
	if outcome == h.ConfirmedHandoff {
		disposition.Kind = h.Confirmed
	}
	return h.Envelope[h.Reconciliation]{Certificate: h.Certification{Producer: testReconciler}, ValidUntil: read.Add(time.Minute),
		Body: h.Reconciliation{Attempt: a, Outcome: outcome, Disposition: disposition, HolderStopped: h.Proof{Source: "pod", Record: "gone", ReadAt: read},
			Delivery: h.Proof{Source: "broker", Record: "log", ReadAt: read.Add(time.Microsecond)}}}
}

// adapterSend hands the command to the broker, then begins an adapter's send.
func (f *dispatchFixture) adapterSend(t *testing.T, transport h.Transport, site h.Site) h.Envelope[h.Send] {
	t.Helper()
	broker := f.reserve(t)
	_, err := f.BeginSend(f.ctx, broker)
	require.NoError(t, err)
	f.settle(t, broker, h.ConfirmedHandoff, testDigest(broker))
	f.at(transport, site)
	f.request.Body.Binding.RequestID = uuid.NewString()
	f.request.Body.PreviousNonce = broker.Body.Attempts[0].WinningNonce
	send := f.reserve(t)
	_, err = f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	return send
}

func (f *dispatchFixture) refuse(t *testing.T, send h.Envelope[h.Send]) {
	t.Helper()
	status, err := f.SettleDispatch(f.ctx, h.Envelope[h.Settlement]{Certificate: send.Certificate, Body: h.Settlement{
		Attempt: send.Body.Attempts[0], SendHash: testDigest(send), Outcome: h.DefinitiveNoSend, Rejected: true, EvidenceHash: h.Digest{1}}})
	require.NoError(t, err)
	require.Equal(t, h.NotSent, status.Body.State)
}

// A server that refused the command will refuse it again, so it waits for its
// failure answer, and nothing dispatches it in the meantime.
func TestDispatchRejectedSendWaitsForItsAnswer(t *testing.T) {
	for _, by := range []string{"holder", "reconciler"} {
		for _, answered := range []bool{true, false} {
			t.Run(by+map[bool]string{true: "/answer", false: "/timeout"}[answered], func(t *testing.T) {
				f := newDispatchFixture(t)
				send := f.adapterSend(t, h.LPWAN, h.SiteLPWAN)
				a := send.Body.Attempts[0]
				if by == "holder" {
					f.refuse(t, send)
				} else {
					found := reconciled(a, h.DefinitiveNoSend)
					found.Body.Rejected = true
					_, err := f.ReconcileAttempt(f.ctx, found)
					require.NoError(t, err)
				}
				f.lapse(t, a.CommandID)
				stays := func(after string) {
					t.Helper()
					got := loadOrFail(t, f.API, f.ctx, a.CommandID)
					require.Equal(t, CommandSent.String(), got.Status, after)
					require.Equal(t, a.WinningNonce, got.DispatchNonce.String, after)
				}
				stays("the refusal")
				found, _, err := f.API.StrandedSentCommands(f.ctx, StrandedCursor{}, time.Now(), 10)
				require.NoError(t, err)
				require.Empty(t, found)
				_, moved, err := f.API.ParkClaim(f.ctx, a.Request.CommandToken, a.WinningNonce)
				require.NoError(t, err)
				require.False(t, moved)
				stays("a park")
				f.request.Body.PreviousNonce = a.WinningNonce
				for site, transport := range map[h.Site]h.Transport{h.SiteMQTT: h.MQTT, h.SiteLPWAN: h.LPWAN} {
					f.at(transport, site)
					f.request.Body.Binding.RequestID = uuid.NewString()
					_, err = f.ReserveDispatch(f.ctx, f.request)
					require.ErrorIs(t, err, errControlDeferred)
				}
				stays("new reservations")
				_, err = f.Seal(f.ctx, f.seal)
				require.NoError(t, err, "a refused send is discharged")
				stays("a seal")
				if answered {
					_, err = f.API.MarkResponse(f.ctx, a.Request.CommandToken, a.DeviceToken, a.WinningNonce, false, ReachUnsent, nil, new("refused"))
					require.NoError(t, err)
					require.Equal(t, CommandFailed.String(), loadOrFail(t, f.API, f.ctx, a.CommandID).Status)
					return
				}
				require.NoError(t, f.db.Model(&Command{}).Where("id = ?", a.CommandID).UpdateColumn("expires_at", time.Now().Add(-time.Second)).Error)
				_, _, err = f.API.ExpireStale(f.ctx, time.Now())
				require.NoError(t, err)
				require.Equal(t, CommandTimeout.String(), loadOrFail(t, f.API, f.ctx, a.CommandID).Status)
			})
		}
	}
}

// The pull names every command of a device, so each called-off one must end.
func TestDispatchCancelledBatchStopsEveryHandOut(t *testing.T) {
	f := newDispatchFixture(t)
	enqueueFor(t, f.API, f.ctx, "second", "pump")
	tokens := []string{"command", "second"}
	batch := f.inBatch(t, tokens...)
	_, err := f.API.CancelCommandBatch(f.ctx, batch)
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&Command{}).Where("token IN ?", tokens).UpdateColumn("status", CommandSent.String()).Error)
	_, err = f.API.stopCancelledBatchCommand(f.ctx, "device_token = ?", []any{"pump"})
	require.NoError(t, err)
	for _, token := range tokens {
		assertStatus(t, f.API, f.ctx, token, CommandCancelled)
	}
}

// rejectedAndAnswered runs an adapter's two reports in either order. Every
// adapter settles first today, but its answer travels separately.
func (f *dispatchFixture) rejectedAndAnswered(t *testing.T, transport h.Transport, site h.Site, answerFirst bool) {
	t.Helper()
	send := f.adapterSend(t, transport, site)
	a := send.Body.Attempts[0]
	counts := func(want int64) {
		t.Helper()
		var n int64
		require.NoError(t, unresolved(f.db, "acme").Count(&n).Error)
		require.Equal(t, want, n)
	}
	holds := func(want CommandStatus) {
		t.Helper()
		got := loadOrFail(t, f.API, f.ctx, a.CommandID)
		require.Equal(t, want.String(), got.Status)
		require.Equal(t, a.WinningNonce, got.DispatchNonce.String)
	}
	answer := func() {
		t.Helper()
		_, err := f.API.MarkResponse(f.ctx, a.Request.CommandToken, a.DeviceToken, a.WinningNonce, false, ReachUnsent, nil, new("refused by the server"))
		require.NoError(t, err)
		holds(CommandFailed)
	}
	counts(1)
	if answerFirst {
		answer()
		counts(1) // Only the holder's report discharges the attempt.
		f.refuse(t, send)
	} else {
		f.refuse(t, send)
		holds(CommandSent)
		counts(0)
		answer()
	}
	counts(0)
	holds(CommandFailed)
	got := loadOrFail(t, f.API, f.ctx, a.CommandID)
	require.Equal(t, OutcomeNotDelivered.String(), got.Outcome.String)
	require.Equal(t, "refused by the server", got.Error.String)
	_, err := f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
}

func TestDispatchRejectedThenAnswered(t *testing.T) {
	for site, transport := range map[h.Site]h.Transport{h.SiteLPWAN: h.LPWAN, h.SiteLwM2MLive: h.LwM2M, h.SiteSparkplugLive: h.Sparkplug} {
		for _, answerFirst := range []bool{false, true} {
			t.Run(fmt.Sprint(site, "/answerFirst=", answerFirst), func(t *testing.T) {
				f := newDispatchFixture(t)
				// Not even for a moment.
				require.NoError(t, f.db.Exec(`CREATE TRIGGER requeued BEFORE UPDATE ON commands WHEN NEW.status IN ('QUEUED','HELD','PARKED')
 BEGIN SELECT RAISE(ABORT, 'returned to the queue'); END`).Error)
				f.rejectedAndAnswered(t, transport, site, answerFirst)
			})
		}
	}
}

func TestDispatchRejectionNeedsItsSend(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	report := h.Envelope[h.Settlement]{Certificate: send.Certificate,
		Body: h.Settlement{Attempt: send.Body.Attempts[0], Outcome: h.DefinitiveNoSend, Rejected: true, EvidenceHash: h.Digest{1}}}
	refused := func(why string) {
		t.Helper()
		_, err := f.SettleDispatch(f.ctx, report)
		require.ErrorIs(t, err, errControlDeferred, why)
	}
	refused("no send named")
	report.Body.SendHash = testDigest(send)
	refused("never begun")
	_, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	for _, outcome := range []h.Outcome{h.ConfirmedHandoff, h.Indeterminate, "", "IN_FLIGHT"} {
		report.Body.Outcome = outcome
		refused("rejected with " + string(outcome))
	}
	report.Body.Outcome, report.Body.SendHash = h.DefinitiveNoSend, h.Digest{9}
	refused("another send")
	var r dispatchReservation
	require.NoError(t, f.db.Take(&r).Error)
	require.Equal(t, h.InFlight, r.State)
}

// Only the holder settles. Another process goes through the reconciler, even
// one whose evidence the authority would accept.
func TestDispatchOnlyTheHolderSettles(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	_, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	report := h.Envelope[h.Settlement]{Certificate: send.Certificate, Body: h.Settlement{
		Attempt: send.Body.Attempts[0], SendHash: testDigest(send), Outcome: h.ConfirmedHandoff, EvidenceHash: h.Digest{1}}}
	for _, p := range []h.Producer{{Workload: "command-delivery", BootID: "replacement"}, testReconciler} {
		report.Certificate.Producer = p
		_, err = f.SettleDispatch(f.ctx, report)
		require.ErrorIs(t, err, errControlDeferred)
	}
	f.settle(t, send, h.Indeterminate, testDigest(send))
	report.Certificate = send.Certificate
	_, err = f.SettleDispatch(f.ctx, report)
	require.ErrorIs(t, err, errControlDeferred)
}

func TestDispatchInspectAttempt(t *testing.T) {
	f := newDispatchFixture(t)
	a := f.reserve(t).Body.Attempts[0]
	q := h.Envelope[h.AttemptQuery]{Certificate: h.Certification{Producer: testReconciler},
		Body: h.AttemptQuery{Binding: a.Request.Binding, Nonce: uuid.NewString()}}
	status, err := f.InspectAttempt(f.ctx, q)
	require.NoError(t, err)
	require.Equal(t, h.Status{Attempt: a, State: h.Reserved, Nonce: q.Body.Nonce, Disposition: h.Disposition{Kind: h.NoHandoff}}, status.Body)
	to, _ := f.signedTo.Load(h.OpStatus)
	require.Equal(t, testReconciler, to)
	// A holder's own lookup carries no nonce.
	own, err := f.GetDispatchAttempt(f.ctx, h.Envelope[h.Binding]{Certificate: f.request.Certificate, Body: a.Request.Binding})
	require.NoError(t, err)
	require.Empty(t, own.Body.Nonce)
	for name, spoil := range map[string]func(*h.Envelope[h.AttemptQuery]){
		"holder":   func(q *h.Envelope[h.AttemptQuery]) { q.Certificate = f.request.Certificate },
		"no nonce": func(q *h.Envelope[h.AttemptQuery]) { q.Body.Nonce = "" },
		"reused":   func(q *h.Envelope[h.AttemptQuery]) { q.Body.Nonce = q.Body.Binding.RequestID },
		"absent":   func(q *h.Envelope[h.AttemptQuery]) { q.Body.Binding.RequestID = uuid.NewString() },
		"tenant":   func(q *h.Envelope[h.AttemptQuery]) { q.Body.Binding.Activation.Tenant = "other" },
	} {
		bad := q
		spoil(&bad)
		_, err := f.InspectAttempt(f.ctx, bad)
		require.ErrorIs(t, err, errControlDeferred, name)
	}
	f.deny = true
	_, err = f.InspectAttempt(f.ctx, q)
	require.ErrorIs(t, err, errControlDeferred)
}

func TestDispatchReconcileAttempt(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	a := send.Body.Attempts[0]
	found := reconciled(a, h.DefinitiveNoSend)
	refused := func(in h.Envelope[h.Reconciliation], why string) {
		t.Helper()
		_, err := f.ReconcileAttempt(f.ctx, in)
		require.ErrorIs(t, err, errControlDeferred, why)
	}
	refused(found, "an attempt that never began is CD's to revoke")
	_, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	for name, spoil := range map[string]func(*h.Envelope[h.Reconciliation]){
		"replacement of the holder": func(in *h.Envelope[h.Reconciliation]) { in.Certificate.Producer = a.Holder },
		"indeterminate":             func(in *h.Envelope[h.Reconciliation]) { in.Body.Outcome = h.Indeterminate },
		"absence read too early":    func(in *h.Envelope[h.Reconciliation]) { in.Body.Delivery.ReadAt = in.Body.HolderStopped.ReadAt },
		"another attempt":           func(in *h.Envelope[h.Reconciliation]) { in.Body.Attempt.WinningNonce = "other" },
	} {
		bad := found
		spoil(&bad)
		refused(bad, name)
	}
	f.proof = errors.New("not judged")
	refused(found, "evidence the authority cannot judge")
	var receipts int64
	require.NoError(t, f.db.Model(&handoffReceipt{}).Where("phase = ?", h.OpReconcile).Count(&receipts).Error)
	require.Zero(t, receipts)
	require.Equal(t, CommandSent.String(), loadOrFail(t, f.API, f.ctx, a.CommandID).Status)
	f.proof = nil
	for range 2 {
		status, err := f.ReconcileAttempt(f.ctx, found)
		require.NoError(t, err)
		require.Equal(t, h.Status{Attempt: a, State: h.NotSent, Disposition: h.Disposition{Kind: h.NoHandoff}}, status.Body)
		to, _ := f.signedTo.Load(h.OpStatus)
		require.Equal(t, testReconciler, to)
	}
	require.Equal(t, CommandQueued.String(), loadOrFail(t, f.API, f.ctx, a.CommandID).Status)
	refused(reconciled(a, h.ConfirmedHandoff), "a second outcome")
	late := h.Envelope[h.Settlement]{Certificate: send.Certificate, Body: h.Settlement{
		Attempt: a, SendHash: testDigest(send), Outcome: h.ConfirmedHandoff, EvidenceHash: h.Digest{1}}}
	_, err = f.SettleDispatch(f.ctx, late)
	require.ErrorIs(t, err, errControlDeferred)

	// An attempt the holder already settled is not the reconciler's.
	f = newDispatchFixture(t)
	send = f.reserve(t)
	_, err = f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	f.settle(t, send, h.ConfirmedHandoff, testDigest(send))
	refused(reconciled(send.Body.Attempts[0], h.DefinitiveNoSend), "already handed off")
}

// The review is the stored begin: the digest every later proof names, and each
// command of a pull response in the order the holder signed.
func TestDispatchReviewBegin(t *testing.T) {
	f := newDispatchFixture(t)
	other := enqueueFor(t, f.API, f.ctx, "second", "pump")
	f.at(h.HTTPPull, h.SiteHTTPPull)
	send := f.reserve(t)
	first := send.Body.Attempts[0]
	f.request.Body.CommandToken, f.request.Body.Binding.RequestID = other.Token, uuid.NewString()
	second := f.reserve(t).Body.Attempts[0]
	send.Body.Attempts = []h.Attempt{second, first}
	query := func(a h.Attempt) h.Envelope[h.AttemptQuery] {
		return h.Envelope[h.AttemptQuery]{Certificate: h.Certification{Producer: testReconciler},
			Body: h.AttemptQuery{Binding: a.Request.Binding, Nonce: uuid.NewString()}}
	}
	refused := func(q h.Envelope[h.AttemptQuery], why string) {
		t.Helper()
		_, err := f.ReviewBegin(f.ctx, q)
		require.ErrorIs(t, err, errControlDeferred, why)
	}
	refused(query(first), "an attempt that never began")
	_, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	for _, a := range []h.Attempt{first, second} {
		q := query(a)
		review, err := f.ReviewBegin(f.ctx, q)
		require.NoError(t, err)
		require.Equal(t, h.BeginReview{Query: q.Body, SendHash: testDigest(send), WireHash: send.Body.WireHash, Attempts: send.Body.Attempts}, review.Body)
	}
	to, _ := f.signedTo.Load(h.OpStatus)
	require.Equal(t, testReconciler, to)
	for name, spoil := range map[string]func(*h.Envelope[h.AttemptQuery]){
		"holder":   func(q *h.Envelope[h.AttemptQuery]) { q.Certificate = send.Certificate },
		"no nonce": func(q *h.Envelope[h.AttemptQuery]) { q.Body.Nonce = "" },
		"absent":   func(q *h.Envelope[h.AttemptQuery]) { q.Body.Binding.RequestID = uuid.NewString() },
		"tenant":   func(q *h.Envelope[h.AttemptQuery]) { q.Body.Binding.Activation.Tenant = "other" },
	} {
		bad := query(first)
		spoil(&bad)
		refused(bad, name)
	}
	f.deny = true
	refused(query(first), "unauthenticated")
	f.deny = false

	// A receipt that is not this row's begin is no evidence.
	row := f.db.Model(&dispatchReservation{}).Where("request_id = ?", first.Request.Binding.RequestID)
	require.NoError(t, row.Session(&gorm.Session{}).Update("send_hash", make([]byte, 32)).Error)
	refused(query(first), "another digest")
	hash := testDigest(send)
	require.NoError(t, row.Session(&gorm.Session{}).Update("send_hash", hash[:]).Error)
	_, err = f.ReviewBegin(f.ctx, query(first))
	require.NoError(t, err)
	altered := first
	altered.WinningNonce = "another"
	for _, members := range [][]h.Attempt{{second}, {second, altered}} {
		wrong := send
		wrong.Body.Attempts = members
		data, err := json.Marshal(wrong)
		require.NoError(t, err)
		require.NoError(t, f.db.Model(&handoffReceipt{}).Where("request_id = ? AND phase = ?", first.Request.Binding.RequestID, h.OpBegin).Update("envelope", string(data)).Error)
		refused(query(first), "a begin that does not cover it")
	}
	_, err = f.ReviewBegin(f.ctx, query(second))
	require.NoError(t, err)
}

// An assumed handoff has no stored disposition yet. Accepting one would report
// it as confirmed, so even a well-formed, approved one changes nothing.
func TestDispatchRefusesAnOperatorDecision(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	a := send.Body.Attempts[0]
	a.Holder.PodUID = "pod"
	require.NoError(t, f.db.Model(&dispatchReservation{}).Where("command_id = ?", a.CommandID).Select("attempt").Updates(dispatchReservation{Attempt: a}).Error)
	send.Body.Attempts[0], send.Certificate.Producer = a, a.Holder
	_, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	found := reconciled(a, h.AssumedHandoff)
	found.Body.HolderStopped, found.Body.Delivery = h.Proof{}, h.Proof{}
	found.Body.Disposition = h.Disposition{Kind: h.OperatorAssumed, DecisionID: "decision", Quiescence: h.NodeOffOrIsolated, DecisionHash: h.Digest{1}}
	found.Body.Decision = &h.SignedOperatorDecision{Signature: "signed", Body: h.OperatorDecision{DecisionID: "decision", Attempt: a,
		SendHash: testDigest(send), Quiescence: h.NodeOffOrIsolated, Actor: "person", Reason: "isolated", Incident: "INC-9", EvidenceChecked: "none"}}
	require.True(t, found.Body.Valid(testReconciler))
	_, err = f.ReconcileAttempt(f.ctx, found)
	require.ErrorIs(t, err, errControlDeferred)
	require.ErrorContains(t, err, "operator decision")
	var r dispatchReservation
	require.NoError(t, f.db.Take(&r).Error)
	require.Equal(t, h.InFlight, r.State)
}

// unresolvedRows stores copies of a real attempt in each state, at two gate
// sequences, and returns the ones a reconciler must see, oldest gate first.
func (f *dispatchFixture) unresolvedRows(t *testing.T) []h.Binding {
	t.Helper()
	f.reserve(t)
	var row dispatchReservation
	require.NoError(t, f.db.Take(&row).Error)
	add := func(n int, sequence int64, state h.AttemptState) h.Binding {
		r := row
		r.RequestID = fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
		r.ReservationID, r.WinningNonce = uuid.NewString(), uuid.NewString()
		r.CommandID, r.Sequence, r.State = row.CommandID+uint(n), sequence, state
		r.Attempt.Request.Binding.RequestID, r.Attempt.Request.Binding.GateSequence = r.RequestID, sequence
		require.NoError(t, f.db.Create(&r).Error)
		return r.Attempt.Request.Binding
	}
	newer := add(1, 2, h.InFlight)
	second := add(3, 1, h.InFlight)
	first := add(2, 1, h.Unknown)
	add(4, 1, h.NotSent)
	add(5, 1, h.HandedOff)
	return []h.Binding{first, second, newer}
}

// listAll reads every page at the limit, with a fresh request ID for each.
func (f *dispatchFixture) listAll(t *testing.T, limit int) []h.Binding {
	t.Helper()
	var found []h.Binding
	q := h.Envelope[h.ListUnresolvedRequest]{Certificate: h.Certification{Producer: testReconciler}, Body: h.ListUnresolvedRequest{Limit: limit}}
	for range 10 {
		q.Body.Binding = f.gate.binding(uuid.NewString())
		page, err := f.ListUnresolvedAttempts(f.ctx, q)
		require.NoError(t, err)
		require.True(t, page.Body.Answers(q.Body))
		found = append(found, page.Body.References...)
		if q.Body.Cursor = page.Body.NextCursor; q.Body.Cursor == "" {
			return found
		}
	}
	t.Fatal("the pages never ended")
	return nil
}

func TestDispatchListUnresolvedAttempts(t *testing.T) {
	f := newDispatchFixture(t)
	want := f.unresolvedRows(t)
	for _, limit := range []int{1, 2, 3, h.MaxUnresolvedAttempts} {
		require.Equal(t, want, f.listAll(t, limit), "limit %d", limit)
	}
	to, _ := f.signedTo.Load(h.OpStatus)
	require.Equal(t, testReconciler, to)

	q := h.Envelope[h.ListUnresolvedRequest]{Certificate: h.Certification{Producer: testReconciler},
		Body: h.ListUnresolvedRequest{Binding: f.gate.binding(uuid.NewString()), Limit: 1}}
	cursor := func(c unresolvedCursor) string {
		s, err := c.encode()
		require.NoError(t, err)
		return s
	}
	at := unresolvedCursor{Tenant: "acme", Incarnation: 1, Sequence: 1, RequestID: want[0].RequestID}
	q.Body.Cursor = cursor(at)
	page, err := f.ListUnresolvedAttempts(f.ctx, q)
	require.NoError(t, err)
	require.Equal(t, want[1:2], page.Body.References)
	tenant, incarnation, noID, nilID, urn, upper := at, at, at, at, at, at
	tenant.Tenant, incarnation.Incarnation, noID.RequestID = "other", 2, "x"
	nilID.RequestID, urn.RequestID, upper.RequestID = uuid.Nil.String(), "urn:uuid:"+at.RequestID, "ABCDEF00-0000-4000-8000-000000000001"
	for name, spoil := range map[string]func(*h.Envelope[h.ListUnresolvedRequest]){
		"holder":             func(q *h.Envelope[h.ListUnresolvedRequest]) { q.Certificate = f.request.Certificate },
		"no limit":           func(q *h.Envelope[h.ListUnresolvedRequest]) { q.Body.Limit = 0 },
		"tenant":             func(q *h.Envelope[h.ListUnresolvedRequest]) { q.Body.Binding.Activation.Tenant = "other" },
		"cursor tenant":      func(q *h.Envelope[h.ListUnresolvedRequest]) { q.Body.Cursor = cursor(tenant) },
		"cursor incarnation": func(q *h.Envelope[h.ListUnresolvedRequest]) { q.Body.Cursor = cursor(incarnation) },
		"cursor request":     func(q *h.Envelope[h.ListUnresolvedRequest]) { q.Body.Cursor = cursor(noID) },
		"cursor nil":         func(q *h.Envelope[h.ListUnresolvedRequest]) { q.Body.Cursor = cursor(nilID) },
		"cursor urn":         func(q *h.Envelope[h.ListUnresolvedRequest]) { q.Body.Cursor = cursor(urn) },
		"cursor upper":       func(q *h.Envelope[h.ListUnresolvedRequest]) { q.Body.Cursor = cursor(upper) },
		"cursor noise":       func(q *h.Envelope[h.ListUnresolvedRequest]) { q.Body.Cursor = "not a cursor" },
	} {
		bad := q
		spoil(&bad)
		_, err := f.ListUnresolvedAttempts(f.ctx, bad)
		require.ErrorIs(t, err, errControlDeferred, name)
	}
	f.deny = true
	_, err = f.ListUnresolvedAttempts(f.ctx, q)
	require.ErrorIs(t, err, errControlDeferred)
	f.deny = false
	require.NoError(t, f.db.Exec("ALTER TABLE command_dispatch_reservations RENAME COLUMN request_id TO moved").Error)
	_, err = f.ListUnresolvedAttempts(f.ctx, q)
	require.ErrorIs(t, err, errControlDeferred, "a storage error carries the refusal")
}

// Request IDs are random, so on an OPEN gate an attempt can begin behind the
// cursor and the pass misses it. The next pass, from an empty cursor, finds it.
// A SEALED gate lets nothing begin, so there one pass is complete.
func TestDispatchListIsCompleteOnlyOnASealedGate(t *testing.T) {
	f := newDispatchFixture(t)
	later := enqueueFor(t, f.API, f.ctx, "later", "pump")
	id := func(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }
	f.request.Body.Binding.RequestID = id(1)
	first := f.reserve(t)
	f.request.Body.Binding.RequestID, f.request.Body.CommandToken = id(2), later.Token
	second := f.reserve(t)
	var row dispatchReservation
	require.NoError(t, f.db.Take(&row).Error)
	for n := 5; n <= 6; n++ {
		r := row
		r.RequestID, r.ReservationID, r.WinningNonce = id(n), uuid.NewString(), uuid.NewString()
		r.CommandID, r.State, r.Attempt.Request.Binding.RequestID = row.CommandID+uint(n), h.InFlight, id(n)
		require.NoError(t, f.db.Create(&r).Error)
	}
	ids := func(list []h.Binding) (out []string) {
		for _, b := range list {
			out = append(out, b.RequestID)
		}
		return out
	}
	page := func(cursor string) h.ListUnresolvedReply {
		out, err := f.ListUnresolvedAttempts(f.ctx, h.Envelope[h.ListUnresolvedRequest]{Certificate: h.Certification{Producer: testReconciler},
			Body: h.ListUnresolvedRequest{Binding: f.gate.binding(uuid.NewString()), Cursor: cursor, Limit: 1}})
		require.NoError(t, err)
		return out.Body
	}
	open := page("")
	require.Equal(t, []string{id(5)}, ids(open.References))
	_, err := f.BeginSend(f.ctx, first)
	require.NoError(t, err)
	end := page(open.NextCursor)
	require.Equal(t, []string{id(6)}, ids(end.References))
	require.Empty(t, end.NextCursor, "this pass ended without the attempt that began behind it")
	require.Equal(t, []string{id(1), id(5), id(6)}, ids(f.listAll(t, 1)), "the next pass starts again and finds it")

	// Sealed between two pages: the remaining reservation can no longer begin.
	_, err = f.Seal(f.ctx, f.seal)
	require.ErrorIs(t, err, ErrDrainPending)
	sealed := page("")
	require.Equal(t, []string{id(1)}, ids(sealed.References))
	_, err = f.BeginSend(f.ctx, second)
	require.ErrorIs(t, err, errControlDeferred)
	f.request.Body.Binding.RequestID = id(3)
	_, err = f.ReserveDispatch(f.ctx, f.request)
	require.ErrorIs(t, err, errControlDeferred)
	var rest []string
	for sealed.NextCursor != "" {
		sealed = page(sealed.NextCursor)
		rest = append(rest, ids(sealed.References)...)
	}
	require.Equal(t, []string{id(5), id(6)}, rest)
	require.Equal(t, []string{id(1), id(5), id(6)}, ids(f.listAll(t, 2)))
}

// The authority compares a message with CD's own rows. An expectation copied
// from the message would agree with any forgery.
func TestDispatchExpectsStoredValues(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	a := send.Body.Attempts[0]
	first := f.wanted(t, h.OpReserve)
	require.Equal(t, DispatchExpected{Workload: "command-delivery", Binding: a.Request.Binding}, first)
	f.reserve(t)
	require.NotNil(t, f.wanted(t, h.OpReserve).Prior, "a replay names the stored receipt")
	forged := send
	forged.Body.Attempts = []h.Attempt{a}
	forged.Body.Attempts[0].PayloadHash[0]++
	_, err := f.BeginSend(f.ctx, forged)
	require.ErrorIs(t, err, errControlDeferred)
	want := f.wanted(t, h.OpBegin)
	require.Equal(t, []h.Attempt{a}, want.Attempts)
	require.Equal(t, a.Holder, want.Producer)
	_, err = f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	f.settle(t, send, h.ConfirmedHandoff, testDigest(send))
	want = f.wanted(t, h.OpSettle)
	require.Equal(t, testDigest(send), want.SendHash)
	require.Equal(t, a.Holder, want.Producer)
	drain, err := f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
	other := f.decision(h.Committed)
	other.Body.Intent.ScopeHash[0]++
	other.Body.DrainedHash = h.Digest{9}
	require.ErrorIs(t, f.Reopen(f.ctx, other), errControlDeferred)
	want = f.wanted(t, h.OpDecision)
	require.True(t, sameIntent(f.seal.Body, want.Intent))
	require.Equal(t, testDigest(f.seal), want.SealHash)
	require.Equal(t, testDigest(drain), want.DrainedHash)
}

func TestDispatchAuthorizationReachesTheHolder(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	right, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	reply := right.Authorization()
	require.Equal(t, h.OpAuthorize, reply.Certificate.Operation)
	require.True(t, reply.Body.Grants(testDigest(send), send.Body.Attempts[0].Holder))
	require.NoError(t, right.Consume(func(time.Duration) error { return nil }), "reading the answer spends nothing")
}

func TestDispatchPendingDrainNamesTheAttempt(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	_, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	_, err = f.Seal(f.ctx, f.seal)
	var held *DrainPending
	require.ErrorAs(t, err, &held)
	b := send.Body.Attempts[0].Request.Binding
	require.Equal(t, []h.Binding{b}, held.Attempts)
	require.ErrorContains(t, err, h.PurgeHeldReason)
	require.ErrorContains(t, err, b.RequestID)
	require.Contains(t, protectSource, "'"+h.PurgeHeldReason+": ")
}
