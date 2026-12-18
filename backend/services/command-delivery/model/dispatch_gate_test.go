// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type dispatchFixture struct {
	*DispatchStore
	ctx                                 context.Context
	db                                  *gorm.DB
	gate                                dispatchGate
	request                             h.Envelope[h.ReserveRequest]
	seal                                h.Envelope[h.Intent]
	pending, deny, reconciled, failSign bool
	reads                               int
	duringRead                          func()
	// observedAt, when set, is the primary's observation time for every
	// read, as when concurrent reads are answered from one DM snapshot.
	observedAt time.Time
}

func testDigest(x any) h.Digest {
	b, err := json.Marshal(x)
	if err != nil {
		panic(err)
	}
	return sha256.Sum256(b)
}
func (f *dispatchFixture) Verify(_ context.Context, op h.Operation, env any) (h.Digest, error) {
	if f.deny {
		return h.Digest{}, errControlDeferred
	}
	return testDigest(env), nil
}
func (f *dispatchFixture) Sign(_ context.Context, op h.Operation, to h.Producer, env any) (h.Digest, error) {
	if f.failSign {
		return h.Digest{}, errControlDeferred
	}
	cert := h.Certification{Operation: op, Producer: h.Producer{BootID: "CD"}}
	switch v := env.(type) {
	case *h.Envelope[h.Drained]:
		v.Certificate = cert
	case *h.Envelope[h.Reservation]:
		v.Certificate = cert
	case *h.Envelope[h.Authorization]:
		v.Certificate = cert
	case *h.Envelope[h.Status]:
		v.Certificate = cert
	default:
		return h.Digest{}, errControlDeferred
	}
	return testDigest(env), nil
}
func (f *dispatchFixture) ProveSettlement(_ context.Context, in h.Envelope[h.Settlement], state h.AttemptState) error {
	if (state == h.Unknown || in.Certificate.Producer != in.Body.Attempt.Holder) && !f.reconciled {
		return errControlDeferred
	}
	return nil
}
func (f *dispatchFixture) ReadDispatch(ctx context.Context, r h.ReserveRequest, c Command) (DispatchObservation, error) {
	f.reads++
	if f.duringRead != nil {
		f.duringRead()
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if !f.observedAt.IsZero() {
		now = f.observedAt
	}
	v := commandControlVerdict{ReadAt: now, RefreshAfter: now.Add(2 * time.Second), Generation: 7, CoverageEpoch: 4, Decision: control.Decision{Result: control.OutcomeAdmitted, Reason: control.ReasonNone}}
	stampReadinessDecision(&v)
	return DispatchObservation{Binding: r.Binding, Clear: !f.pending, Floor: control.ClaimFloor{Tenant: "acme", Generation: 7, CoverageEpoch: 4, ObservedAt: now, Presence: control.FloorPresent}, Decision: v.Decision}, nil
}

func newDispatchFixture(t *testing.T) *dispatchFixture {
	t.Helper()
	api, ctx := commandActivationFixture(t)
	ctx = context.WithValue(ctx, dispatchClaimKey{}, false)
	c := enqueueFor(t, api, ctx, "command", "pump")
	f := &dispatchFixture{ctx: ctx, db: api.RDB.DB(ctx), gate: dispatchGate{TenantId: "acme", Incarnation: 1, Epoch: 17, Revision: 3, Sequence: 1, State: h.GateOpen}}
	f.DispatchStore = &DispatchStore{API: api, Authority: f, Primary: f}
	require.NoError(t, f.db.Create(&f.gate).Error)
	f.request.Certificate.Producer = h.Producer{BootID: "holder"}
	f.request.ValidUntil = time.Now().Add(time.Minute)
	f.request.Body = h.ReserveRequest{Binding: f.gate.binding(uuid.NewString()), CommandToken: c.Token, Transport: h.MQTT, Site: h.SiteMQTT}
	f.seal.Certificate.Producer = h.Producer{BootID: "DM"}
	f.seal.Body = h.Intent{Binding: f.gate.binding(uuid.NewString()), OperationSequence: 1, RequestHash: h.Digest{1}, ActorHash: h.Digest{2}, ScopeHash: h.Digest{3}}
	return f
}

func (f *dispatchFixture) reserve(t *testing.T) h.Envelope[h.Send] {
	t.Helper()
	res, err := f.ReserveDispatch(f.ctx, f.request)
	require.NoError(t, err)
	require.Positive(t, res.Body.Remaining)
	require.NotEmpty(t, res.Body.Attempt.WinningNonce)
	return h.Envelope[h.Send]{Certificate: f.request.Certificate, ValidUntil: f.request.ValidUntil, Body: h.Send{Attempts: []h.Attempt{res.Body.Attempt}, WireHash: h.Digest{1}}}
}

func (f *dispatchFixture) decision(kind h.DecisionKind) h.Envelope[h.Decision] {
	return h.Envelope[h.Decision]{Certificate: f.seal.Certificate, Body: h.Decision{Intent: f.seal.Body, Kind: kind, SealHash: testDigest(f.seal)}}
}

func TestDispatchGateSerializesAndRevokes(t *testing.T) {
	f := newDispatchFixture(t)
	locks := 0
	require.NoError(t, f.db.Callback().Query().Before("gorm:query").Register("test:gate", func(tx *gorm.DB) {
		if tx.Statement.Table == "command_dispatch_gates" && tx.Statement.ConnPool != f.db.ConnPool {
			lock, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
			require.True(t, ok, "a gate transition did not lock its row")
			require.Equal(t, "UPDATE", lock.Strength)
			locks++
		}
	}))
	send := f.reserve(t)
	res, err := f.ReserveDispatch(f.ctx, f.request)
	require.NoError(t, err)
	require.Equal(t, send.Body.Attempts[0], res.Body.Attempt)
	f.failSign = true
	_, err = f.Seal(f.ctx, f.seal)
	require.Error(t, err)
	f.failSign = false
	var g dispatchGate
	require.NoError(t, f.db.Take(&g).Error)
	require.Equal(t, h.GateDrained, g.State)
	drain, err := f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
	again, err := f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
	require.Equal(t, drain, again)
	_, err = f.BeginSend(f.ctx, send)
	require.Error(t, err)
	_, err = f.ReserveDispatch(f.ctx, f.request)
	require.Error(t, err)
	require.Equal(t, CommandQueued.String(), loadOrFail(t, f.API, f.ctx, res.Body.Attempt.CommandID).Status)
	commit := f.decision(h.Committed)
	commit.Body.Generation, commit.Body.CoverageEpoch, commit.Body.ClaimToken = 8, 5, "claim"
	require.Error(t, f.Reopen(f.ctx, commit))
	commit.Body.DrainedHash = testDigest(drain)
	require.NoError(t, f.Reopen(f.ctx, commit))
	require.NoError(t, f.Reopen(f.ctx, commit))
	require.Error(t, f.Reopen(f.ctx, f.decision(h.Cancelled)))
	require.NoError(t, f.db.Take(&g).Error)
	require.EqualValues(t, 2, g.Sequence)
	require.EqualValues(t, 8, g.Generation)
	require.EqualValues(t, 5, g.CoverageEpoch)
	require.GreaterOrEqual(t, locks, 8)
	f.request.Body.Binding = g.binding(uuid.NewString())
	f.request.Body.PreviousNonce = res.Body.Attempt.WinningNonce
	_, err = f.ReserveDispatch(f.ctx, f.request)
	require.Error(t, err, "floor below the committed barrier")
	// The next hold must move the floor past the one this gate installed.
	f.seal.Body.Binding = g.binding(uuid.NewString())
	f.seal.Body.OperationSequence++
	drain, err = f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
	commit = f.decision(h.Committed)
	commit.Body.DrainedHash, commit.Body.Generation, commit.Body.CoverageEpoch, commit.Body.ClaimToken = testDigest(drain), 8, 5, "claim"
	require.Error(t, f.Reopen(f.ctx, commit), "a commit that does not advance the claim head")
	commit.Body.Generation = 9
	require.NoError(t, f.Reopen(f.ctx, commit))
	require.NoError(t, f.db.Take(&g).Error)
	require.EqualValues(t, 3, g.Sequence)
	require.EqualValues(t, 9, g.Generation)
}

func TestDispatchLostBeginSurvivesExpiryAndCancellation(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	a := send.Body.Attempts[0]
	wrong := send
	wrong.Certificate.Producer.BootID = "restarted"
	_, err := f.BeginSend(f.ctx, wrong)
	require.Error(t, err)
	right, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	calls := 0
	wire := func(left time.Duration) error { calls++; require.Positive(t, left); return nil }
	require.NoError(t, right.Consume(wire))
	require.Error(t, right.Consume(wire))
	require.Equal(t, 1, calls)
	_, err = f.BeginSend(f.ctx, send)
	require.Error(t, err)
	require.NoError(t, f.db.Model(&dispatchReservation{}).Where("command_id = ?", a.CommandID).Update("start_before", time.Now().Add(-time.Hour)).Error)
	require.NoError(t, f.db.Model(&Command{}).Where("id = ?", a.CommandID).UpdateColumn("status", CommandTimeout.String()).Error)
	require.NoError(t, f.RecoverExpired(f.ctx, a.Request.Binding))
	_, err = f.Seal(f.ctx, f.seal)
	require.ErrorIs(t, err, ErrDrainPending)
	forged := f.decision(h.Cancelled)
	forged.Body.DrainedHash = h.Digest{9}
	require.Error(t, f.Reopen(f.ctx, forged), "a cancellation naming a drain CD never signed")
	require.NoError(t, f.Reopen(f.ctx, f.decision(h.Cancelled)))
	report := h.Envelope[h.Settlement]{Certificate: send.Certificate, Body: h.Settlement{Attempt: a, SendHash: testDigest(send), Outcome: h.Indeterminate, EvidenceHash: h.Digest{2}}}
	status, err := f.SettleDispatch(f.ctx, report)
	require.NoError(t, err)
	require.Equal(t, h.Unknown, status.Body.State)
	require.NoError(t, f.RecoverExpired(f.ctx, a.Request.Binding))
	f.seal.Body.OperationSequence++
	f.seal.Body.Binding.GateSequence++
	f.seal.Body.Binding.RequestID = uuid.NewString()
	_, err = f.Seal(f.ctx, f.seal)
	require.ErrorIs(t, err, ErrDrainPending)
	report.Body.Outcome = h.ConfirmedHandoff
	_, err = f.SettleDispatch(f.ctx, report)
	require.Error(t, err)
	f.reconciled = true
	for range 2 {
		status, err = f.SettleDispatch(f.ctx, report)
		require.NoError(t, err)
		require.Equal(t, h.HandedOff, status.Body.State)
	}
	report.Body.EvidenceHash[1]++
	_, err = f.SettleDispatch(f.ctx, report)
	require.Error(t, err)
	_, err = f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
}

func TestDispatchPrimaryRequiredDespiteCachedVerdict(t *testing.T) {
	f := newDispatchFixture(t)
	cmd := commandRow(t, f.API, f.ctx, f.request.Body.CommandToken)
	scaleJournal(t, f.API)
	f.API.syncDispatchGroup(f.ctx, "acme", cmd.Name, dispatchControlEffect(*cmd), []Command{*cmd}, dispatchScanCapture{placement: f.API.RDB.EvidencePlacementOf(f.ctx), incarnation: rdb.TenantIncarnation{Known: true}, at: time.Now()})
	var v commandControlVerdict
	require.NoError(t, f.db.Take(&v).Error)
	require.Equal(t, control.OutcomeAdmitted, v.Decision.Result)
	_, won, err := f.API.MarkSent(f.ctx, cmd.ID)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, won)
	f.pending = true
	_, err = f.ReserveDispatch(f.ctx, f.request)
	require.ErrorIs(t, err, errControlDeferred)
	require.Equal(t, 1, f.reads)
	f.pending = false
	f.duringRead = func() {
		_, err := f.Seal(f.ctx, f.seal)
		require.NoError(t, err)
		require.NoError(t, f.Reopen(f.ctx, f.decision(h.Cancelled)))
	}
	_, err = f.ReserveDispatch(f.ctx, f.request)
	require.Error(t, err)
	require.Equal(t, CommandQueued.String(), loadOrFail(t, f.API, f.ctx, cmd.ID).Status)
}

func TestDispatchGrantInspection(t *testing.T) {
	f := newDispatchFixture(t)
	a := f.reserve(t).Body.Attempts[0]
	require.NoError(t, f.db.Model(&Command{}).Where("id = ?", a.CommandID).UpdateColumn("status", CommandTimeout.String()).Error)
	require.NoError(t, f.db.Create(&controljournal.ActivationStage{TenantId: "acme", PreparedEpoch: 18, PreparedRevision: 4}).Error)
	clear, err := f.API.CommandGrantsClear(f.ctx, control.PolicyStamp{Tenant: "acme", Epoch: 18, Revision: 4})
	require.NoError(t, err)
	require.False(t, clear)
}

func TestDispatchGuardRejectsOldWriter(t *testing.T) {
	require.Contains(t, handoffSource(), "AND a.xmin = pg_current_xact_id()::xid")
	require.Contains(t, handoffSource(), "AND a.winning_nonce = NEW.dispatch_nonce")
	require.Equal(t, "a1eaed0b0f7c66b6376c7d13d65b570179858cff5764ffa686cdad14e6817239", fmt.Sprintf("%x", sha256.Sum256([]byte(handoffSource()))))
}

func TestDispatchAuthenticationAndRollback(t *testing.T) {
	f := newDispatchFixture(t)
	f.deny = true
	_, err := f.ReserveDispatch(f.ctx, f.request)
	require.Error(t, err)
	_, err = f.Seal(f.ctx, f.seal)
	require.Error(t, err)
	require.Zero(t, f.reads)
	f.deny = false
	require.NoError(t, f.db.Exec("CREATE TRIGGER lost BEFORE UPDATE ON commands BEGIN SELECT RAISE(IGNORE); END").Error)
	_, err = f.ReserveDispatch(f.ctx, f.request)
	require.ErrorIs(t, err, errControlDeferred)
	var count int64
	for _, row := range []any{&dispatchReservation{}, &handoffReceipt{}} {
		require.NoError(t, f.db.Model(row).Count(&count).Error)
		require.Zero(t, count)
	}
	require.NoError(t, f.db.Exec("DROP TRIGGER lost").Error)
	send := f.reserve(t)
	a := send.Body.Attempts[0]
	get := h.Envelope[h.Binding]{Certificate: f.request.Certificate, Body: a.Request.Binding}
	status, err := f.GetDispatchAttempt(f.ctx, get)
	require.NoError(t, err)
	require.Equal(t, h.Reserved, status.Body.State)
	get.Certificate.Producer.BootID = "other"
	_, err = f.GetDispatchAttempt(f.ctx, get)
	require.Error(t, err)
	require.Error(t, f.API.CheckDispatchHandoff(f.ctx, &Command{}, a.WinningNonce))
	require.NoError(t, f.db.Model(&dispatchReservation{}).Where("command_id = ?", a.CommandID).UpdateColumn("start_before", time.Now().Add(-time.Hour)).Error)
	require.NoError(t, f.RecoverExpired(f.ctx, a.Request.Binding))
	require.Equal(t, CommandQueued.String(), loadOrFail(t, f.API, f.ctx, a.CommandID).Status)
}

func TestDispatchPullAtomicBegin(t *testing.T) {
	f := newDispatchFixture(t)
	enqueueFor(t, f.API, f.ctx, "second", "pump")
	f.request.Body.Transport = h.HTTPPull
	f.request.Body.Site = h.SiteHTTPPull
	send := f.reserve(t)
	f.request.Body.Binding.RequestID = uuid.NewString()
	f.request.Body.CommandToken = "second"
	second := f.reserve(t).Body.Attempts[0]
	send.Body.Attempts = append(send.Body.Attempts, second)
	send.Body.Attempts[1].WinningNonce = "stale"
	right, err := f.BeginSend(f.ctx, send)
	require.Error(t, err)
	require.Nil(t, right)
	send.Body.Attempts[1] = second
	right, err = f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	require.NotNil(t, right)
	var n int64
	require.NoError(t, f.db.Model(&dispatchReservation{}).Where("state = ?", h.InFlight).Count(&n).Error)
	require.EqualValues(t, 2, n)
}

func TestDispatchBrokerBeforeConfirmation(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	broker := send.Body.Attempts[0]
	f.request.Body.PreviousNonce = broker.WinningNonce
	f.request.Body.Binding.RequestID = uuid.NewString()
	f.request.Body.Site = h.SiteLwM2MLive
	f.request.Body.Transport = h.LwM2M
	_, err := f.ReserveDispatch(f.ctx, f.request)
	require.Error(t, err)
	right, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	require.NoError(t, right.Consume(func(time.Duration) error { return nil }))
	_, err = f.SettleDispatch(f.ctx, h.Envelope[h.Settlement]{Certificate: send.Certificate, Body: h.Settlement{Attempt: broker, SendHash: testDigest(send), Outcome: h.ConfirmedHandoff, EvidenceHash: h.Digest{1}}})
	require.NoError(t, err)
	adapter := f.reserve(t).Body.Attempts[0]
	require.NotEqual(t, broker.ReservationID, adapter.ReservationID)
	require.NotEqual(t, broker.WinningNonce, adapter.WinningNonce)
	require.EqualValues(t, 2, adapter.Number)
}

func TestDispatchLimitsUnderGate(t *testing.T) {
	for _, tc := range []struct {
		name   string
		n      int
		device string
	}{
		{"device", h.MaxPerDevice, "pump"},
		{"tenant", h.MaxPerTenant, "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDispatchFixture(t)
			rows := make([]dispatchReservation, tc.n)
			for i := range rows {
				rows[i] = dispatchReservation{TenantId: "acme", Incarnation: 1, RequestID: uuid.NewString(), ReservationID: uuid.NewString(), Sequence: 1, CommandID: uint(100 + i), Device: tc.device, State: h.Unknown, WinningNonce: newDispatchNonce(), StartBefore: time.Now().Add(-time.Hour)}
			}
			require.NoError(t, f.db.Create(&rows).Error)
			_, err := f.ReserveDispatch(f.ctx, f.request)
			require.ErrorIs(t, err, errControlDeferred)
			require.NoError(t, f.db.Model(&dispatchReservation{}).Where("request_id = ?", rows[0].RequestID).UpdateColumn("state", h.HandedOff).Error)
			f.reserve(t)
		})
	}
}

func TestDispatchReservationJournal(t *testing.T) {
	f := newDispatchFixture(t)
	scaleJournal(t, f.API)
	a := f.reserve(t).Body.Attempts[0]
	require.NoError(t, f.API.ControlJournal.Close(f.ctx))
	var row controljournal.Row
	require.NoError(t, f.db.Where("stage = ?", controljournal.StageCommandDispatch).Take(&row).Error)
	require.Equal(t, a.Request.CommandToken+"/"+a.WinningNonce, row.EffectID)
	require.EqualValues(t, a.Request.Binding.Activation.Revision, row.PolicyRevision)
	require.Equal(t, control.ActionContinue, row.Action)
}

func TestDispatchGateActivationReadback(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	op := commandOperation{Binding: controljournal.ActivationBinding{TenantId: "acme", Incarnation: 1, ErasureEpoch: new(int64),
		Epoch: 18, Revision: 4, Target: control.ModeEnforce, RequestID: "provision"}, SignedBinding: []byte("signed"), Phase: controljournal.OwnerPrepared}
	apply := func() error { return api.applyCommandOperation(ctx, op, func(commandOperation) error { return nil }) }
	require.NoError(t, apply())
	op.Phase = controljournal.OwnerCommitted
	require.ErrorIs(t, apply(), errControlDeferred)
	dm := int64(123)
	op.DMErasureEpoch = &dm
	require.NoError(t, apply())
	require.NoError(t, apply())
	dm++
	require.ErrorIs(t, apply(), errControlDeferred)
	dm--
	op.Phase = controljournal.OwnerReleased
	op.Authorization = []byte("release")
	require.NoError(t, api.RDB.DB(ctx).Where("tenant_id = ?", "acme").Delete(&dispatchGate{}).Error)
	require.ErrorIs(t, apply(), errControlDeferred)
}
