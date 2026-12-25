// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/handoff"
)

// A reservation for anything but the exact candidate never reaches the device.
func TestReservedPullRefusesAnotherCommandImage(t *testing.T) {
	for name, tamper := range map[string]func(*handoff.Attempt){
		"replacement device": func(a *handoff.Attempt) { a.DeviceID = 25 },
		"unknown device":     func(a *handoff.Attempt) { a.DeviceID = 0 },
		"another point":      func(a *handoff.Attempt) { a.Point = "unlock" },
		"another effect":     func(a *handoff.Attempt) { a.Effect.Kind = control.KindBulk },
		"another payload":    func(a *handoff.Attempt) { a.PayloadHash[0]++ },
		"no reservation":     func(a *handoff.Attempt) { a.ReservationID = "" },
		"refused admission":  func(a *handoff.Attempt) { a.Admission.Result = control.OutcomeWouldRefuse },
	} {
		t.Run(name, func(t *testing.T) {
			api, ctx, client, fake := pullHandoffFixture(t)
			client.Proofs = trustingPullProofs{fake}
			enqueuePull(t, api, ctx, "one", nil, nil)
			require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Where("token = ?", "one").Update("device_incarnation", 1).Error)
			fake.tamper = tamper
			w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
			started, err := api.serveReservedPull(ctx, w, "d", 0, client)
			require.Error(t, err)
			require.False(t, started)
			require.Zero(t, w.writes)
			require.Empty(t, fake.beginCalls)
			require.Empty(t, fake.settled, "no receipt is signed for an attempt that was not requested")
		})
	}
}

// trustingPullProofs leaves the payload digest to the caller's own comparison.
type trustingPullProofs struct{ *pullHandoffFake }

func (trustingPullProofs) VerifyReservation(context.Context, handoff.Envelope[handoff.ReserveRequest], handoff.Envelope[handoff.Reservation], []byte) error {
	return nil
}

func TestReservedPullWritesOnceWhenTheGrantIsReused(t *testing.T) {
	api, ctx, client, fake := pullHandoffFixture(t)
	enqueuePull(t, api, ctx, "one", nil, nil)
	fake.consumeTwice = true
	w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
	started, err := api.serveReservedPull(ctx, w, "d", 0, client)
	require.ErrorContains(t, err, "already consumed")
	require.True(t, started)
	require.Equal(t, 1, w.writes)
	require.Equal(t, handoff.Indeterminate, fake.settled[0].Outcome)
}

// A grant is used only if CD signed it for this begin and this process.
func TestReservedPullChecksAuthorizationBeforeUse(t *testing.T) {
	for name, tamper := range map[string]func(*handoff.Envelope[handoff.Authorization]){
		"another begin":  func(a *handoff.Envelope[handoff.Authorization]) { a.Body.SendHash[0]++ },
		"another holder": func(a *handoff.Envelope[handoff.Authorization]) { a.Body.Holder.BootID = "restart" },
		"bad signature":  func(a *handoff.Envelope[handoff.Authorization]) { a.Signature = "forged" },
	} {
		t.Run(name, func(t *testing.T) {
			api, ctx, client, fake := pullHandoffFixture(t)
			for _, token := range []string{"one", "two"} {
				enqueuePull(t, api, ctx, token, nil, nil)
			}
			fake.authorization = tamper
			w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
			started, err := api.serveReservedPull(ctx, w, "d", 0, client)
			require.ErrorContains(t, err, "authorization")
			require.False(t, started)
			require.Zero(t, w.writes)
			require.False(t, fake.grant.used)
			require.Len(t, fake.settled, 2, "every member is released")
			for _, s := range fake.settled {
				require.Equal(t, handoff.DefinitiveNoSend, s.Outcome)
				require.Equal(t, fake.beginHash(fake.beginCalls[0]), s.SendHash)
				require.False(t, s.Rejected, "no server refused it")
			}
		})
	}
}

func TestReservedPullUsesTheSignedIncarnation(t *testing.T) {
	api, ctx, client, fake := pullHandoffFixture(t)
	enqueuePull(t, api, ctx, "one", nil, nil)
	require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Where("token = ?", "one").Update("device_incarnation", nil).Error)
	w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
	started, err := api.serveReservedPull(ctx, w, "d", 0, client)
	require.NoError(t, err)
	require.True(t, started)
	require.EqualValues(t, 1, fake.settled[0].Attempt.DeviceID, "the incarnation CD signed")
}

func TestReservedPullNeverStartsWithoutASendDigest(t *testing.T) {
	api, ctx, client, fake := pullHandoffFixture(t)
	enqueuePull(t, api, ctx, "one", nil, nil)
	fake.zeroSendHash = true
	w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
	started, err := api.serveReservedPull(ctx, w, "d", 0, client)
	require.ErrorContains(t, err, "no signed digest")
	require.False(t, started)
	require.Zero(t, w.writes)
	require.Empty(t, fake.beginCalls)
	require.Equal(t, handoff.DefinitiveNoSend, fake.settled[0].Outcome)
}

// An answer that does not confirm this attempt and outcome keeps the receipt.
func TestReservedPullKeepsAnUnconfirmedReceipt(t *testing.T) {
	for name, tamper := range map[string]func(*handoff.Status){
		"empty reply":     func(s *handoff.Status) { *s = handoff.Status{} },
		"still in flight": func(s *handoff.Status) { s.State = handoff.InFlight },
		"not its nonce":   func(s *handoff.Status) { s.Nonce = "read" },
		"other attempt":   func(s *handoff.Status) { s.Attempt.CommandID++ },
	} {
		t.Run(name, func(t *testing.T) {
			api, ctx, client, fake := pullHandoffFixture(t)
			enqueuePull(t, api, ctx, "one", nil, nil)
			fake.tamperStatus = tamper
			w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
			started, err := api.serveReservedPull(ctx, w, "d", 0, client)
			require.ErrorContains(t, err, "submitting HTTP pull settlement")
			require.True(t, started)
			require.Len(t, fake.outbox, 1)
			require.Zero(t, fake.completed)
		})
	}
	require.True(t, settlementStands(handoff.Indeterminate, handoff.HandedOff), "reconciled since")
	require.False(t, settlementStands(handoff.DefinitiveNoSend, handoff.HandedOff))
}

// storePullClient pulls through the actual reservation store. Signatures are the
// store fixture's, so this proves the durable transitions and not authentication.
func storePullClient(t *testing.T) (*dispatchFixture, PullHandoffClient, *pullHandoffFake) {
	t.Helper()
	f := newDispatchFixture(t)
	fake := &pullHandoffFake{t: t, api: f.API}
	binding := f.gate.binding("")
	return f, PullHandoffClient{Reservations: f.DispatchStore, Proofs: storePullProofs{fake}, Outbox: fake, Binding: binding}, fake
}

type storePullProofs struct{ *pullHandoffFake }

func (p storePullProofs) SignReserve(ctx context.Context, r handoff.ReserveRequest) (handoff.Envelope[handoff.ReserveRequest], error) {
	e, err := p.pullHandoffFake.SignReserve(ctx, r)
	e.ValidUntil = time.Now().Add(time.Minute)
	return e, err
}

func (p storePullProofs) SignBegin(_ context.Context, send handoff.Send) (handoff.Envelope[handoff.Send], handoff.Digest, error) {
	e := handoff.Envelope[handoff.Send]{Body: send, ValidUntil: time.Now().Add(time.Minute),
		Certificate: handoff.Certification{Producer: send.Attempts[0].Holder}}
	return e, testDigest(e), nil
}

func (storePullProofs) VerifyAuthorization(context.Context, handoff.Envelope[handoff.Authorization], handoff.Envelope[handoff.Send]) error {
	return nil // the store fixture signs nothing real; Grants is still checked
}

func (p storePullProofs) SignSettlement(ctx context.Context, s handoff.Settlement, ev PullHandoffEvidence) (handoff.Envelope[handoff.Settlement], error) {
	e, err := p.pullHandoffFake.SignSettlement(ctx, s, ev)
	e.Certificate.Producer = s.Attempt.Holder
	return e, err
}

func TestExcludedSitesCannotReserveOrBegin(t *testing.T) {
	f, client, _ := storePullClient(t)
	f.API.qualifyAdapterSites = false
	w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
	started, err := f.API.ServeReservedPull(f.ctx, w, "pump", 0, client)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, started)
	require.Zero(t, w.writes)
	for site, transport := range map[handoff.Site]handoff.Transport{
		handoff.SiteHTTPPull: handoff.HTTPPull, handoff.SiteLPWAN: handoff.LPWAN,
		handoff.SiteSparkplugLive: handoff.Sparkplug, handoff.SiteSparkplugWake: handoff.Sparkplug,
		handoff.SiteLwM2MLive: handoff.LwM2M, handoff.SiteLwM2MWake: handoff.LwM2M,
	} {
		t.Run(string(site), func(t *testing.T) {
			f := newDispatchFixture(t)
			f.API.qualifyAdapterSites = false
			switch site {
			case handoff.SiteLPWAN, handoff.SiteSparkplugLive, handoff.SiteLwM2MLive:
				broker := f.reserve(t)
				_, err := f.BeginSend(f.ctx, broker)
				require.NoError(t, err)
				f.settle(t, broker, handoff.ConfirmedHandoff, testDigest(broker))
				f.request.Body.Binding.RequestID = uuid.NewString()
				f.request.Body.PreviousNonce = broker.Body.Attempts[0].WinningNonce
			}
			f.at(transport, site)
			before := f.reads.Load()
			_, err := f.ReserveDispatch(f.ctx, f.request)
			require.ErrorIs(t, err, errControlDeferred)
			require.Equal(t, before, f.reads.Load())

			// A different build already reserved it. Recheck before authorizing the wire.
			f.API.qualifyAdapterSites = true
			send := f.reserve(t)
			f.API.qualifyAdapterSites = false
			once, err := f.BeginSend(f.ctx, send)
			require.ErrorIs(t, err, errControlDeferred)
			require.Nil(t, once)
			f.API.qualifyAdapterSites = true
			_, err = f.BeginSend(f.ctx, send)
			require.NoError(t, err)
		})
	}
}

func TestReservedPullThroughTheDispatchStore(t *testing.T) {
	f, client, fake := storePullClient(t)
	w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
	started, err := f.API.ServeReservedPull(f.ctx, w, "pump", 0, client)
	require.NoError(t, err)
	require.True(t, started)
	require.Contains(t, w.Body.String(), `"token":"command"`)
	require.Equal(t, 1, fake.completed)
	var r dispatchReservation
	require.NoError(t, f.db.Take(&r).Error)
	require.Equal(t, handoff.HandedOff, r.State)
	idle, err := dispatchIdle(f.db, "acme")
	require.NoError(t, err)
	require.True(t, idle)
}

func TestReservedPullNeedsTheCurrentActivation(t *testing.T) {
	f, client, _ := storePullClient(t)
	refused := func(api *Api, ctx context.Context, client PullHandoffClient) {
		t.Helper()
		w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
		started, err := api.ServeReservedPull(ctx, w, "pump", 0, client)
		require.ErrorContains(t, err, "current enforcing activation")
		require.False(t, started)
		require.Zero(t, w.writes)
		require.Zero(t, f.reads.Load())
	}
	stale := client
	stale.Binding.Activation.Revision--
	refused(f.API, f.ctx, stale)
	// The build switch is closed: an otherwise valid client is refused.
	boundary := f.API.commandBoundary
	f.API.commandBoundary = nil
	refused(f.API, f.ctx, client)
	f.API.commandBoundary = boundary
}

func TestLegacyPullHandsNothingToAnEnforcingTenant(t *testing.T) {
	f := newDispatchFixture(t)
	f.API.syncDispatchTenant(f.ctx, 0, []uint{1}, time.Now(), &failedTurns{}) // a current verdict is not a hand-off right
	got, err := f.API.PullCommands(f.ctx, "pump", 0)
	require.NoError(t, err)
	require.Empty(t, got)
	assertStatus(t, f.API, f.ctx, "command", CommandQueued)
}

// The outcome NOT_DELIVERED would be false while a begun write is unresolved.
func TestUnresolvedHandoffIsNeverCalledUndelivered(t *testing.T) {
	for _, state := range []handoff.AttemptState{handoff.InFlight, handoff.Unknown, handoff.NotSent} {
		unresolved := state != handoff.NotSent
		fixture := func(t *testing.T) (*dispatchFixture, uint) {
			f := newDispatchFixture(t)
			c := loadByToken(t, f, "command")
			require.NoError(t, f.db.Model(&Command{}).Where("id = ?", c.ID).UpdateColumns(map[string]any{"status": CommandSent.String(),
				"dispatch_nonce": "n", "delivery_attempts": DefaultPullMaxAttempts, "sent_time": time.Now().Add(-2 * PullAckWait)}).Error)
			require.NoError(t, f.db.Create(&dispatchReservation{TenantId: "acme", Incarnation: 1, RequestID: uuid.NewString(),
				ReservationID: uuid.NewString(), WinningNonce: "n", Sequence: 1, CommandID: c.ID, Device: c.DeviceToken, State: state}).Error)
			return f, c.ID
		}
		t.Run("exhausted/"+string(state), func(t *testing.T) {
			f, _ := fixture(t)
			n, err := f.API.FailUnacknowledgedPulls(f.ctx, "", time.Now())
			require.NoError(t, err)
			require.Equal(t, !unresolved, n == 1)
		})
		t.Run("cancelled batch/"+string(state), func(t *testing.T) {
			f, id := fixture(t)
			now := sql.NullTime{Time: time.Now(), Valid: true}
			b := CommandBatch{CancelledAt: now, OriginClass: sql.NullString{String: string(control.ClassManual), Valid: true}}
			b.Token, b.TenantId = "batch", "acme"
			require.NoError(t, f.db.Create(&b).Error)
			require.NoError(t, f.db.Model(&Command{}).Where("id = ?", id).UpdateColumn("batch_id", b.ID).Error)
			stopped, err := f.API.stopCancelledBatchCommand(f.ctx, "id = ?", []any{id})
			require.NoError(t, err)
			require.Equal(t, !unresolved, stopped)
		})
	}
}

// A pull settles every hand-out of a called-off batch, so none is offered again.
func TestCancelledBatchStopsEveryHandOutOfTheDevice(t *testing.T) {
	f := newDispatchFixture(t)
	b := CommandBatch{CancelledAt: sql.NullTime{Time: time.Now(), Valid: true},
		OriginClass: sql.NullString{String: string(control.ClassManual), Valid: true}}
	b.Token, b.TenantId = "batch", "acme"
	require.NoError(t, f.db.Create(&b).Error)
	first := loadByToken(t, f, "command")
	second := *first
	second.ID, second.Token = 0, "second"
	require.NoError(t, f.db.Create(&second).Error)
	tokens := []string{"command", "second"}
	require.NoError(t, f.db.Model(&Command{}).Where("token IN ?", tokens).UpdateColumns(map[string]any{
		"status": CommandSent.String(), "batch_id": b.ID, "delivery_attempts": 1}).Error)
	_, err := f.API.stopCancelledBatchCommand(f.ctx, "device_token = ?", []any{"pump"})
	require.NoError(t, err)
	for _, token := range tokens {
		assertStatus(t, f.API, f.ctx, token, CommandCancelled)
	}
}

func loadByToken(t *testing.T, f *dispatchFixture, token string) *Command {
	t.Helper()
	rows, err := f.API.CommandsByToken(f.ctx, []string{token})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	return rows[0]
}
