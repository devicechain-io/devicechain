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
	MarkGatewayResponse(ctx context.Context, gateway, commandToken, child, dispatchNonce string,
		success bool, reach model.Reach, payload, errMsg *string) (*model.Command, error)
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
// nothing was sent; after any other result the gateway may have the command.
func (cproc *CommandDeliveryProcessor) sendThroughGateway(ctx context.Context, cmd *model.Command, gateway string, envelope []byte) error {
	if cproc.GatewayCommands == nil {
		return messaging.ErrDevicePublishUnavailable
	}
	err := cproc.GatewayCommands.PublishGatewayCommand(ctx, cmd.TenantId, gateway, cmd.DeviceToken, envelope)
	cproc.countGatewaySend(err, "sent")
	return err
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

// HandleGatewayResponse records one answer a gateway sent for a device behind it. A failure is
// only counted and logged: the gateway keeps the answer and gives it again when the platform
// sends the command again, so nothing here is the last copy.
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
