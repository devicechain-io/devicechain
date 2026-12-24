// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/gorm"
)

type commandReissue struct {
	of             uint
	includeUnknown bool
}

// ReissueCommand copies the operation and applies today's direct-enqueue policy.
func (api *Api) ReissueCommand(ctx context.Context, token string, of uint, includeUnknown bool) (*Command, error) {
	if api.Replacement == nil {
		return nil, rejected(RejectRetryNotEligible, "physical unit replacement is unavailable")
	}
	request := &CommandCreateRequest{Token: token, reissue: &commandReissue{of, includeUnknown}}
	cmd, err := api.CreateCommand(ctx, request)
	if err != nil {
		// A winner can commit before a concurrent request reaches a gate or ceiling.
		if existing, replay, probeErr := api.commandReplay(ctx, request); replay {
			return existing, probeErr
		}
	}
	return cmd, err
}

func (api *Api) commandReplay(ctx context.Context, request *CommandCreateRequest) (*Command, bool, error) {
	cmd, found, err := api.liveCommandByToken(ctx, request.Token)
	if err != nil || !found || request.reissue == nil {
		return cmd, found, err
	}
	binding, err := api.CommandUnitByID(ctx, cmd.ID)
	if err != nil {
		return nil, false, err
	}
	if !binding.ReissuedFromID.Valid || uint(binding.ReissuedFromID.Int64) != request.reissue.of {
		return nil, false, rejected(RejectTokenInUse, "command token %q is already in use", request.Token)
	}
	return cmd, true, nil
}

func (api *Api) prepareReissue(ctx context.Context, request *CommandCreateRequest) (*Command, CommandUnit, error) {
	original, err := api.loadCommand(ctx, request.reissue.of)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = rejected(RejectRetryOriginalNotFound, "there is no such command to reissue")
	}
	if err != nil {
		return nil, CommandUnit{}, err
	}
	if !CommandStatus(original.Status).Terminal() {
		return nil, CommandUnit{}, rejected(RejectRetryNotEligible, "the original command is still in flight")
	}
	unknown := !original.Outcome.Valid || retryNeedsAcknowledgement(CommandOutcome(original.Outcome.String))
	if unknown && !request.reissue.includeUnknown {
		return nil, CommandUnit{}, rejected(RejectRetryUnknownNotAcknowledged, "the original command may already have run")
	}
	request.DeviceToken, request.Name = original.DeviceToken, original.Name
	if original.Payload != nil {
		payload := string(*original.Payload)
		request.Payload = &payload
	}
	if original.DeliveryMode.Valid {
		request.DeliveryMode = &original.DeliveryMode.String
	}
	if original.MaxAttempts.Valid {
		request.MaxAttempts = &original.MaxAttempts.Int32
	}
	binding, err := api.CommandUnitByID(ctx, original.ID)
	return original, binding, err
}

func isReplacementOf(cmd *Command, binding CommandUnit, device, generation uint) bool {
	if !cmd.DeviceIncarnation.Valid || uint(cmd.DeviceIncarnation.Int64) != device || generation == 0 {
		return false
	}
	if binding.UnitGeneration.Valid {
		return uint(binding.UnitGeneration.Int64) < generation
	}
	// The replacement owner can close legacy work with no recorded generation.
	return binding.ClosingOperation.Valid
}

func (api *Api) CommandUnitByID(ctx context.Context, id uint) (CommandUnit, error) {
	var binding CommandUnit
	err := api.RDB.DB(ctx).Where("command_id = ?", id).Limit(1).Find(&binding).Error
	return binding, err
}

// CanReissue is a local hint. Enqueue resolves the device afresh and locks the
// exact generation it was given, regardless of what the operator last saw.
func (api *Api) CanReissue(ctx context.Context, cmd *Command) (bool, error) {
	if api.Replacement == nil || !CommandStatus(cmd.Status).Terminal() || !cmd.DeviceIncarnation.Valid {
		return false, nil
	}
	var gate unitswap.Gate
	err := api.RDB.DB(tenantWideReadContext(ctx)).Where("tenant_id = ? AND device_id = ? AND released_at IS NOT NULL",
		cmd.TenantId, cmd.DeviceIncarnation.Int64).Limit(1).Find(&gate).Error
	if err != nil || gate.Generation == 0 {
		return false, err
	}
	binding, err := api.CommandUnitByID(ctx, cmd.ID)
	return isReplacementOf(cmd, binding, gate.DeviceID, gate.Generation), err
}
