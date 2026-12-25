// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/stretchr/testify/require"
)

func TestBrokerHandoffRefusesAdapterRoute(t *testing.T) {
	for _, route := range []routing{{transport: "integration", source: "integration:radio"}, {transport: "lwm2m"}, {transport: "sparkplug"}, {source: "integration:radio"}} {
		proc, cmd, gate, writer := brokerFixture(t)
		handled, err := proc.brokerDispatch(core.WithTenant(t.Context(), cmd.TenantId), cmd, route)
		require.True(t, handled)
		require.ErrorContains(t, err, "excluded")
		require.Empty(t, gate.calls)
		require.Zero(t, writer.publishes)
	}
}

func TestBrokerHandoffConfirmed(t *testing.T) {
	proc, cmd, gate, writer := brokerFixture(t)
	require.NoError(t, dispatchWithReservations(t, proc, cmd))
	require.Equal(t, []string{"reserve", "prepare", "begin", "publish", "save", "settle", "complete"}, gate.calls)
	require.Equal(t, handoff.HandedOff, gate.state)
	require.Equal(t, handoff.SiteMQTT, gate.attempt.Request.Site)
	require.Equal(t, handoff.MQTT, gate.attempt.Request.Transport)
	require.Equal(t, "old", gate.attempt.Request.PreviousNonce)
	require.Equal(t, "winner", writer.envelope.DispatchNonce)
	require.Equal(t, cmd.DeviceToken, writer.envelope.DeviceToken)
	require.Equal(t, writer.wireHash, gate.begun.Body.WireHash)
	require.Equal(t, gate.sendHash, gate.settlement.Body.SendHash)
	require.Equal(t, writer.ackHash, gate.settlement.Body.EvidenceHash)
	require.Equal(t, 1, writer.publishes)
}

func TestReservedBrokerHandoffEntersPublisherDrain(t *testing.T) {
	proc, cmd, _, writer := brokerFixture(t)
	api := &drainTrackingBrokerAPI{brokerTestAPI: proc.Api.(brokerTestAPI)}
	proc.Api = api
	writer.onPublish = func() {
		require.True(t, api.inFlight, "replacement drain could miss the reserved publisher")
	}
	require.NoError(t, dispatchWithReservations(t, proc, cmd))
	require.False(t, api.inFlight)
}

type drainTrackingBrokerAPI struct {
	brokerTestAPI
	inFlight bool
}

func (api *drainTrackingBrokerAPI) EnterShadowSend(ctx context.Context) (context.Context, func(), error) {
	api.inFlight = true
	return ctx, func() { api.inFlight = false }, nil
}

func TestBrokerHandoffLostAckDoesNotPublishAgain(t *testing.T) {
	proc, cmd, gate, writer := brokerFixture(t)
	writer.publishErr = context.DeadlineExceeded
	gate.loseSettlementReply = true
	err := dispatchWithReservations(t, proc, cmd)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, handoff.Unknown, gate.state)
	require.Equal(t, 1, writer.publishes)
	require.NotNil(t, gate.pending)
	receipt := *gate.pending

	// A second processor visit may still see its old queue image. The
	// unresolved attempt remains authoritative even after an outbox replay.
	require.Error(t, dispatchWithReservations(t, proc, cmd))
	status, err := proc.BrokerHandoff.Client.GetAttempt(t.Context(), gate.attempt.Request.Binding)
	require.NoError(t, err)
	require.Equal(t, handoff.Unknown, status.State)
	require.NoError(t, proc.BrokerHandoff.Client.ReplaySettlement(t.Context(), receipt))
	require.Equal(t, receipt, gate.settlement)
	require.Nil(t, gate.pending)
	require.Error(t, dispatchWithReservations(t, proc, cmd))
	require.Equal(t, 1, writer.publishes)
	require.Equal(t, 1, gate.begins)
}

func TestBrokerHandoffRequiresFreshBegin(t *testing.T) {
	for _, name := range []string{"sealed", "lost begin reply", "missing grant"} {
		t.Run(name, func(t *testing.T) {
			proc, cmd, gate, writer := brokerFixture(t)
			gate.beginFailure = name
			require.Error(t, dispatchWithReservations(t, proc, cmd))
			require.Equal(t, []string{"reserve", "prepare", "begin"}, gate.calls)
			require.Zero(t, writer.publishes)
			require.Nil(t, gate.pending)
		})
	}
}

func TestBrokerReservationCannotBeginTwice(t *testing.T) {
	proc, cmd, gate, writer := brokerFixture(t)
	ctx := t.Context()
	binding, err := proc.BrokerHandoff.Binding(ctx)
	require.NoError(t, err)
	binding.RequestID = "request"
	reservation, err := proc.BrokerHandoff.Client.Reserve(ctx, handoff.ReserveRequest{
		Binding: binding, CommandToken: cmd.Token, Transport: handoff.MQTT, Site: handoff.SiteMQTT,
	})
	require.NoError(t, err)
	msg, err := proc.commandMessage(cmd, reservation.Attempt().WinningNonce, routing{})
	require.NoError(t, err)
	wireHash, publish, err := writer.PrepareDeviceSend(ctx, cmd.DeviceToken, msg)
	require.NoError(t, err)
	writer.publishErr = context.DeadlineExceeded
	require.ErrorIs(t, reservation.Send(ctx, wireHash, publish), context.DeadlineExceeded)
	require.ErrorContains(t, reservation.Send(ctx, wireHash, publish), "already used")
	require.ErrorContains(t, reservation.Cancel(ctx), "already used")
	require.Equal(t, 1, gate.begins)
	require.Equal(t, 1, writer.publishes)
}

func TestBrokerHandoffPreflightRefusalSettlesBeforeBegin(t *testing.T) {
	proc, cmd, gate, writer := brokerFixture(t)
	writer.prepareErr = errors.New("broker connection lacks guarded publishing")
	require.ErrorIs(t, dispatchWithReservations(t, proc, cmd), writer.prepareErr)
	require.Equal(t, []string{"reserve", "prepare", "save", "settle", "complete"}, gate.calls)
	require.Equal(t, handoff.NotSent, gate.state)
	require.Zero(t, writer.publishes)
	require.Equal(t, handoff.Digest{}, gate.settlement.Body.SendHash)
}

func TestBrokerHandoffMissingDependenciesRefuse(t *testing.T) {
	proc, cmd, gate, writer := brokerFixture(t)
	proc.BrokerHandoff = nil
	require.ErrorContains(t, dispatchWithReservations(t, proc, cmd), "reservation is unavailable")
	require.Empty(t, gate.calls)
	require.Zero(t, writer.publishes)
}

// What happened on the wire is recorded even when the caller has gone away.
func TestBrokerHandoffSettlesAfterCallerCancels(t *testing.T) {
	proc, cmd, gate, writer := brokerFixture(t)
	ctx, cancel := context.WithCancel(core.WithTenant(t.Context(), cmd.TenantId))
	writer.onPublish = cancel
	_, err := proc.brokerDispatch(ctx, cmd, routing{})
	require.NoError(t, err)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.Equal(t, handoff.HandedOff, gate.state)
	require.Nil(t, gate.pending)
}

func TestBrokerHandoffErrorNeverConfirms(t *testing.T) {
	proc, cmd, gate, writer := brokerFixture(t)
	writer.confirmAnyway, writer.publishErr = true, errors.New("connection reset")
	require.ErrorIs(t, dispatchWithReservations(t, proc, cmd), writer.publishErr)
	require.Equal(t, handoff.Unknown, gate.state)
}

// A begun grant that never reaches the transport is provably unsent, and stays so.
func TestBrokerHandoffUnusedGrantIsNotSent(t *testing.T) {
	t.Run("callback never invoked", func(t *testing.T) {
		proc, cmd, gate, writer := brokerFixture(t)
		gate.grant = &brokerTestGrant{budget: time.Second, skip: true}
		require.Error(t, dispatchWithReservations(t, proc, cmd))
		require.Equal(t, handoff.NotSent, gate.state)
		require.Equal(t, gate.sendHash, gate.settlement.Body.SendHash)
		require.ErrorContains(t, gate.grant.late(time.Now().Add(time.Second)), "already consumed")
		require.Zero(t, writer.publishes)
	})
	t.Run("budget exhausted", func(t *testing.T) {
		proc, cmd, gate, writer := brokerFixture(t)
		gate.grant = &brokerTestGrant{}
		require.ErrorContains(t, dispatchWithReservations(t, proc, cmd), "expired")
		require.Equal(t, handoff.NotSent, gate.state)
		require.Zero(t, writer.publishes)
	})
}

func TestBrokerHandoffRefusesAnotherReservation(t *testing.T) {
	for name, tamper := range map[string]func(*handoff.Reservation){
		"no budget":         func(r *handoff.Reservation) { r.Remaining = 0 },
		"request id reused": func(r *handoff.Reservation) { r.Attempt.ReservationID = r.Attempt.Request.Binding.RequestID },
		"another effect":    func(r *handoff.Reservation) { r.Attempt.Effect.Kind = control.KindBulk },
		"refused admission": func(r *handoff.Reservation) { r.Attempt.Admission.Result = control.OutcomeWouldRefuse },
	} {
		t.Run(name, func(t *testing.T) {
			proc, cmd, gate, writer := brokerFixture(t)
			gate.reservation = tamper
			require.ErrorContains(t, dispatchWithReservations(t, proc, cmd), "reservation")
			require.NotContains(t, gate.calls, "prepare", "refused before the wire image is built")
			require.Zero(t, gate.begins)
			require.Zero(t, writer.publishes)
		})
	}
	t.Run("no holder identity", func(t *testing.T) {
		proc, cmd, gate, _ := brokerFixture(t)
		gate.attempt.Holder = handoff.Producer{}
		require.ErrorContains(t, dispatchWithReservations(t, proc, cmd), "mismatched reservation")
		require.Zero(t, gate.begins)
	})
	t.Run("no request identity", func(t *testing.T) {
		proc, _, gate, _ := brokerFixture(t)
		_, err := proc.BrokerHandoff.Client.Reserve(t.Context(), handoff.ReserveRequest{})
		require.ErrorContains(t, err, "no request identity")
		_, err = proc.BrokerHandoff.Client.GetAttempt(t.Context(), handoff.Binding{})
		require.ErrorContains(t, err, "no request identity")
		require.Empty(t, gate.calls)
	})
}

func TestBrokerSettlementReplayAnswers(t *testing.T) {
	proc, cmd, gate, writer := brokerFixture(t)
	writer.publishErr = context.DeadlineExceeded
	gate.loseSettlementReply = true
	require.Error(t, dispatchWithReservations(t, proc, cmd))
	receipt := *gate.pending
	client := proc.BrokerHandoff.Client

	forged := receipt
	forged.Body.Outcome = handoff.Outcome(handoff.InFlight)
	before := len(gate.calls)
	require.ErrorContains(t, client.ReplaySettlement(t.Context(), forged), "not a dispatch settlement")
	require.Len(t, gate.calls, before, "never sent to CD")

	// CD still calls it in flight: keep the receipt. Reconciled since: retire it.
	gate.resolved = handoff.InFlight
	require.ErrorContains(t, client.ReplaySettlement(t.Context(), receipt), "did not confirm")
	require.NotNil(t, gate.pending)
	gate.resolved = handoff.HandedOff
	require.NoError(t, client.ReplaySettlement(t.Context(), receipt))
	require.Nil(t, gate.pending)
}

// A grant is used only if CD signed it for this begin and this process.
func TestBrokerHandoffChecksAuthorizationBeforeUse(t *testing.T) {
	for name, tamper := range map[string]func(*handoff.Envelope[handoff.Authorization]){
		"another begin":  func(a *handoff.Envelope[handoff.Authorization]) { a.Body.SendHash[0]++ },
		"another holder": func(a *handoff.Envelope[handoff.Authorization]) { a.Body.Holder.BootID = "restart" },
		"bad signature":  func(a *handoff.Envelope[handoff.Authorization]) { a.Signature = "forged" },
	} {
		t.Run(name, func(t *testing.T) {
			proc, cmd, gate, writer := brokerFixture(t)
			gate.authorization = tamper
			require.ErrorContains(t, dispatchWithReservations(t, proc, cmd), "authorization")
			require.Zero(t, writer.publishes)
			require.False(t, gate.grant.consumed)
			require.Equal(t, handoff.NotSent, gate.state)
			require.Equal(t, gate.sendHash, gate.settlement.Body.SendHash)
			require.False(t, gate.settlement.Body.Rejected, "no server refused it")
		})
	}
}

func TestBrokerHandoffUsesTheSignedIncarnation(t *testing.T) {
	proc, cmd, gate, writer := brokerFixture(t)
	cmd.DeviceIncarnation = sql.NullInt64{}
	require.NoError(t, dispatchWithReservations(t, proc, cmd))
	require.Equal(t, 1, writer.publishes)
	require.False(t, cmd.DeviceIncarnation.Valid, "the row is not resolved here")

	proc, cmd, gate, writer = brokerFixture(t)
	cmd.DeviceIncarnation = sql.NullInt64{}
	gate.attempt.DeviceID = 0
	require.ErrorContains(t, dispatchWithReservations(t, proc, cmd), "different command image")
	require.Zero(t, writer.publishes)

	proc, cmd, gate, writer = brokerFixture(t)
	gate.attempt.DeviceID++
	require.ErrorContains(t, dispatchWithReservations(t, proc, cmd), "different command image")
	require.Zero(t, writer.publishes)
}

// Only an answer to the reconciler's own read carries a nonce.
func TestBrokerStatusWithANonceIsNotForTheHolder(t *testing.T) {
	proc, cmd, gate, _ := brokerFixture(t)
	gate.nonce = "read"
	require.ErrorContains(t, dispatchWithReservations(t, proc, cmd), "did not confirm")
	require.NotNil(t, gate.pending)
	_, err := proc.BrokerHandoff.Client.GetAttempt(t.Context(), gate.attempt.Request.Binding)
	require.ErrorContains(t, err, "mismatched dispatch status")
}

func TestBrokerHandoffBuildGateKeepsShadowPath(t *testing.T) {
	proc, cmd, gate, writer := brokerFixture(t)
	require.NoError(t, proc.deliverCommand(t.Context(), cmd, dispatchPath("sweep"), routing{}))
	require.Empty(t, gate.calls)
	require.Equal(t, 1, writer.legacyPublishes)
	require.Equal(t, "shadow", writer.envelope.DispatchNonce)
}

// A command whose tenant has no credentials yet stays as it was. Nothing is claimed, released or
// counted against it, and the next pass sends it.
func TestBrokerHandoffWaitsForCredentials(t *testing.T) {
	proc, cmd, gate, writer := brokerFixture(t)
	api := &claimWatch{brokerTestAPI: brokerTestAPI{&fakeApi{}}}
	proc.Api = api
	before := *cmd
	gate.unsigned = true
	for range 3 {
		require.Error(t, dispatchWithReservations(t, proc, cmd))
	}
	require.Equal(t, before, *cmd)
	require.Empty(t, gate.calls)
	require.Zero(t, api.changes)
	require.Zero(t, writer.publishes)
	gate.unsigned = false
	require.NoError(t, dispatchWithReservations(t, proc, cmd))
	require.Equal(t, 1, writer.publishes)
}

type claimWatch struct {
	brokerTestAPI
	changes int
}

func (a *claimWatch) MarkSent(context.Context, uint) (string, bool, error) {
	a.changes++
	return "", false, nil
}

func (a *claimWatch) ReleaseClaim(context.Context, uint, string) (model.CommandStatus, bool, error) {
	a.changes++
	return "", false, nil
}

// A tenant in SHADOW never asks for credentials.
func TestShadowTenantNeedsNoCredentials(t *testing.T) {
	proc, cmd, gate, _ := brokerFixture(t)
	proc.Api = shadowAPI{brokerTestAPI{&fakeApi{}}}
	gate.unsigned = true
	handled, err := proc.brokerDispatch(core.WithTenant(t.Context(), cmd.TenantId), cmd, routing{})
	require.NoError(t, err)
	require.False(t, handled, "the usual path sends it")
	require.Zero(t, gate.asked)
}

type shadowAPI struct{ brokerTestAPI }

func (shadowAPI) BrokerDispatchEnforced(context.Context) (bool, error) { return false, nil }

func dispatchWithReservations(t *testing.T, proc *CommandDeliveryProcessor, cmd *model.Command) error {
	t.Helper()
	handled, err := proc.brokerDispatch(core.WithTenant(t.Context(), cmd.TenantId), cmd, routing{})
	require.True(t, handled)
	return err
}

type brokerTestAPI struct{ *fakeApi }

func (brokerTestAPI) BrokerDispatchEnforced(context.Context) (bool, error) { return true, nil }
func (brokerTestAPI) MarkSent(context.Context, uint) (string, bool, error) {
	return "shadow", true, nil
}

func brokerFixture(t *testing.T) (*CommandDeliveryProcessor, *model.Command, *brokerTestGate, *brokerTestWriter) {
	t.Helper()
	cmd := &model.Command{
		DeviceToken:       "pump",
		DeviceIncarnation: sql.NullInt64{Int64: 12, Valid: true},
		Name:              "stop",
		Status:            model.CommandQueued.String(),
		DispatchNonce:     sql.NullString{String: "old", Valid: true},
	}
	cmd.ID = 7
	cmd.CreatedAt = time.Now().UTC().Truncate(time.Microsecond)
	cmd.TenantId = "acme"
	cmd.Token = "cmd"
	gate := &brokerTestGate{
		t: t, sendHash: sha256.Sum256([]byte("signed begin")),
		attempt: handoff.Attempt{
			ReservationID: "reservation", WinningNonce: "winner",
			CommandID: cmd.ID, CreatedAt: cmd.CreatedAt,
			DeviceToken: cmd.DeviceToken, DeviceID: uint64(cmd.DeviceIncarnation.Int64),
			Point: cmd.Name, PreviousStatus: cmd.Status, PayloadHash: sha256.Sum256(nil),
			Holder: handoff.Producer{BootID: "boot"},
			Effect: cmd.DispatchEffect(), Admission: handoff.Admission{Result: control.OutcomeAdmitted},
		},
	}
	client, err := cmddownlink.NewReservationClient(gate, gate, gate)
	require.NoError(t, err)
	writer := &brokerTestWriter{gate: gate, ackHash: sha256.Sum256([]byte("ack"))}
	return &CommandDeliveryProcessor{
		Api: brokerTestAPI{&fakeApi{}}, DeviceCommandsWriter: writer,
		BrokerHandoff: &BrokerHandoff{
			Client: client,
			Binding: func(context.Context) (handoff.Binding, error) {
				return handoff.Binding{
					Activation:  control.PolicyStamp{Tenant: cmd.TenantId, Epoch: 1, Revision: 1},
					Incarnation: 1, GateSequence: 1,
				}, nil
			},
		},
	}, cmd, gate, writer
}

type brokerTestGate struct {
	t                   *testing.T
	calls               []string
	state               handoff.AttemptState
	attempt             handoff.Attempt
	begun               handoff.Envelope[handoff.Send]
	sendHash            handoff.Digest
	settlement          handoff.Envelope[handoff.Settlement]
	pending             *handoff.Envelope[handoff.Settlement]
	begins              int
	beginFailure        string
	loseSettlementReply bool
	reservation         func(*handoff.Reservation)
	signedRequest       handoff.Envelope[handoff.ReserveRequest]
	grant               *brokerTestGrant
	resolved            handoff.AttemptState
	authorization       func(*handoff.Envelope[handoff.Authorization])
	nonce               string
	unsigned            bool // no credentials yet
	asked               int
}

func (g *brokerTestGate) ReserveDispatch(_ context.Context, req handoff.Envelope[handoff.ReserveRequest]) (handoff.Envelope[handoff.Reservation], error) {
	g.calls = append(g.calls, "reserve")
	if g.state != "" {
		return handoff.Envelope[handoff.Reservation]{}, errors.New("command already has a broker attempt")
	}
	g.attempt.Request = req.Body
	g.state = handoff.Reserved
	reply := handoff.Reservation{Attempt: g.attempt, Remaining: time.Second}
	if g.reservation != nil {
		g.reservation(&reply)
		g.attempt = reply.Attempt
	}
	return handoff.Envelope[handoff.Reservation]{Body: reply}, nil
}

func (g *brokerTestGate) BeginSend(_ context.Context, req handoff.Envelope[handoff.Send]) (handoff.SendOnce, error) {
	g.calls = append(g.calls, "begin")
	g.begins++
	require.Equal(g.t, handoff.Reserved, g.state)
	require.Equal(g.t, []handoff.Attempt{g.attempt}, req.Body.Attempts)
	g.begun = req
	switch g.beginFailure {
	case "sealed":
		return nil, errors.New("gate sealed")
	case "lost begin reply":
		g.state = handoff.InFlight
		return nil, context.DeadlineExceeded
	case "missing grant":
		return nil, nil
	}
	g.state = handoff.InFlight
	if g.grant == nil {
		g.grant = &brokerTestGrant{budget: time.Second}
	}
	g.grant.auth = handoff.Envelope[handoff.Authorization]{Signature: "cd", Body: handoff.Authorization{
		SendHash: g.sendHash, Holder: g.attempt.Holder, Remaining: time.Second}}
	if g.authorization != nil {
		g.authorization(&g.grant.auth)
	}
	return g.grant, nil
}

// dispositionFor is the disposition CD signs beside a state: every status carries one.
func dispositionFor(s handoff.AttemptState) handoff.Disposition {
	if s == handoff.HandedOff {
		return handoff.Disposition{Kind: handoff.Confirmed}
	}
	return handoff.Disposition{Kind: handoff.NoHandoff}
}

func (g *brokerTestGate) SettleDispatch(_ context.Context, receipt handoff.Envelope[handoff.Settlement]) (handoff.Envelope[handoff.Status], error) {
	g.calls = append(g.calls, "settle")
	require.NotNil(g.t, g.pending)
	require.Equal(g.t, *g.pending, receipt)
	g.settlement = receipt
	g.state = handoff.AttemptState(receipt.Body.Outcome)
	if g.loseSettlementReply {
		g.loseSettlementReply = false
		return handoff.Envelope[handoff.Status]{}, context.DeadlineExceeded
	}
	if g.resolved != "" {
		g.state = g.resolved
	}
	return handoff.Envelope[handoff.Status]{Body: handoff.Status{Attempt: g.attempt, State: g.state, Disposition: dispositionFor(g.state), Nonce: g.nonce}}, nil
}

func (g *brokerTestGate) GetDispatchAttempt(_ context.Context, req handoff.Envelope[handoff.Binding]) (handoff.Envelope[handoff.Status], error) {
	require.Equal(g.t, g.attempt.Request.Binding, req.Body)
	return handoff.Envelope[handoff.Status]{Body: handoff.Status{Attempt: g.attempt, State: g.state, Disposition: dispositionFor(g.state), Nonce: g.nonce}}, nil
}

func (g *brokerTestGate) SignReserve(_ context.Context, body handoff.ReserveRequest) (handoff.Envelope[handoff.ReserveRequest], error) {
	g.asked++
	if g.unsigned {
		return handoff.Envelope[handoff.ReserveRequest]{}, errors.New("no credentials yet")
	}
	g.signedRequest = handoff.Envelope[handoff.ReserveRequest]{
		Body: body, Signature: "reserve signature", Certificate: handoff.Certification{Producer: g.attempt.Holder},
	}
	return g.signedRequest, nil
}
func (g *brokerTestGate) VerifyReservation(_ context.Context, _ handoff.Envelope[handoff.Reservation], request handoff.Envelope[handoff.ReserveRequest]) error {
	require.Equal(g.t, g.signedRequest, request)
	return nil
}
func (g *brokerTestGate) SignBegin(_ context.Context, body handoff.Send) (handoff.Envelope[handoff.Send], handoff.Digest, error) {
	return handoff.Envelope[handoff.Send]{Body: body}, g.sendHash, nil
}
func (g *brokerTestGate) VerifyAuthorization(_ context.Context, reply handoff.Envelope[handoff.Authorization], begin handoff.Envelope[handoff.Send]) error {
	require.Equal(g.t, g.begun, begin)
	if reply.Signature != "cd" {
		return errors.New("authorization signature is not CD's")
	}
	return nil
}
func (g *brokerTestGate) SignSettlement(ctx context.Context, body handoff.Settlement) (handoff.Envelope[handoff.Settlement], error) {
	if err := ctx.Err(); err != nil {
		return handoff.Envelope[handoff.Settlement]{}, err
	}
	return handoff.Envelope[handoff.Settlement]{Body: body, Signature: "settlement signature"}, nil
}
func (g *brokerTestGate) SignStatusQuery(_ context.Context, body handoff.Binding) (handoff.Envelope[handoff.Binding], error) {
	return handoff.Envelope[handoff.Binding]{
		Body: body, Certificate: handoff.Certification{Producer: g.attempt.Holder},
	}, nil
}
func (g *brokerTestGate) VerifyStatus(context.Context, handoff.Envelope[handoff.Status], handoff.Binding) error {
	return nil
}
func (g *brokerTestGate) Save(_ context.Context, receipt handoff.Envelope[handoff.Settlement]) error {
	g.calls = append(g.calls, "save")
	g.pending = &receipt
	return nil
}
func (g *brokerTestGate) Complete(_ context.Context, receipt handoff.Envelope[handoff.Settlement]) error {
	g.calls = append(g.calls, "complete")
	require.Equal(g.t, *g.pending, receipt)
	g.pending = nil
	return nil
}

type brokerTestGrant struct {
	consumed bool
	budget   time.Duration
	skip     bool // return without invoking the send
	late     func(time.Time) error
	auth     handoff.Envelope[handoff.Authorization]
}

func (g *brokerTestGrant) Authorization() handoff.Envelope[handoff.Authorization] { return g.auth }

func (g *brokerTestGrant) Consume(send func(time.Time) error) error {
	if g.consumed {
		return errors.New("begin already consumed")
	}
	g.consumed = true
	if g.skip {
		g.late = send
		return nil
	}
	return send(time.Now().Add(g.budget))
}

type brokerTestWriter struct {
	messaging.MessageWriter
	gate            *brokerTestGate
	envelope        deliveryEnvelope
	wireHash        handoff.Digest
	ackHash         handoff.Digest
	prepareErr      error
	publishErr      error
	confirmAnyway   bool
	onPublish       func()
	publishes       int
	legacyPublishes int
}

func (w *brokerTestWriter) PrepareDeviceSend(_ context.Context, device string, msg messaging.Message) (handoff.Digest,
	func(time.Time) (handoff.Outcome, handoff.Digest, error), error) {
	w.gate.calls = append(w.gate.calls, "prepare")
	if w.prepareErr != nil {
		return handoff.Digest{}, nil, w.prepareErr
	}
	require.NoError(w.gate.t, json.Unmarshal(msg.Value, &w.envelope))
	require.Equal(w.gate.t, device, w.envelope.DeviceToken)
	w.wireHash = sha256.Sum256(msg.Value)
	return w.wireHash, func(startBy time.Time) (handoff.Outcome, handoff.Digest, error) {
		w.gate.calls = append(w.gate.calls, "publish")
		w.publishes++
		require.True(w.gate.t, time.Now().Before(startBy), "publish called at or after its start deadline")
		if w.onPublish != nil {
			w.onPublish()
		}
		if w.confirmAnyway {
			return handoff.ConfirmedHandoff, w.ackHash, w.publishErr
		}
		if w.publishErr != nil {
			return handoff.Indeterminate, handoff.Digest{}, w.publishErr
		}
		return handoff.ConfirmedHandoff, w.ackHash, nil
	}, nil
}

func (w *brokerTestWriter) WriteToDevice(_ context.Context, _ string, msgs ...messaging.Message) error {
	w.legacyPublishes++
	return json.Unmarshal(msgs[0].Value, &w.envelope)
}
func (w *brokerTestWriter) HandleResponse(error) {}
