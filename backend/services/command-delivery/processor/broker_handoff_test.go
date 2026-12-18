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

func TestBrokerHandoffBuildGateKeepsShadowPath(t *testing.T) {
	proc, cmd, gate, writer := brokerFixture(t)
	require.NoError(t, proc.deliverCommand(t.Context(), cmd, dispatchPath("sweep"), routing{}))
	require.Empty(t, gate.calls)
	require.Equal(t, 1, writer.legacyPublishes)
	require.Equal(t, "shadow", writer.envelope.DispatchNonce)
}

func dispatchWithReservations(t *testing.T, proc *CommandDeliveryProcessor, cmd *model.Command) error {
	t.Helper()
	handled, err := proc.brokerDispatch(core.WithTenant(t.Context(), cmd.TenantId), cmd, routing{})
	require.True(t, handled)
	return err
}

type brokerTestAPI struct{ model.CommandDeliveryApi }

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
		},
	}
	client, err := cmddownlink.NewReservationClient(gate, gate, gate)
	require.NoError(t, err)
	writer := &brokerTestWriter{gate: gate, ackHash: sha256.Sum256([]byte("ack"))}
	return &CommandDeliveryProcessor{
		Api: brokerTestAPI{}, DeviceCommandsWriter: writer,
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
}

func (g *brokerTestGate) ReserveDispatch(_ context.Context, req handoff.Envelope[handoff.ReserveRequest]) (handoff.Envelope[handoff.Reservation], error) {
	g.calls = append(g.calls, "reserve")
	if g.state != "" {
		return handoff.Envelope[handoff.Reservation]{}, errors.New("command already has a broker attempt")
	}
	g.attempt.Request = req.Body
	g.state = handoff.Reserved
	return handoff.Envelope[handoff.Reservation]{
		Body: handoff.Reservation{Attempt: g.attempt, Remaining: time.Second},
	}, nil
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
	return &brokerTestGrant{}, nil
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
	return handoff.Envelope[handoff.Status]{Body: handoff.Status{Attempt: g.attempt, State: g.state}}, nil
}

func (g *brokerTestGate) GetDispatchAttempt(_ context.Context, req handoff.Envelope[handoff.Binding]) (handoff.Envelope[handoff.Status], error) {
	require.Equal(g.t, g.attempt.Request.Binding, req.Body)
	return handoff.Envelope[handoff.Status]{Body: handoff.Status{Attempt: g.attempt, State: g.state}}, nil
}

func (g *brokerTestGate) SignReserve(_ context.Context, body handoff.ReserveRequest) (handoff.Envelope[handoff.ReserveRequest], error) {
	return handoff.Envelope[handoff.ReserveRequest]{
		Body: body, Certificate: handoff.Certification{Producer: g.attempt.Holder},
	}, nil
}
func (g *brokerTestGate) VerifyReservation(context.Context, handoff.Envelope[handoff.Reservation], handoff.ReserveRequest) error {
	return nil
}
func (g *brokerTestGate) SignBegin(_ context.Context, body handoff.Send) (handoff.Envelope[handoff.Send], handoff.Digest, error) {
	return handoff.Envelope[handoff.Send]{Body: body}, g.sendHash, nil
}
func (g *brokerTestGate) SignSettlement(_ context.Context, body handoff.Settlement) (handoff.Envelope[handoff.Settlement], error) {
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

type brokerTestGrant struct{ consumed bool }

func (g *brokerTestGrant) Consume(send func(time.Duration) error) error {
	if g.consumed {
		return errors.New("begin already consumed")
	}
	g.consumed = true
	return send(time.Second)
}

type brokerTestWriter struct {
	messaging.MessageWriter
	gate            *brokerTestGate
	envelope        deliveryEnvelope
	wireHash        handoff.Digest
	ackHash         handoff.Digest
	prepareErr      error
	publishErr      error
	publishes       int
	legacyPublishes int
}

func (w *brokerTestWriter) PrepareDeviceSend(_ context.Context, device string, msg messaging.Message) (handoff.Digest,
	func(time.Duration) (handoff.Outcome, handoff.Digest, error), error) {
	w.gate.calls = append(w.gate.calls, "prepare")
	if w.prepareErr != nil {
		return handoff.Digest{}, nil, w.prepareErr
	}
	require.NoError(w.gate.t, json.Unmarshal(msg.Value, &w.envelope))
	require.Equal(w.gate.t, device, w.envelope.DeviceToken)
	w.wireHash = sha256.Sum256(msg.Value)
	return w.wireHash, func(budget time.Duration) (handoff.Outcome, handoff.Digest, error) {
		w.gate.calls = append(w.gate.calls, "publish")
		w.publishes++
		require.Positive(w.gate.t, budget)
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
