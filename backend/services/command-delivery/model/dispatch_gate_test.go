// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type dispatchFixture struct {
	*DispatchStore
	ctx                     context.Context
	db                      *gorm.DB
	gate                    dispatchGate
	request                 h.Envelope[h.ReserveRequest]
	seal                    h.Envelope[h.Intent]
	pending, deny, failSign bool
	primaryGeneration       int64
	reads                   atomic.Int64
	duringRead              func()
	// proof is the authority's verdict on any evidence. wants and signedTo
	// record its last expectation and addressee per operation.
	proof           error
	provedSend      h.Send
	wants, signedTo sync.Map
	// lapse ages a hand-out past PullAckWait.
	lapse func(*testing.T, uint)
	// observedAt, when set, is the primary's observation time for every
	// read, as when concurrent reads are answered from one DM snapshot.
	observedAt      time.Time
	primaryDeviceID uint64
}

func testDigest(x any) h.Digest {
	b, err := json.Marshal(x)
	if err != nil {
		panic(err)
	}
	return sha256.Sum256(b)
}

// Verify enforces what the production authority must: the expected workload and
// exact process, no other envelope where one is stored, and a window for anything
// but an exact replay.
func (f *dispatchFixture) Verify(_ context.Context, op h.Operation, env any, want DispatchExpected, now time.Time) (h.Digest, error) {
	f.wants.Store(op, want)
	v := reflect.ValueOf(env)
	from := v.FieldByName("Certificate").Interface().(h.Certification).Producer
	until := v.FieldByName("ValidUntil").Interface().(time.Time)
	if f.deny || from.Workload == "" || from.Workload != want.Workload || want.Producer != (h.Producer{}) && from != want.Producer {
		return h.Digest{}, errControlDeferred
	}
	d := testDigest(env)
	if want.Prior != nil && d != *want.Prior || want.Prior == nil && !until.IsZero() && !until.After(now) {
		return h.Digest{}, errControlDeferred
	}
	return d, nil
}
func (f *dispatchFixture) wanted(t *testing.T, op h.Operation) DispatchExpected {
	t.Helper()
	want, ok := f.wants.Load(op)
	require.True(t, ok, "%s was never verified", op)
	return want.(DispatchExpected)
}
func (f *dispatchFixture) Sign(_ context.Context, _ h.Binding, op h.Operation, to h.Producer, env any) (h.Digest, error) {
	if f.failSign {
		return h.Digest{}, errControlDeferred
	}
	f.signedTo.Store(op, to)
	cert := h.Certification{Operation: op, Producer: h.Producer{Workload: "command-delivery", BootID: "CD"}, Audience: to.Workload}
	switch v := env.(type) {
	case *h.Envelope[h.Drained]:
		v.Certificate = cert
	case *h.Envelope[h.Reservation]:
		v.Certificate = cert
	case *h.Envelope[h.Authorization]:
		v.Certificate = cert
	case *h.Envelope[h.Status]:
		if !v.Body.Valid() {
			return h.Digest{}, errors.New("a status without its disposition")
		}
		v.Certificate = cert
	case *h.Envelope[h.BeginReview]:
		v.Certificate = cert
	case *h.Envelope[h.ListUnresolvedReply]:
		v.Certificate = cert
	default:
		return h.Digest{}, errControlDeferred
	}
	return testDigest(env), nil
}
func (*dispatchFixture) SettlementCommitted(h.Settlement) {}

func (f *dispatchFixture) ProveSettlement(context.Context, h.Envelope[h.Settlement], h.AttemptState) error {
	return f.proof
}
func (f *dispatchFixture) ProveReconciliation(_ context.Context, _ h.Envelope[h.Reconciliation], send h.Send, _ h.Digest, _ h.AttemptState) error {
	f.provedSend = send
	return f.proof
}

// at moves the next request to another site, held by that site's workload.
func (f *dispatchFixture) at(transport h.Transport, site h.Site) {
	f.request.Body.Transport, f.request.Body.Site = transport, site
	f.request.Certificate.Producer.Workload = siteWorkload(site)
}
func (f *dispatchFixture) ReadDispatch(ctx context.Context, r h.ReserveRequest, c Command) (DispatchObservation, error) {
	f.reads.Add(1)
	if f.duringRead != nil {
		f.duringRead()
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if !f.observedAt.IsZero() {
		now = f.observedAt
	}
	v := commandControlVerdict{ReadAt: now, RefreshAfter: now.Add(2 * time.Second), Generation: 7, CoverageEpoch: 4, Decision: control.Decision{Result: control.OutcomeAdmitted, Reason: control.ReasonNone}}
	stampReadinessDecision(&v)
	v.Decision.DeviceCoverage.Generation = f.primaryGeneration
	if f.primaryDeviceID != 0 {
		v.Decision.DeviceCoverage.Device = f.primaryDeviceID
	}
	return DispatchObservation{Binding: r.Binding, Clear: !f.pending, Floor: control.ClaimFloor{Tenant: "acme", Generation: 7, CoverageEpoch: 4, ObservedAt: now, Presence: control.FloorPresent}, Decision: v.Decision}, nil
}

func newDispatchFixture(t *testing.T) *dispatchFixture {
	t.Helper()
	api, ctx := commandActivationFixture(t)
	api.qualifyAdapterSites = true
	ctx = context.WithValue(ctx, dispatchClaimKey{}, false)
	c := enqueueFor(t, api, ctx, "command", "pump")
	f := &dispatchFixture{ctx: ctx, db: api.RDB.DB(ctx), gate: dispatchGate{TenantId: "acme", Incarnation: 1, Epoch: 17, Revision: 3, Sequence: 1, State: h.GateOpen}}
	f.DispatchStore = &DispatchStore{API: api, Authority: f, Primary: f}
	require.NoError(t, f.db.Create(&f.gate).Error)
	f.lapse = func(t *testing.T, id uint) {
		t.Helper()
		require.NoError(t, f.db.Model(&Command{}).Where("id = ?", id).UpdateColumn("sent_time", time.Now().Add(-2*PullAckWait)).Error)
	}
	f.request.Certificate.Producer = h.Producer{Workload: "command-delivery", BootID: "holder"}
	f.request.ValidUntil = time.Now().Add(time.Minute)
	f.request.Body = h.ReserveRequest{Binding: f.gate.binding(uuid.NewString()), CommandToken: c.Token, Transport: h.MQTT, Site: h.SiteMQTT}
	f.seal.Certificate.Producer = h.Producer{Workload: "device-management", BootID: "DM"}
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

// DM saved its intent and died before the seal left. Its cancellation finds no seal here.
func TestDispatchCancellationOfALostSeal(t *testing.T) {
	exerciseLostSeal(t, newDispatchFixture(t))
}

func exerciseLostSeal(t *testing.T, f *dispatchFixture) {
	at := func() (g dispatchGate) { require.NoError(t, f.db.Take(&g).Error); return g }
	before := at()
	commit := f.decision(h.Committed)
	commit.Body.Generation, commit.Body.CoverageEpoch, commit.Body.ClaimToken = 8, 5, "claim"
	require.Error(t, f.Reopen(f.ctx, commit), "a commit needs the seal")
	drained := f.decision(h.Cancelled)
	drained.Body.DrainedHash = h.Digest{9}
	require.Error(t, f.Reopen(f.ctx, drained), "no drain was signed")
	stale := f.decision(h.Cancelled)
	stale.Body.Intent.Binding.Activation.Revision++
	require.Error(t, f.Reopen(f.ctx, stale), "another activation")
	ahead := f.decision(h.Cancelled)
	ahead.Body.Intent.Binding.GateSequence++
	require.Error(t, f.Reopen(f.ctx, ahead), "another sequence")
	require.Equal(t, before, at())

	cancel := f.decision(h.Cancelled)
	require.NoError(t, f.Reopen(f.ctx, cancel))
	require.NoError(t, f.Reopen(f.ctx, cancel), "the reply was lost")
	require.Error(t, f.Reopen(f.ctx, commit), "it is decided")
	g := at()
	require.Equal(t, h.GateOpen, g.State)
	require.Equal(t, before.Sequence+1, g.Sequence)
	_, err := f.Seal(f.ctx, f.seal)
	require.Error(t, err, "the late seal closes nothing")
	require.Equal(t, g, at())

	// While another hold has the gate closed, a cancellation cannot open it.
	f.seal.Body.Binding, f.seal.Body.OperationSequence = g.binding(uuid.NewString()), 2
	_, err = f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
	cancel = f.decision(h.Cancelled)
	cancel.Body.Intent.Binding.RequestID = uuid.NewString()
	require.Error(t, f.Reopen(f.ctx, cancel))
	require.Equal(t, h.GateDrained, at().State)
}

// Isolate the in-process right from the store's independent state check.
func TestBrokerRightClosesBeforePublish(t *testing.T) {
	right := &sendRight{deliver: func(send func(time.Time) error) error { return send(time.Now()) }}
	calls := 0
	publish := func(time.Time) error { calls++; return nil }
	require.NoError(t, right.Consume(func(start time.Time) error {
		require.Error(t, right.Consume(publish))
		return publish(start)
	}))
	require.Error(t, right.Consume(publish))
	require.Equal(t, 1, calls)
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
	wire := func(startBy time.Time) error { calls++; require.True(t, time.Now().Before(startBy)); return nil }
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
	require.ErrorIs(t, err, errControlDeferred, "a holder that did not know cannot know later")
	found := reconciled(a, h.ConfirmedHandoff)
	for range 2 {
		status, err = f.ReconcileAttempt(f.ctx, found)
		require.NoError(t, err)
		require.Equal(t, h.HandedOff, status.Body.State)
	}
	found.Body.Delivery.Record += "!"
	_, err = f.ReconcileAttempt(f.ctx, found)
	require.ErrorIs(t, err, errControlDeferred)
	_, err = f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
}

// The response claims never enter EnterShadowSend. Even current admission
// evidence cannot substitute for the private participant of ReserveDispatch.
func TestExcludedResponseClaims(t *testing.T) {
	f := newDispatchFixture(t)
	f.API.qualifyAdapterSites = false
	api, ctx := f.API, f.ctx
	cmd := commandRow(t, api, ctx, f.request.Body.CommandToken)
	scaleJournal(t, api)
	refresh := func() {
		cmd = loadOrFail(t, api, ctx, cmd.ID)
		api.syncDispatchGroup(ctx, "acme", cmd.Name, dispatchControlEffect(*cmd), []Command{*cmd}, dispatchScanCapture{placement: api.RDB.EvidencePlacementOf(ctx), incarnation: rdb.TenantIncarnation{Known: true}, at: time.Now()})
		var v commandControlVerdict
		require.NoError(t, f.db.Take(&v).Error)
		require.Equal(t, control.OutcomeAdmitted, v.Decision.Result)
		require.Equal(t, cmd.DispatchNonce, v.DispatchNonce)
	}
	refresh()
	t.Run("markCommandSent", func(t *testing.T) {
		nonce, won, err := api.MarkSentByToken(ctx, cmd.Token)
		require.ErrorIs(t, err, errControlDeferred)
		require.False(t, won)
		require.Empty(t, nonce)
	})
	checkPull := func(t *testing.T) {
		claimed, err := api.claimForPull(ctx, cmd, cmd.DeviceToken)
		require.ErrorIs(t, err, errControlDeferred)
		require.Nil(t, claimed)
		pulled, err := api.PullCommands(ctx, cmd.DeviceToken, 1)
		require.NoError(t, err)
		require.Empty(t, pulled)
		require.Equal(t, cmd.DeliveryAttempts, loadOrFail(t, api, ctx, cmd.ID).DeliveryAttempts)
	}
	t.Run("pullCommands", checkPull)
	send := f.reserve(t)
	_, err := f.BeginSend(ctx, send)
	require.NoError(t, err)
	f.settle(t, send, h.ConfirmedHandoff, testDigest(send))
	f.lapse(t, cmd.ID)
	refresh()
	t.Run("confirmCommandDispatch", func(t *testing.T) {
		next, won, err := api.ConfirmDispatch(ctx, cmd.Token, cmd.DispatchNonce.String)
		require.ErrorIs(t, err, errControlDeferred)
		require.False(t, won)
		require.Empty(t, next)
		require.Equal(t, cmd.DispatchNonce, loadOrFail(t, api, ctx, cmd.ID).DispatchNonce)
	})
	t.Run("repull", checkPull)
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
	require.EqualValues(t, 1, f.reads.Load())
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
	_, clear, err := f.API.CommandGrantsClear(f.ctx, control.PolicyStamp{Tenant: "acme", Epoch: 18, Revision: 4})
	require.NoError(t, err)
	require.False(t, clear)
}

func TestDispatchGuardRejectsOldWriter(t *testing.T) {
	require.Contains(t, handoffSource(), "AND a.xmin = pg_current_xact_id()::xid")
	require.Contains(t, handoffSource(), "AND a.winning_nonce = NEW.dispatch_nonce")
	require.Equal(t, "7b0e5d0a2f9b1c4bebd4bb2563eda634591fc6a8b1042677880b538cc5ef7f41", fmt.Sprintf("%x", sha256.Sum256([]byte(handoffSource()))))
}

func TestDispatchAuthenticationAndRollback(t *testing.T) {
	f := newDispatchFixture(t)
	f.deny = true
	_, err := f.ReserveDispatch(f.ctx, f.request)
	require.Error(t, err)
	_, err = f.Seal(f.ctx, f.seal)
	require.Error(t, err)
	require.Zero(t, f.reads.Load())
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
	// The reserved command itself, with its fresh verdict, is refused only
	// because this legacy caller has no reservation participant.
	held := loadOrFail(t, f.API, f.ctx, a.CommandID)
	var r dispatchReservation
	require.NoError(t, f.db.Where("command_id = ?", a.CommandID).Take(&r).Error)
	require.ErrorIs(t, f.API.CheckDispatchHandoff(f.ctx, &r.Original, a.WinningNonce), errControlDeferred)
	require.Equal(t, CommandSent.String(), held.Status)
	bound := context.WithValue(f.ctx, dispatchClaimKey{}, &reservationClaim{})
	require.NoError(t, f.API.CheckDispatchHandoff(bound, &r.Original, a.WinningNonce))
	require.NoError(t, f.db.Model(&dispatchReservation{}).Where("command_id = ?", a.CommandID).UpdateColumn("start_before", time.Now().Add(-time.Hour)).Error)
	require.NoError(t, f.RecoverExpired(f.ctx, a.Request.Binding))
	require.Equal(t, CommandQueued.String(), loadOrFail(t, f.API, f.ctx, a.CommandID).Status)
}

func TestDispatchPullAtomicBegin(t *testing.T) {
	f := newDispatchFixture(t)
	enqueueFor(t, f.API, f.ctx, "second", "pump")
	f.at(h.HTTPPull, h.SiteHTTPPull)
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
	f.at(h.LwM2M, h.SiteLwM2MLive)
	_, err := f.ReserveDispatch(f.ctx, f.request)
	require.Error(t, err)
	right, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	require.NoError(t, right.Consume(func(time.Time) error { return nil }))
	_, err = f.SettleDispatch(f.ctx, h.Envelope[h.Settlement]{Certificate: send.Certificate, Body: h.Settlement{Attempt: broker, SendHash: testDigest(send), Outcome: h.ConfirmedHandoff, EvidenceHash: h.Digest{1}}})
	require.NoError(t, err)
	confirm := f.reserve(t)
	adapter := confirm.Body.Attempts[0]
	require.NotEqual(t, broker.ReservationID, adapter.ReservationID)
	require.NotEqual(t, broker.WinningNonce, adapter.WinningNonce)
	require.EqualValues(t, 2, adapter.Number)
	// The verdict still names the broker's nonce, the confirmation's own
	// claim evidence. No worker has refreshed it for the new one.
	right, err = f.BeginSend(f.ctx, confirm)
	require.NoError(t, err)
	require.NoError(t, right.Consume(func(time.Time) error { return nil }))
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
		Epoch: 18, Revision: 4, Target: control.ModeEnforce, RequestID: "provision"}, Phase: controljournal.OwnerPrepared, Deadline: time.Now().Add(time.Minute)}
	apply := func() error { _, err := api.applyCommandOperation(ctx, op); return err }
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

func (f *dispatchFixture) settle(t *testing.T, send h.Envelope[h.Send], outcome h.Outcome, hash h.Digest) {
	t.Helper()
	status, err := f.SettleDispatch(f.ctx, h.Envelope[h.Settlement]{Certificate: send.Certificate,
		Body: h.Settlement{Attempt: send.Body.Attempts[0], SendHash: hash, Outcome: outcome, EvidenceHash: h.Digest{1}}})
	require.NoError(t, err)
	require.Equal(t, h.AttemptState(outcome), status.Body.State)
}

// repull hands the command out once over HTTP, lets its acknowledgement
// lapse, and reserves the re-pull.
func (f *dispatchFixture) repull(t *testing.T) (Command, h.Envelope[h.Send]) {
	t.Helper()
	f.at(h.HTTPPull, h.SiteHTTPPull)
	first := f.reserve(t)
	_, err := f.BeginSend(f.ctx, first)
	require.NoError(t, err)
	f.settle(t, first, h.ConfirmedHandoff, testDigest(first))
	a := first.Body.Attempts[0]
	f.lapse(t, a.CommandID)
	before := *loadOrFail(t, f.API, f.ctx, a.CommandID)
	f.request.Body.Binding.RequestID = uuid.NewString()
	f.request.Body.PreviousNonce = a.WinningNonce
	return before, f.reserve(t)
}

// inBatch makes the command part of a new batch before it is reserved.
func (f *dispatchFixture) inBatch(t *testing.T, tokens ...string) *CommandBatch {
	t.Helper()
	batch := seedBatchWithCommands(t, f.API, f.ctx, "fleet", nil)
	require.NoError(t, f.db.Model(&Command{}).Where("token IN ?", tokens).
		UpdateColumns(map[string]any{"batch_id": batch.ID, "batch_token": batch.Token}).Error)
	return batch
}

func TestDispatchRepullBeginsAndCompensates(t *testing.T) {
	f := newDispatchFixture(t)
	before, send := f.repull(t)
	// Never begun: the command keeps the one hand-out it really had.
	f.settle(t, send, h.DefinitiveNoSend, h.Digest{})
	after := loadOrFail(t, f.API, f.ctx, before.ID)
	require.Equal(t, CommandSent.String(), after.Status)
	require.True(t, before.SentTime.Time.Equal(after.SentTime.Time))
	require.Equal(t, before.DeliveryAttempts, after.DeliveryAttempts)
	require.Equal(t, send.Body.Attempts[0].WinningNonce, after.DispatchNonce.String, "a spent nonce stays spent")
	f.request.Body.Binding.RequestID = uuid.NewString()
	f.request.Body.PreviousNonce = after.DispatchNonce.String
	_, err := f.BeginSend(f.ctx, f.reserve(t))
	require.NoError(t, err)
}

func TestDispatchCompensationHonoursCancelledBatch(t *testing.T) {
	for _, repull := range []bool{false, true} {
		t.Run(fmt.Sprint("repull=", repull), func(t *testing.T) {
			f := newDispatchFixture(t)
			batch := f.inBatch(t, "command")
			var send h.Envelope[h.Send]
			if repull {
				_, send = f.repull(t)
			} else {
				send = f.reserve(t)
			}
			_, err := f.API.CancelCommandBatch(f.ctx, batch)
			require.NoError(t, err)
			_, err = f.Seal(f.ctx, f.seal)
			require.NoError(t, err)
			got := loadOrFail(t, f.API, f.ctx, send.Body.Attempts[0].CommandID)
			if repull {
				// An earlier pull did hand it out: cancelling leaves a sent command alone,
				// and NOT_DELIVERED would say it is safe to send again.
				require.Equal(t, CommandSent.String(), got.Status)
				require.False(t, got.Outcome.Valid, "no verdict on a command that may have reached the device")
				require.True(t, got.SentTime.Valid)
				return
			}
			require.Equal(t, CommandCancelled.String(), got.Status)
			require.Equal(t, OutcomeNotDelivered.String(), got.Outcome.String)
			require.False(t, got.SentTime.Valid)
		})
	}
}

// A membership change moves only the coverage epoch, and places no claim.
func TestDispatchReopenCoverageOnly(t *testing.T) {
	f := newDispatchFixture(t)
	require.NoError(t, f.db.Model(&dispatchGate{}).Where("tenant_id = ?", "acme").UpdateColumns(map[string]any{"generation": 7, "coverage_epoch": 4}).Error)
	drain, err := f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
	commit := f.decision(h.Committed)
	commit.Body.DrainedHash = testDigest(drain)
	for _, floor := range [][2]int64{{7, 4}, {6, 5}, {8, 3}} {
		commit.Body.Generation, commit.Body.CoverageEpoch = floor[0], floor[1]
		require.ErrorIs(t, f.Reopen(f.ctx, commit), errControlDeferred, "floor %v", floor)
	}
	commit.Body.Generation, commit.Body.CoverageEpoch = 7, 5
	require.NoError(t, f.Reopen(f.ctx, commit))
	_, err = f.ReserveDispatch(f.ctx, h.Envelope[h.ReserveRequest]{Certificate: f.request.Certificate, ValidUntil: f.request.ValidUntil,
		Body: h.ReserveRequest{Binding: func() h.Binding { b := f.gate.binding(uuid.NewString()); b.GateSequence = 2; return b }(),
			CommandToken: "command", Transport: h.MQTT, Site: h.SiteMQTT}})
	require.ErrorIs(t, err, errControlDeferred, "evidence from before the membership change")
}

// The same instant is the same instant, whatever clock reading or zone the
// caller's decoder left on it.
func TestDispatchComparesInstants(t *testing.T) {
	f := newDispatchFixture(t)
	zone := time.FixedZone("", 0)
	send := f.reserve(t)
	a := &send.Body.Attempts[0]
	a.StartBefore, a.CreatedAt = a.StartBefore.In(zone), a.CreatedAt.In(zone)
	a.Admission.ObservedAt, a.Admission.ValidUntil = a.Admission.ObservedAt.In(zone), a.Admission.ValidUntil.In(zone)
	moved := send
	moved.Body.Attempts = []h.Attempt{*a}
	moved.Body.Attempts[0].StartBefore = a.StartBefore.Add(time.Microsecond)
	_, err := f.BeginSend(f.ctx, moved)
	require.ErrorIs(t, err, errControlDeferred)
	_, err = f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	f.settle(t, send, h.ConfirmedHandoff, testDigest(send))
	f.seal.Body.LeaseUntil = time.Now().Add(time.Hour) // With a monotonic reading.
	_, err = f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
	wrong := f.decision(h.Cancelled)
	wrong.Body.Intent.LeaseUntil = f.seal.Body.LeaseUntil.Add(time.Nanosecond)
	require.ErrorIs(t, f.Reopen(f.ctx, wrong), errControlDeferred)
	require.NoError(t, f.Reopen(f.ctx, f.decision(h.Cancelled)))
}

// A drain can outlast the seal's signature window. The stored envelope still
// resumes it, from whichever DM pod holds it; an expired new seal never starts.
func TestDispatchExpiredSealResumes(t *testing.T) {
	f := newDispatchFixture(t)
	f.seal.ValidUntil = time.Now().Add(-time.Second)
	_, err := f.Seal(f.ctx, f.seal)
	require.ErrorIs(t, err, errControlDeferred)
	send := f.reserve(t)
	_, err = f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	f.seal.ValidUntil = time.Now().Add(2 * time.Second) // Seal must get in first.
	_, err = f.Seal(f.ctx, f.seal)
	require.ErrorIs(t, err, ErrDrainPending)
	require.Eventually(t, func() bool { return !f.seal.ValidUntil.After(time.Now()) }, 5*time.Second, 10*time.Millisecond)
	other := f.seal
	other.Body.ScopeHash[0]++
	_, err = f.Seal(f.ctx, other)
	require.ErrorIs(t, err, errControlDeferred)
	report := h.Envelope[h.Settlement]{Certificate: send.Certificate, ValidUntil: time.Now().Add(2 * time.Second),
		Body: h.Settlement{Attempt: send.Body.Attempts[0], SendHash: testDigest(send), Outcome: h.ConfirmedHandoff, EvidenceHash: h.Digest{1}}}
	_, err = f.SettleDispatch(f.ctx, report)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return !report.ValidUntil.After(time.Now()) }, 5*time.Second, 10*time.Millisecond)
	_, err = f.SettleDispatch(f.ctx, report)
	require.NoError(t, err, "an outbox retry of a stored settlement")
	drain, err := f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
	require.Equal(t, testDigest(f.seal), drain.Body.SealHash)
}

// DM may sign a stored decision again once its envelope has expired, from any
// pod. Only the identical body is a replay, and it moves nothing twice.
func TestDispatchDecisionSignedAgain(t *testing.T) {
	for _, kind := range []h.DecisionKind{h.Committed, h.Cancelled} {
		t.Run(string(kind), func(t *testing.T) {
			f := newDispatchFixture(t)
			drain, err := f.Seal(f.ctx, f.seal)
			require.NoError(t, err)
			first := f.decision(kind)
			if kind == h.Committed {
				first.Body.DrainedHash, first.Body.Generation = testDigest(drain), f.gate.Generation+1
			}
			first.ValidUntil = time.Now().Add(2 * time.Second) // Reopen must get in first.
			require.NoError(t, f.Reopen(f.ctx, first))
			type state struct {
				Gate     dispatchGate
				Receipts []handoffReceipt
			}
			read := func() (s state) {
				require.NoError(t, f.db.Where("tenant_id = ?", "acme").Take(&s.Gate).Error)
				require.NoError(t, f.db.Where("tenant_id = ?", "acme").Order("request_id, phase").Find(&s.Receipts).Error)
				return s
			}
			before := read()
			require.Equal(t, h.GateOpen, before.Gate.State)
			require.Eventually(t, func() bool { return !first.ValidUntil.After(time.Now()) }, 5*time.Second, 10*time.Millisecond)

			again := first
			again.ValidUntil, again.Certificate.Producer.BootID = time.Now().Add(time.Minute), "another DM pod"
			require.NoError(t, f.Reopen(f.ctx, again))
			require.Nil(t, f.wanted(t, h.OpDecision).Prior, "a new envelope needs its own window")
			require.NoError(t, f.Reopen(f.ctx, first), "the stored envelope itself")

			late := again
			late.ValidUntil = time.Now().Add(-time.Second)
			require.ErrorIs(t, f.Reopen(f.ctx, late), errControlDeferred, "signed again, and expired again")
			for name, change := range map[string]func(*h.Decision){
				"kind": func(d *h.Decision) {
					d.Kind = h.Committed
					if kind == h.Committed {
						d.Kind = h.Cancelled
					}
				},
				"generation": func(d *h.Decision) { d.Generation++ },
				"coverage":   func(d *h.Decision) { d.CoverageEpoch++ },
				"token":      func(d *h.Decision) { d.ClaimToken += "x" },
				"drain":      func(d *h.Decision) { d.DrainedHash[0]++ },
				"seal":       func(d *h.Decision) { d.SealHash[0]++ },
				"scope":      func(d *h.Decision) { d.Intent.ScopeHash[0]++ },
				"lease":      func(d *h.Decision) { d.Intent.LeaseUntil = d.Intent.LeaseUntil.Add(time.Microsecond) },
			} {
				other := again
				change(&other.Body)
				require.ErrorIs(t, f.Reopen(f.ctx, other), errControlDeferred, name)
			}
			require.Equal(t, before, read())

			// The same body is still only a replay while a later intent holds the gate.
			next := f.seal
			next.Body.Binding.GateSequence, next.Body.Binding.RequestID = before.Gate.Sequence, uuid.NewString()
			next.Body.OperationSequence++
			_, err = f.Seal(f.ctx, next)
			require.NoError(t, err)
			sealed := read()
			require.NoError(t, f.Reopen(f.ctx, again))
			require.Equal(t, sealed, read())
		})
	}
}

func TestDispatchReserveReplayCountsDown(t *testing.T) {
	f := newDispatchFixture(t)
	first, err := f.ReserveDispatch(f.ctx, f.request)
	require.NoError(t, err)
	var again h.Envelope[h.Reservation]
	require.Eventually(t, func() bool {
		again, err = f.ReserveDispatch(f.ctx, f.request)
		return err != nil || again.Body.Remaining <= first.Body.Remaining-20*time.Millisecond
	}, 5*time.Second, 25*time.Millisecond, "a replay renewed the start budget")
	require.NoError(t, err)
	require.Equal(t, first.Body.Attempt, again.Body.Attempt)
	require.Positive(t, again.Body.Remaining)
}

func TestDispatchSettleAfterRevocation(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	_, err := f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
	late := h.Envelope[h.Settlement]{Certificate: send.Certificate, Body: h.Settlement{Attempt: send.Body.Attempts[0], Outcome: h.ConfirmedHandoff, EvidenceHash: h.Digest{1}}}
	_, err = f.SettleDispatch(f.ctx, late)
	require.ErrorIs(t, err, errControlDeferred, "a revoked attempt was never handed off")
	late.Body.Outcome = h.DefinitiveNoSend
	late.Certificate.Producer.BootID = "other"
	_, err = f.SettleDispatch(f.ctx, late)
	require.ErrorIs(t, err, errControlDeferred)
	for range 2 {
		f.settle(t, send, h.DefinitiveNoSend, h.Digest{})
	}
}

// Nothing may record NOT_DELIVERED, requeue, or call stranded a command whose
// transmission is still unresolved.
func TestDispatchOutstandingCommandIsLeftAlone(t *testing.T) {
	f := newDispatchFixture(t)
	f.at(h.HTTPPull, h.SiteHTTPPull)
	batch := f.inBatch(t, "command")
	send := f.reserve(t)
	a := send.Body.Attempts[0]
	_, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&Command{}).Where("id = ?", a.CommandID).UpdateColumns(map[string]any{
		"sent_time": time.Now().Add(-time.Hour), "delivery_attempts": DefaultPullMaxAttempts}).Error)
	// Supply positive route evidence to isolate the outstanding-handoff guard.
	require.NoError(t, f.db.Create(&CommandDispatchAttempt{CommandID: a.CommandID, DispatchNonce: a.WinningNonce, Route: "lwm2m", Provenance: "broker"}).Error)
	stranded := func() int {
		found, _, err := f.API.StrandedSentCommands(f.ctx, StrandedCursor{}, time.Now(), 10)
		require.NoError(t, err)
		return len(found)
	}
	_, moved, err := f.API.ParkClaim(f.ctx, a.Request.CommandToken, a.WinningNonce)
	require.NoError(t, err)
	require.False(t, moved)
	failed, err := f.API.FailUnacknowledgedPulls(f.ctx, "", time.Now())
	require.NoError(t, err)
	require.Zero(t, failed)
	require.Zero(t, stranded())
	_, err = f.API.CancelCommandBatch(f.ctx, batch)
	require.NoError(t, err)
	_, moved, err = f.API.ParkClaim(f.ctx, a.Request.CommandToken, a.WinningNonce)
	require.NoError(t, err)
	require.False(t, moved)
	require.Equal(t, CommandSent.String(), loadOrFail(t, f.API, f.ctx, a.CommandID).Status)
	// Once resolved, the same calls act.
	f.settle(t, send, h.ConfirmedHandoff, testDigest(send))
	require.Equal(t, 1, stranded())
	status, moved, err := f.API.ParkClaim(f.ctx, a.Request.CommandToken, a.WinningNonce)
	require.NoError(t, err)
	require.True(t, moved)
	require.Equal(t, CommandCancelled, status)
}

// An adapter that held the command but never sent it, because its short
// authorization ran out or its pod is stopping, gives the command back. It
// publishes no answer, so the queue is the only thing that sends it again.
func TestDispatchAdapterForgoneSendRequeues(t *testing.T) {
	for _, begun := range []bool{false, true} {
		t.Run(fmt.Sprint("begun=", begun), func(t *testing.T) {
			f := newDispatchFixture(t)
			broker := f.reserve(t)
			_, err := f.BeginSend(f.ctx, broker)
			require.NoError(t, err)
			f.settle(t, broker, h.ConfirmedHandoff, testDigest(broker))
			f.at(h.LPWAN, h.SiteLPWAN)
			f.request.Body.Binding.RequestID = uuid.NewString()
			f.request.Body.PreviousNonce = broker.Body.Attempts[0].WinningNonce
			send := f.reserve(t)
			var hash h.Digest
			if begun {
				_, err = f.BeginSend(f.ctx, send)
				require.NoError(t, err)
				hash = testDigest(send)
			}
			f.settle(t, send, h.DefinitiveNoSend, hash)
			a := send.Body.Attempts[0]
			got := loadOrFail(t, f.API, f.ctx, a.CommandID)
			require.Equal(t, CommandQueued.String(), got.Status)
			require.False(t, got.SentTime.Valid)
			f.request.Body = h.ReserveRequest{Binding: f.gate.binding(uuid.NewString()), CommandToken: "command",
				PreviousNonce: a.WinningNonce}
			f.at(h.MQTT, h.SiteMQTT)
			_, err = f.BeginSend(f.ctx, f.reserve(t))
			require.NoError(t, err)
		})
	}
}

// A right's wire is given the instant fixed when CD granted it. A sender that
// pauses after the last check, or below it, does not get its budget back by
// re-basing a duration on its own clock: the transport compares that instant
// at the start of the write.
func TestDispatchSendRightKeepsItsOriginalStartDeadline(t *testing.T) {
	t.Cleanup(func() { sendChecked.Store(nil) })
	const pause = 300 * time.Millisecond

	t.Run("a paused sender is handed the granted instant", func(t *testing.T) {
		f := newDispatchFixture(t)
		right, err := f.BeginSend(f.ctx, f.reserve(t))
		require.NoError(t, err)
		// The granted instant cannot be later than this: CD measured the
		// remaining budget before BeginSend returned.
		latest := time.Now().Add(right.Authorization().Body.Remaining)
		sendChecked.Store(new(func() { time.Sleep(pause) }))
		var startBy time.Time
		require.NoError(t, right.Consume(func(at time.Time) error { startBy = at; return nil }))
		require.False(t, startBy.After(latest),
			"the wire was given a start deadline %s past the one CD granted", startBy.Sub(latest))
	})

	t.Run("a sender paused past the granted instant does not start", func(t *testing.T) {
		f := newDispatchFixture(t)
		send := f.reserve(t)
		startBefore := send.Body.Attempts[0].StartBefore // The granted instant is no later.
		right, err := f.BeginSend(f.ctx, send)
		require.NoError(t, err)
		sendChecked.Store(new(func() { time.Sleep(time.Until(startBefore) + pause) }))
		calls := 0
		require.Error(t, right.Consume(func(time.Time) error { calls++; return nil }))
		require.Zero(t, calls, "the wire was called after the start deadline CD granted")
	})
}

func TestConsumeRechecksGateBeforeWire(t *testing.T) {
	for _, change := range []map[string]any{{"state": h.GateSealed}, {"sequence": 2}} {
		f := newDispatchFixture(t)
		send := f.reserve(t)
		right, err := f.BeginSend(f.ctx, send)
		require.NoError(t, err)
		require.NoError(t, f.db.Model(&dispatchGate{}).Where("tenant_id = ?", "acme").Updates(change).Error)
		require.ErrorIs(t, right.Consume(func(time.Time) error {
			t.Fatal("spent a right after its gate changed")
			return nil
		}), errControlDeferred)
	}
}

func TestConsumeBoundsConnectionWaitByStartBudget(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	deadline := send.Body.Attempts[0].StartBefore
	right, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	pool, err := f.db.DB()
	require.NoError(t, err)
	// The fixture holds one anchor connection. Occupy its only other slot.
	conn, err := pool.Conn(f.ctx)
	require.NoError(t, err)
	defer conn.Close()
	done := make(chan error, 1)
	go func() {
		done <- right.Consume(func(time.Time) error { t.Error("expired wire"); return nil })
	}()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorIs(t, err, errControlDeferred)
	case <-time.After(time.Until(deadline) + time.Second):
		t.Fatal("Consume did not bound connection checkout")
	}
	require.NoError(t, conn.Close())
	f.settle(t, send, h.DefinitiveNoSend, testDigest(send))
}

// A host clock behind the database must not replenish the send budget.
func TestReleaseStartByKeepsDatabaseBudget(t *testing.T) {
	sample := time.Now()
	db := sample.UTC().Add(4 * time.Second)
	until, err := releaseStartBy(sample, db, db.Add(time.Second))
	require.NoError(t, err)
	require.Equal(t, sample.Add(time.Second), until, "deadline lost the monotonic database sample")
	_, err = releaseStartBy(sample.Add(-2*time.Second), db, db.Add(time.Second))
	require.ErrorIs(t, err, errControlDeferred, "paused sender regained expired database budget")
}

func TestBrokerSettlementSurvivesLostStatus(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	a := send.Body.Attempts[0]
	right, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	calls := 0
	publish := func(time.Time) error {
		calls++
		row, err := storedAttempt(f.db, a.Request.Binding)
		require.NoError(t, err)
		require.Equal(t, h.Unknown, row.State)
		return context.DeadlineExceeded
	}
	require.ErrorIs(t, right.Consume(publish), context.DeadlineExceeded)
	report := h.Envelope[h.Settlement]{Certificate: send.Certificate, Body: h.Settlement{
		Attempt: a, SendHash: testDigest(send), Outcome: h.Indeterminate, EvidenceHash: h.Digest{2},
	}}
	f.failSign = true
	require.NoError(t, (BrokerSettlementOutbox{Store: f.DispatchStore}).Save(f.ctx, report))
	_, err = f.SettleDispatch(f.ctx, report)
	require.Error(t, err)

	f.failSign = false
	restarted := DispatchStore{API: f.API, Authority: f, Primary: f}
	status, err := restarted.InspectAttempt(f.ctx, h.Envelope[h.AttemptQuery]{
		Certificate: h.Certification{Producer: h.Producer{Workload: h.WorkloadReconciler, BootID: "successor"}},
		Body:        h.AttemptQuery{Binding: a.Request.Binding, Nonce: uuid.NewString()},
	})
	require.NoError(t, err)
	require.Equal(t, h.Unknown, status.Body.State)
	require.Equal(t, a, status.Body.Attempt)
	saved, err := receiptAt(f.db, a.Request.Binding, string(h.OpSettle)+"/"+string(h.Unknown))
	require.NoError(t, err)
	digest := testDigest(report)
	require.Equal(t, digest[:], saved.Digest)
	// The budget has run out, so expiry recovery would match a RESERVED attempt; the attempt that
	// may already have reached the wire is UNKNOWN and is left to the broker's proof.
	require.NoError(t, f.db.Model(&dispatchReservation{}).Where("command_id = ?", a.CommandID).UpdateColumn("start_before", time.Now().Add(-time.Hour)).Error)
	require.NoError(t, restarted.RecoverExpired(f.ctx, a.Request.Binding))
	left, err := storedAttempt(f.db, a.Request.Binding)
	require.NoError(t, err)
	require.Equal(t, h.Unknown, left.State, "expiry recovery discharged an attempt that may have reached the wire")
	_, released, err := f.API.ReleaseClaim(f.ctx, a.CommandID, a.WinningNonce)
	require.NoError(t, err)
	require.False(t, released)
	// Put the command where the site could claim it, so only the unresolved attempt refuses.
	require.NoError(t, f.db.Model(&Command{}).Where("id = ?", a.CommandID).
		Updates(map[string]any{"status": CommandQueued.String(), "dispatch_nonce": nil}).Error)
	f.request.Body.Binding.RequestID = uuid.NewString()
	f.request.Certificate.Producer.BootID = "successor"
	f.request.Body.PreviousNonce = ""
	_, err = restarted.ReserveDispatch(f.ctx, f.request)
	require.ErrorIs(t, err, errControlDeferred)
	require.Equal(t, CommandQueued.String(), loadOrFail(t, f.API, f.ctx, a.CommandID).Status, "the refused reservation claimed the command")
	status, err = restarted.SettleDispatch(f.ctx, report)
	require.NoError(t, err)
	require.Equal(t, h.Unknown, status.Body.State)
	require.Equal(t, 1, calls)
}

func TestBrokerSettlementRequeuesProvenNoSend(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	a := send.Body.Attempts[0]
	_, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	report := h.Envelope[h.Settlement]{Certificate: send.Certificate, Body: h.Settlement{
		Attempt: a, SendHash: testDigest(send), Outcome: h.DefinitiveNoSend, EvidenceHash: h.Digest{2},
	}}
	outbox := BrokerSettlementOutbox{Store: f.DispatchStore}
	f.proof = errors.New("holder cannot prove the send was excluded")
	require.Error(t, outbox.Save(f.ctx, report))
	require.Equal(t, CommandSent.String(), loadOrFail(t, f.API, f.ctx, a.CommandID).Status)

	f.proof = nil
	require.NoError(t, outbox.Save(f.ctx, report))
	require.Equal(t, CommandQueued.String(), loadOrFail(t, f.API, f.ctx, a.CommandID).Status)
	f.request.Body.Binding.RequestID = uuid.NewString()
	f.request.Certificate.Producer.BootID = "successor"
	f.request.Body.PreviousNonce = a.WinningNonce
	retry := f.reserve(t)
	require.NotEqual(t, a.WinningNonce, retry.Body.Attempts[0].WinningNonce)
	right, err := f.BeginSend(f.ctx, retry)
	require.NoError(t, err)
	calls := 0
	require.NoError(t, right.Consume(func(time.Time) error { calls++; return nil }))
	require.Equal(t, 1, calls)
}

func TestBrokerSendRightRefusesAfterReconciliation(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	right, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	status, err := f.ReconcileAttempt(f.ctx, reconciled(send.Body.Attempts[0], h.DefinitiveNoSend))
	require.NoError(t, err)
	require.Equal(t, h.NotSent, status.Body.State)
	calls := 0
	err = right.Consume(func(time.Time) error { calls++; return nil })
	require.ErrorIs(t, err, errControlDeferred)
	require.Zero(t, calls)
}

// A right is spent against every member of a pull, not only the first: any one of them
// may have been moved on since the right was granted.
func TestDispatchPullRightRechecksEveryMember(t *testing.T) {
	f := newDispatchFixture(t)
	enqueueFor(t, f.API, f.ctx, "second", "pump")
	f.at(h.HTTPPull, h.SiteHTTPPull)
	send := f.reserve(t)
	f.request.Body.Binding.RequestID = uuid.NewString()
	f.request.Body.CommandToken = "second"
	second := f.reserve(t).Body.Attempts[0]
	send.Body.Attempts = append(send.Body.Attempts, second)
	right, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	// Only the second member moves (as a takeover's recovery would leave it).
	require.NoError(t, f.db.Model(&dispatchReservation{}).Where("command_id = ?", second.CommandID).
		UpdateColumn("state", h.Unknown).Error)
	sends := 0
	require.ErrorIs(t, right.Consume(func(time.Time) error { sends++; return nil }), errControlDeferred)
	require.Zero(t, sends, "no wire send once any member has moved on")
}

// A command that is no longer the one the attempt recorded is never repaired
// as if it were: the discharge says so instead of reporting success.
func TestDispatchRepairRefusesAChangedCommand(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	id := send.Body.Attempts[0].CommandID
	require.NoError(t, f.db.Model(&Command{}).Where("id = ?", id).UpdateColumn("name", "changed").Error)
	_, err := f.Seal(f.ctx, f.seal)
	require.ErrorIs(t, err, errControlDeferred)
	require.Equal(t, CommandSent.String(), loadOrFail(t, f.API, f.ctx, id).Status, "a changed command is left as it was found")
}

func TestBrokerSettlementRetriesExactReceiptAfterWriteFailure(t *testing.T) {
	f := newDispatchFixture(t)
	send := f.reserve(t)
	a := send.Body.Attempts[0]
	right, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	calls := 0
	require.NoError(t, right.Consume(func(time.Time) error { calls++; return nil }))
	report := h.Envelope[h.Settlement]{Certificate: send.Certificate, Body: h.Settlement{
		Attempt: a, SendHash: testDigest(send), Outcome: h.ConfirmedHandoff, EvidenceHash: h.Digest{2},
	}}
	writes := 0
	require.NoError(t, f.db.Callback().Create().Before("gorm:create").Register("test:transient", func(tx *gorm.DB) {
		if tx.Statement.Table == (handoffReceipt{}).TableName() {
			writes++
			if writes == 1 {
				tx.AddError(&pgconn.PgError{Code: "40001"})
			}
		}
	}))
	ctx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	require.NoError(t, (BrokerSettlementOutbox{Store: f.DispatchStore}).Save(ctx, report))
	row, err := storedAttempt(f.db, a.Request.Binding)
	require.NoError(t, err)
	require.Equal(t, h.HandedOff, row.State)
	saved, err := receiptAt(f.db, a.Request.Binding, string(h.OpSettle)+"/"+string(h.HandedOff))
	require.NoError(t, err)
	digest := testDigest(report)
	require.Equal(t, digest[:], saved.Digest)
	require.Equal(t, 2, writes)
	require.Equal(t, 1, calls)
}

func TestConsumeRefusesChangedDevice(t *testing.T) {
	for _, change := range []string{"primary deletion", "generation changed", "reused device token", "deletion floor", "unit closure", "replacement gate"} {
		t.Run(change, func(t *testing.T) {
			f := newDispatchFixture(t)
			send := f.reserve(t)
			a := send.Body.Attempts[0]
			right, err := f.BeginSend(f.ctx, send)
			require.NoError(t, err)
			switch change {
			case "generation changed":
				f.primaryGeneration++
			case "primary deletion":
				f.pending = true
			case "reused device token":
				f.primaryDeviceID = a.DeviceID + 1
			case "deletion floor":
				_, err := f.API.CancelDeletedDeviceCommands(f.ctx, a.DeviceToken, a.DeviceID, time.Now())
				require.NoError(t, err)
			case "unit closure":
				require.NoError(t, f.db.Model(&Command{}).Where("id = ?", a.CommandID).
					Updates(terminalUpdate(CommandFailed, OutcomeUnknown, nil)).Error)
			case "replacement gate":
				require.NoError(t, f.db.Create(&unitswap.Gate{TenantId: a.Request.Binding.Activation.Tenant,
					DeviceID: uint(a.DeviceID), Generation: 42}).Error)
			}
			calls := 0
			err = right.Consume(func(time.Time) error { calls++; return nil })
			require.ErrorIs(t, err, errControlDeferred)
			require.Zero(t, calls)
		})
	}
}

// Reconciliation is judged against the whole recorded send, and the members of one
// response cannot be reconciled to opposite outcomes.
func TestDispatchReconcileJudgesTheWholeSendAndItsSiblingsAgree(t *testing.T) {
	f := newDispatchFixture(t)
	enqueueFor(t, f.API, f.ctx, "second", "pump")
	f.at(h.HTTPPull, h.SiteHTTPPull)
	send := f.reserve(t)
	f.request.Body.Binding.RequestID = uuid.NewString()
	f.request.Body.CommandToken = "second"
	second := f.reserve(t).Body.Attempts[0]
	send.Body.Attempts = append(send.Body.Attempts, second)
	_, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	first := send.Body.Attempts[0]
	_, err = f.ReconcileAttempt(f.ctx, reconciled(first, h.ConfirmedHandoff))
	require.NoError(t, err)
	require.Len(t, f.provedSend.Attempts, 2, "the evidence sees every member of the send")
	require.Equal(t, send.Body.WireHash, f.provedSend.WireHash)
	_, err = f.ReconcileAttempt(f.ctx, reconciled(second, h.DefinitiveNoSend))
	require.ErrorIs(t, err, errControlDeferred, "one response cannot be both sent and not sent")
	row, err := storedAttempt(f.db, second.Request.Binding)
	require.NoError(t, err)
	require.Equal(t, h.InFlight, row.State)
	_, err = f.ReconcileAttempt(f.ctx, reconciled(second, h.ConfirmedHandoff))
	require.NoError(t, err)
}
