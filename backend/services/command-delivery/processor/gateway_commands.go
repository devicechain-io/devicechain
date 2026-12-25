// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/rs/zerolog/log"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"

	"github.com/devicechain-io/dc-command-delivery/model"
)

// GatewayCommandSender sends one command envelope for child through its gateway
// (messaging.GatewayCommandPublisher).
type GatewayCommandSender interface {
	PublishGatewayCommand(ctx context.Context, tenant, gateway, child string, body []byte) error
}

// gatewayStore is what the gateway route keeps beside a command. *model.Api implements it.
type gatewayStore interface {
	GatewayPublishUncertain(ctx context.Context, id uint, nonce string) error
	GatewayFirstSent(ctx context.Context, id uint) (sql.NullTime, error)
	DueGatewayRepeats(ctx context.Context, now time.Time, limit int) ([]model.CommandGatewayDispatch, error)
	ClaimGatewayRepeat(ctx context.Context, d model.CommandGatewayDispatch, now time.Time) (*model.GatewayRepeat, error)
	RescheduleGatewayRepeat(ctx context.Context, d model.CommandGatewayDispatch, repeats int, at *time.Time) error
	MarkGatewayResponse(ctx context.Context, gateway, commandToken, child, dispatchNonce string,
		success bool, reach model.Reach, payload, errMsg *string) (*model.Command, error)
	BrokerDispatchEnforced(ctx context.Context) (bool, error)
}

// withGatewayFields adds what only a gateway reads to a device's command envelope. The gateway
// forwards the envelope, and a device ignores fields it does not know.
func withGatewayFields(envelope []byte, expiresAt, firstSentAt sql.NullTime) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(envelope, &fields); err != nil {
		return nil, err
	}
	for name, at := range map[string]sql.NullTime{"expiresAt": expiresAt, "firstSentAt": firstSentAt} {
		if at.Valid {
			fields[name], _ = json.Marshal(at.Time.UTC().Format(time.RFC3339Nano))
		}
	}
	return json.Marshal(fields)
}

// gatewayEnvelope is the envelope of a fresh dispatch through a gateway: when the command
// expires, because the gateway may hold it, and since when an earlier attempt may have arrived.
func (cproc *CommandDeliveryProcessor) gatewayEnvelope(ctx context.Context, cmd *model.Command, envelope []byte) ([]byte, error) {
	store, ok := cproc.Api.(gatewayStore)
	if !ok {
		return nil, errors.New("no store for commands sent through a gateway")
	}
	first, err := store.GatewayFirstSent(ctx, cmd.ID)
	if err != nil {
		return nil, err
	}
	return withGatewayFields(envelope, cmd.ExpiresAt, first)
}

// sendThroughGateway publishes a claimed command to its gateway. A failure that may still have
// reached the gateway is recorded before the caller releases the claim.
func (cproc *CommandDeliveryProcessor) sendThroughGateway(ctx context.Context, cmd *model.Command, gateway, nonce string, envelope []byte) error {
	if cproc.GatewayCommands == nil {
		return messaging.ErrDevicePublishUnavailable
	}
	err := cproc.GatewayCommands.PublishGatewayCommand(ctx, cmd.TenantId, gateway, cmd.DeviceToken, envelope)
	if err == nil {
		incrLabel(cproc.GatewayCommandsTotal, "sent")
		return nil
	}
	if errors.Is(err, messaging.ErrDevicePublishUnavailable) {
		incrLabel(cproc.GatewayCommandsTotal, "not_listening")
		return err
	}
	incrLabel(cproc.GatewayCommandsTotal, "unconfirmed")
	if store, ok := cproc.Api.(gatewayStore); ok {
		if rerr := store.GatewayPublishUncertain(ctx, cmd.ID, nonce); rerr != nil {
			log.Error().Err(rerr).Str("command", cmd.Token).
				Msg("Could not record that a gateway may already hold this command.")
			return errors.Join(err, rerr)
		}
	}
	return err
}

// gatewayRepeatLimit bounds one sweep's repeats. The rest are the longest overdue next time.
const gatewayRepeatLimit = 200

// repeatGatewayCommands sends commands to their gateways again when no answer has come.
//
// The broker hands a command to a connected gateway once and keeps no copy, and it keeps no copy
// of the answer for this service either. One repeat covers both losses: a gateway that never got
// the command takes it now, and one that did answers again without acting twice, because the
// repeat is the SAME dispatch (same token, same nonce). Callers hold the sweep lock.
func (cproc *CommandDeliveryProcessor) repeatGatewayCommands(ctx context.Context, now time.Time) {
	store, ok := cproc.Api.(gatewayStore)
	if !ok || cproc.GatewayCommands == nil {
		return
	}
	// System context: this finds overdue dispatches of every tenant. Each is then handled in its own.
	due, err := store.DueGatewayRepeats(core.WithSystemContext(ctx), now, gatewayRepeatLimit)
	if err != nil {
		log.Error().Err(err).Msg("Could not read the gateway commands to send again; the next sweep will.")
		return
	}
	silent := map[string]bool{}
	for _, d := range due {
		if ctx.Err() != nil {
			return
		}
		if cproc.tenantDeleted(d.TenantId) {
			continue
		}
		if err := cproc.repeatGatewayCommand(core.WithTenant(ctx, d.TenantId), store, d, now, silent); err != nil {
			log.Warn().Err(err).Str("tenant", d.TenantId).Str("gateway", d.Gateway).Uint("command", d.CommandID).
				Msg("Could not send a command to its gateway again; a later sweep will.")
		}
	}
}

func (cproc *CommandDeliveryProcessor) repeatGatewayCommand(ctx context.Context, store gatewayStore,
	d model.CommandGatewayDispatch, now time.Time, silent map[string]bool) error {
	later := now.Add(model.GatewayRepeatAfter)
	link := d.TenantId + "/" + d.Gateway
	enforced, err := store.BrokerDispatchEnforced(ctx)
	if err != nil {
		return err
	}
	if enforced || silent[link] {
		return store.RescheduleGatewayRepeat(ctx, d, d.Repeats, &later)
	}
	repeat, err := store.ClaimGatewayRepeat(ctx, d, now)
	if err != nil || repeat == nil {
		return err
	}
	msg, err := cproc.commandMessage(repeat.Command, d.DispatchNonce, routing{gateway: d.Gateway})
	if err != nil {
		return err
	}
	body, err := withGatewayFields(msg.Value, repeat.Command.ExpiresAt, repeat.FirstSentAt)
	if err != nil {
		return err
	}
	err = cproc.GatewayCommands.PublishGatewayCommand(ctx, d.TenantId, d.Gateway, repeat.Command.DeviceToken, body)
	if errors.Is(err, messaging.ErrDevicePublishUnavailable) {
		silent[link] = true
		incrLabel(cproc.GatewayCommandsTotal, "not_listening")
		return store.RescheduleGatewayRepeat(ctx, d, d.Repeats, &later)
	}
	if err != nil {
		incrLabel(cproc.GatewayCommandsTotal, "unconfirmed")
		return err
	}
	incrLabel(cproc.GatewayCommandsTotal, "repeated")
	return nil
}

// HandleGatewayResponse records one answer a gateway sent for a device behind it. A failure is
// only counted and logged: the gateway keeps the answer and gives it again when the platform
// repeats the command, so nothing here is the last copy.
func (cproc *CommandDeliveryProcessor) HandleGatewayResponse(ctx context.Context, subject string, body []byte) {
	tenantCtx, tenant, ok := messaging.TenantContextFromSubject(ctx, subject)
	gateway, child, parsed := messaging.ParseGatewayChildSubject(subject, messaging.SegmentResponses)
	store, stored := cproc.Api.(gatewayStore)
	var response responseEnvelope
	if !ok || !parsed || !stored || json.Unmarshal(body, &response) != nil {
		incrLabel(cproc.GatewayResponsesTotal, "refused")
		log.Warn().Str("subject", subject).Msg("Skipping an unreadable answer from a gateway")
		return
	}
	_, err := store.MarkGatewayResponse(tenantCtx, gateway, response.CommandToken, child, response.DispatchNonce,
		response.Success, normalizeReach(response.Reach), responsePayloadText(response.Payload), response.Error)
	if err == nil {
		incrLabel(cproc.GatewayResponsesTotal, "recorded")
		return
	}
	result := "failed"
	for _, final := range []error{gorm.ErrRecordNotFound, model.ErrNotTheCommandsGateway, model.ErrResponderNotCommandOwner,
		model.ErrResponseMissingNonce, model.ErrResponseNonceMismatch, model.ErrCommandNotAnswerable} {
		if errors.Is(err, final) {
			result = "refused"
		}
	}
	incrLabel(cproc.GatewayResponsesTotal, result)
	log.Warn().Err(err).Str("tenant", tenant).Str("gateway", gateway).Str("device", child).
		Str("command", response.CommandToken).Str("result", result).Msg("Did not record a gateway's answer to a command")
}
