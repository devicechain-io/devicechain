// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// FleetDevicesSetEnabledIntent sets an absolute state. False is part of the contract.
type FleetDevicesSetEnabledIntent struct {
	Enabled bool `json:"enabled"`
}

const FleetLineEnabledUnchanged = "ENABLED_UNCHANGED"

// postFleetEnabledOnTx runs under the device row lock and the posting fence.
// The claim, state generation and session kick must all commit together.
func (api *Api) postFleetEnabledOnTx(tx *gorm.DB, op *FleetOperation, line *FleetOperationLine, dev *Device, lease FleetLease) (FleetPostResult, error) {
	if op.ReversalOf.Valid || line.ReversesLineId.Valid {
		return FleetPostResult{}, errors.New("devices.setEnabled cannot post a reversal")
	}
	var intent FleetDevicesSetEnabledIntent
	if err := json.Unmarshal([]byte(op.Intent), &intent); err != nil {
		return FleetPostResult{}, err
	}
	// Never interpret missing, null, duplicate or unknown fields as a disable.
	canonical, err := ledger.Canonical(intent)
	if err != nil || string(canonical) != op.Intent {
		return FleetPostResult{}, errors.New("invalid stored devices.setEnabled intent")
	}
	enabled := !dev.IsDisabled()
	if intent.Enabled == enabled {
		return fleetSkipUnchangedOnTx(tx, line.ID, FleetLineEnabledUnchanged, lease)
	}
	prior := fleetEnabledImage(enabled, dev.StateGeneration.Int64)
	now := time.Now()
	dev.DisabledAt, err = applyEnabled(dcgraphql.OptionalBoolOf(intent.Enabled), dev.DisabledAt, now)
	if err != nil {
		return FleetPostResult{}, err
	}
	dev.ExpectedSince = sql.NullTime{Time: nextMembershipInstant(dev, now), Valid: true}
	if fleetEffectHook != nil {
		fleetEffectHook()
	}
	res := rdb.AdvancingFrom(tx, dev.UpdatedAt).Model(dev).Omit(clause.Associations).
		Where("id = ?", dev.ID).Updates(map[string]any{
		"disabled_at":      dev.DisabledAt,
		"expected_since":   dev.ExpectedSince,
		"state_generation": gorm.Expr("COALESCE(state_generation, 0) + 1"),
	})
	if res.Error != nil {
		return FleetPostResult{}, res.Error
	}
	if res.RowsAffected != 1 {
		return FleetPostResult{}, gorm.ErrRecordNotFound
	}
	if err := api.syncDeviceKickOnTx(tx, dev, dev.IsDisabled()); err != nil {
		return FleetPostResult{}, err
	}
	posted := fleetEnabledImage(intent.Enabled, prior.Generation+1)
	if err := fleetClaimPostedOnTx(tx, op, line.ID, prior, posted, sql.NullInt64{}); err != nil {
		return FleetPostResult{}, err
	}
	return FleetPostResult{Outcome: FleetPosted}, fleetCheckPostLease(lease, tx)
}

func fleetEnabledImage(enabled bool, generation int64) fleetValueImage {
	value := strconv.FormatBool(enabled)
	return fleetValueImage{Present: true, ValueType: string(AttributeValueBoolean), Value: &value, Generation: generation}
}
