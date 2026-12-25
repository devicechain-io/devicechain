// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/rs/zerolog/log"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/streams"

	"github.com/devicechain-io/dc-command-delivery/model"
)

// GatewayCommandSender sends one command envelope for child through its gateway
// (messaging.GatewayCommandPublisher).
type GatewayCommandSender interface {
	PublishGatewayCommand(ctx context.Context, tenant, gateway, child string, body []byte) error
}

// gatewayStore is what the gateway route keeps beside a command. *model.Api implements it.
type gatewayStore interface {
	GatewayRepeatTenants(ctx context.Context, now time.Time) ([]string, error)
	DueGatewayRepeats(ctx context.Context, now time.Time, limit int) ([]model.CommandGatewayDispatch, error)
	GatewayConnected(ctx context.Context, gateway string, now time.Time) error
	ReadyGatewayRepeats(ctx context.Context, due []model.CommandGatewayDispatch, now time.Time) ([]model.GatewayRepeat, error)
	ClaimGatewayRepeat(ctx context.Context, d model.CommandGatewayDispatch, now time.Time) (bool, error)
	TakeBackGatewayDispatch(ctx context.Context, id uint, nonce string) (bool, error)
	RescheduleGatewayRepeats(ctx context.Context, ds []model.CommandGatewayDispatch, at *time.Time) error
	MarkGatewayResponse(ctx context.Context, gateway, commandToken, child, dispatchNonce string,
		success bool, reach model.Reach, payload, errMsg *string) (*model.Command, error)
	BrokerDispatchEnforced(ctx context.Context) (bool, error)
}

// gatewayEnvelope adds what only a gateway reads to a device's command envelope: when the command
// expires, because the gateway may hold it, the agent store and the device it is for, and whether
// it was sent before. The gateway forwards the envelope, and a device ignores fields it does not
// know.
func gatewayEnvelope(cmd *model.Command, envelope []byte, storeID string, deviceID uint64, repeated bool) ([]byte, error) {
	var fields map[string]any
	dec := json.NewDecoder(bytes.NewReader(envelope))
	dec.UseNumber()
	if err := dec.Decode(&fields); err != nil {
		return nil, err
	}
	fields["storeId"], fields["deviceIncarnation"] = storeID, strconv.FormatUint(deviceID, 10)
	if cmd.ExpiresAt.Valid {
		fields["expiresAt"] = cmd.ExpiresAt.Time.UTC().Format(time.RFC3339Nano)
	}
	if repeated {
		fields["repeated"] = true
	}
	return json.Marshal(fields)
}

// gatewayNow asks which gateway carries the command's device at this moment. It answers false when
// that is not gateway any more, or the device is not the one the command was made for.
func (cproc *CommandDeliveryProcessor) gatewayNow(ctx context.Context, cmd *model.Command, gateway string) (model.GatewayDispatch, bool, error) {
	if cproc.Gateways == nil {
		return model.GatewayDispatch{}, false, errors.New("nobody can say which gateway carries a device")
	}
	g, err := cproc.Gateways.CurrentGateway(ctx, cmd.DeviceToken)
	ok := err == nil && g.Token == gateway && g.StoreID != "" && g.Enabled &&
		(!cmd.DeviceIncarnation.Valid || uint64(cmd.DeviceIncarnation.Int64) == g.DeviceID)
	return model.GatewayDispatch{Token: g.Token, StoreID: g.StoreID, DeviceID: g.DeviceID}, ok, err
}

// sendThroughGateway publishes a command to its gateway. Only ErrDevicePublishUnavailable says that
// nothing was sent; after any other error the gateway may have the command.
func (cproc *CommandDeliveryProcessor) sendThroughGateway(ctx context.Context, cmd *model.Command, gateway string, envelope []byte) error {
	if cproc.GatewayCommands == nil {
		return messaging.ErrDevicePublishUnavailable
	}
	err := cproc.GatewayCommands.PublishGatewayCommand(ctx, cmd.TenantId, gateway, cmd.DeviceToken, envelope)
	cproc.countGatewaySend(err, "sent")
	return err
}

// deferClaim puts a claimed command back in the queue when its publish reached nobody. A command
// that was meanwhile repeated to its gateway stays sent.
func (cproc *CommandDeliveryProcessor) deferClaim(ctx context.Context, cmd *model.Command, nonce string, route routing) error {
	if route.gateway != "" {
		store, ok := cproc.Api.(gatewayStore)
		if !ok {
			return errors.New("nobody can say whether the gateway command was repeated")
		}
		if free, err := store.TakeBackGatewayDispatch(ctx, cmd.ID, nonce); err != nil || !free {
			return err
		}
	}
	return cproc.Api.DeferClaim(ctx, cmd.ID, nonce)
}

func (cproc *CommandDeliveryProcessor) countGatewaySend(err error, sent string) {
	switch {
	case err == nil:
		incrLabel(cproc.GatewayCommandsTotal, sent)
	case errors.Is(err, messaging.ErrDevicePublishUnavailable):
		incrLabel(cproc.GatewayCommandsTotal, "not_listening")
	default:
		incrLabel(cproc.GatewayCommandsTotal, "unconfirmed")
	}
}

// gatewayRepeatLimit is how many commands one sweep repeats for one tenant. The rest are the
// longest overdue next time.
const gatewayRepeatLimit = 100

// gatewayTenantBudget is how long one tenant's repeats may take before the next tenant's turn. The
// ones left over stay the longest overdue and go first in the next sweep.
var gatewayTenantBudget = 3 * time.Second

// repeatGatewayCommands sends commands to their gateways again when no answer has come.
//
// The broker hands a command to a connected gateway once and keeps no copy, and it keeps no copy
// of the answer for this service either. One repeat covers both losses: a gateway that never got
// the command takes it now, and one that did answers again without acting twice, because the
// repeat is the SAME dispatch (same token, same nonce, same store). Callers hold the sweep lock.
func (cproc *CommandDeliveryProcessor) repeatGatewayCommands(ctx context.Context, now time.Time) {
	store, ok := cproc.Api.(gatewayStore)
	if !ok || cproc.GatewayCommands == nil {
		return
	}
	tenants, err := store.GatewayRepeatTenants(ctx, now)
	if err != nil {
		log.Error().Err(err).Msg("Could not read the gateway commands to send again; the next sweep will.")
		return
	}
	if _, err := core.ForEachTenant(ctx, tenants, func(ctx context.Context, tenant string) error {
		if cproc.tenantDeleted(tenant) {
			return nil
		}
		err := cproc.repeatTenantGatewayCommands(ctx, store, now)
		if err != nil {
			log.Warn().Err(err).Str("tenant", tenant).
				Msg("Could not send every overdue command to its gateway again; a later sweep will.")
		}
		return err
	}); err != nil {
		log.Error().Err(err).Msg("The pass that sends gateway commands again did not finish.")
	}
}

// repeatTenantGatewayCommands repeats one tenant's overdue dispatches.
func (cproc *CommandDeliveryProcessor) repeatTenantGatewayCommands(ctx context.Context, store gatewayStore, now time.Time) error {
	later := now.Add(model.GatewayRepeatAfter)
	due, err := store.DueGatewayRepeats(ctx, now, gatewayRepeatLimit)
	if err != nil {
		return err
	}
	ready, err := store.ReadyGatewayRepeats(ctx, due, now)
	if err != nil {
		return err
	}
	var waiting []model.CommandGatewayDispatch
	var failed error
	silent := map[string]bool{}
	started := time.Now()
	for i, repeat := range ready {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if i > 0 && time.Since(started) >= gatewayTenantBudget {
			break
		}
		gateway := repeat.Dispatch.Gateway
		if silent[gateway] {
			waiting = append(waiting, repeat.Dispatch)
			continue
		}
		answering, err := cproc.repeatGatewayCommand(ctx, store, repeat, now, later)
		silent[gateway] = !answering
		failed = errors.Join(failed, err)
	}
	return errors.Join(failed, store.RescheduleGatewayRepeats(ctx, waiting, &later))
}

// repeatGatewayCommand sends one dispatch again, if its device is still behind that gateway and the
// agent there still has the store it was sent to. Otherwise the command keeps waiting for the
// answer to what was sent. It answers false when the gateway did not take it, or when the tenant
// enforces claims and may not use a gateway: that speaks for everything else due at that gateway.
func (cproc *CommandDeliveryProcessor) repeatGatewayCommand(ctx context.Context, store gatewayStore,
	repeat model.GatewayRepeat, now, later time.Time) (bool, error) {
	d := repeat.Dispatch
	msg, err := cproc.commandMessage(repeat.Command, d.DispatchNonce, routing{gateway: d.Gateway})
	if err != nil {
		return true, err
	}
	body, err := gatewayEnvelope(repeat.Command, msg.Value, d.StoreId, d.DeviceId, true)
	if err != nil {
		return true, err
	}
	to, same, err := cproc.gatewayNow(ctx, repeat.Command, d.Gateway)
	if err != nil {
		return false, errors.Join(err, store.RescheduleGatewayRepeats(ctx, []model.CommandGatewayDispatch{d}, &later))
	}
	enforced, err := store.BrokerDispatchEnforced(ctx)
	if err != nil {
		return true, err
	}
	if enforced || !same || to.StoreID != d.StoreId || to.DeviceID != d.DeviceId {
		return !enforced, store.RescheduleGatewayRepeats(ctx, []model.CommandGatewayDispatch{d}, &later)
	}
	// The assignment can still change in the milliseconds between that answer and this claim.
	if claimed, err := store.ClaimGatewayRepeat(ctx, d, now); err != nil || !claimed {
		return true, err
	}
	err = cproc.GatewayCommands.PublishGatewayCommand(ctx, d.TenantId, d.Gateway, repeat.Command.DeviceToken, body)
	cproc.countGatewaySend(err, "repeated")
	if errors.Is(err, messaging.ErrDevicePublishUnavailable) {
		return false, store.RescheduleGatewayRepeats(ctx, []model.CommandGatewayDispatch{d}, &later)
	}
	return err == nil, err
}

// HandleGatewayReport hears every device's reports for one thing: an edge agent that has just
// connected. A report nobody heard costs time only, because the repeats go on as scheduled.
func (cproc *CommandDeliveryProcessor) HandleGatewayReport(ctx context.Context, subject string, body []byte) {
	if !bytes.Contains(body, []byte(ota.KindEdgeStatus)) {
		return
	}
	report, err := ota.DecodeDeviceReport(body)
	if err != nil || report.EdgeStatus == nil || !report.EdgeStatus.Agent.Connected {
		return
	}
	tenantCtx, tenant, ok := messaging.TenantContextFromSubject(ctx, subject)
	gateway, parsed := messaging.ParseDeviceFromScopedSubject(subject, streams.DeviceReports)
	store, stored := cproc.Api.(gatewayStore)
	if !ok || !parsed || !stored || cproc.tenantDeleted(tenant) {
		return
	}
	if err := store.GatewayConnected(tenantCtx, gateway, time.Now()); err != nil {
		log.Warn().Err(err).Str("tenant", tenant).Str("gateway", gateway).
			Msg("Could not make a connected gateway's open commands due; they are sent again as scheduled.")
	}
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
