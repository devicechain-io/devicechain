// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/google/uuid"
)

// BrokerHandoff is the in-process integration point for CD's reservation
// owner. Binding reads the current activation, incarnation, placement, erasure
// epochs and gate sequence. ReserveDispatch rechecks them before marking SENT.
type BrokerHandoff struct {
	Client  *cmddownlink.ReservationClient
	Binding func(context.Context) (handoff.Binding, error)
}

// NewBrokerHandoff binds the MQTT sender to the local reservation owner and
// uses the same store for settlement. The caller supplies live boot proofs and
// the store's authoritative primary reader.
func NewBrokerHandoff(store *model.DispatchStore, proofs cmddownlink.ReservationProofs) (*BrokerHandoff, error) {
	if store == nil || store.API == nil || store.Authority == nil || store.Primary == nil {
		return nil, errors.New("broker dispatch reservation owner is incomplete")
	}
	client, err := cmddownlink.NewReservationClient(store, proofs, model.BrokerSettlementOutbox{Store: store})
	if err != nil {
		return nil, err
	}
	return &BrokerHandoff{Client: client, Binding: store.BrokerBinding}, nil
}

// brokerDispatch returns false, nil only for an authoritative SHADOW policy.
func (cproc *CommandDeliveryProcessor) brokerDispatch(ctx context.Context, cmd *model.Command, route routing) (bool, error) {
	policy, ok := cproc.Api.(interface {
		BrokerDispatchEnforced(context.Context) (bool, error)
	})
	if !ok {
		return false, errors.New("broker dispatch policy cannot be verified")
	}
	enforced, err := policy.BrokerDispatchEnforced(ctx)
	if err != nil || !enforced {
		return false, err
	}
	return true, cproc.deliverReservedCommand(ctx, cmd, route)
}

func (cproc *CommandDeliveryProcessor) deliverReservedCommand(ctx context.Context, cmd *model.Command, route routing) error {
	// The envelope can reach an adapter after broker acknowledgement. Do
	// not label a minted adapter route MQTT. An empty header alone does
	// not establish MQTT either: activation requires tenant-wide exclusions.
	// A gateway keeps a command and delivers it later, which no reservation covers.
	if route.transport != "" || route.source != "" || route.gateway != "" {
		return errors.New("adapter command route excluded from enforcement")
	}
	broker := cproc.BrokerHandoff
	writer, ok := cproc.DeviceCommandsWriter.(messaging.CommandSendWriter)
	if broker == nil || broker.Client == nil || broker.Binding == nil || !ok {
		return errors.New("broker dispatch reservation is unavailable")
	}
	ctx, leave, err := cproc.Api.EnterShadowSend(ctx)
	if err != nil {
		return err
	}
	defer leave()
	binding, err := broker.Binding(ctx)
	if err != nil {
		return err
	}
	if binding.Activation.Tenant != cmd.TenantId {
		return errors.New("broker dispatch binding names a different tenant")
	}
	binding.RequestID = uuid.NewString()
	request := handoff.ReserveRequest{
		Binding: binding, CommandToken: cmd.Token,
		Transport: handoff.MQTT, Site: handoff.SiteMQTT,
	}
	if cmd.DispatchNonce.Valid {
		request.PreviousNonce = cmd.DispatchNonce.String
	}
	reservation, err := broker.Client.Reserve(ctx, request)
	if err != nil {
		return fmt.Errorf("reserve broker dispatch %s: %w", binding.RequestID, err)
	}
	attempt := reservation.Attempt()
	var payload []byte
	if cmd.Payload != nil {
		payload = *cmd.Payload
	}
	// CD resolves the incarnation of a row that has none and signs it. This
	// process never resolves one itself, and a recorded one must match.
	// PayloadHash covers the stored payload bytes (empty when absent). The
	// prepared broker writer separately binds the nonce, routing and envelope.
	if attempt.CommandID != cmd.ID || !attempt.CreatedAt.Equal(cmd.CreatedAt) ||
		attempt.DeviceToken != cmd.DeviceToken || attempt.DeviceID == 0 ||
		(cmd.DeviceIncarnation.Valid && attempt.DeviceID != uint64(cmd.DeviceIncarnation.Int64)) || attempt.Point != cmd.Name ||
		attempt.PreviousStatus != cmd.Status || attempt.PayloadHash != sha256.Sum256(payload) ||
		attempt.Effect != cmd.DispatchEffect() ||
		(attempt.Admission.Result != control.OutcomeAdmitted && attempt.Admission.Result != control.OutcomeManualOverHold) {
		return errors.Join(errors.New("broker dispatch reservation names a different command image"), reservation.Cancel(ctx))
	}
	msg, err := cproc.commandMessage(cmd, attempt.WinningNonce, route)
	if err != nil {
		return errors.Join(err, reservation.Cancel(ctx))
	}
	wireHash, publish, err := writer.PrepareDeviceSend(ctx, cmd.DeviceToken, msg)
	if err != nil {
		return errors.Join(err, reservation.Cancel(ctx))
	}
	// A later adapter confirmation needs its own reservation. Error recovery
	// here replays settlement only, using the signed receipt in the outbox.
	if err := reservation.Send(ctx, wireHash, func(startBy time.Time) (outcome handoff.Outcome, evidence handoff.Digest, err error) {
		barrier := messaging.DevicePublishBarrier(cproc.DeviceCommandsWriter)
		defer func() {
			if outcome != handoff.DefinitiveNoSend && (outcome != handoff.ConfirmedHandoff || err != nil) {
				model.ShadowPublishFailed(ctx, barrier)
			}
		}()
		return publish(startBy)
	}); err != nil {
		return fmt.Errorf("broker dispatch %s: %w", binding.RequestID, err)
	}
	return nil
}
