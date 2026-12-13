// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/ledger"
	"gorm.io/gorm"
)

// FleetGroupsMembershipIntent sets one static group's membership for each explicit device.
type FleetGroupsMembershipIntent struct {
	GroupToken string `json:"groupToken"`
	Action     string `json:"action"`
}

const (
	FleetLineGroupUnavailable    = "GROUP_UNAVAILABLE"
	FleetLineMembershipUnchanged = "MEMBERSHIP_UNCHANGED"
	fleetGroupUnavailableDetail  = "the group is not an available static device group"
)

func normalizeFleetGroupsMembership(in FleetGroupsMembershipIntent) (FleetGroupsMembershipIntent, error) {
	in.GroupToken = strings.TrimSpace(in.GroupToken)
	if in.GroupToken == "" || !utf8.ValidString(in.GroupToken) || utf8.RuneCountInString(in.GroupToken) > 128 || strings.ContainsRune(in.GroupToken, 0) {
		return in, fleetErr(FleetCodeInvalidRequest, "groupsMembership.groupToken must be a valid group token")
	}
	if in.Action != "ADD" && in.Action != "REMOVE" {
		return in, fleetErr(FleetCodeInvalidRequest, "groupsMembership.action must be ADD or REMOVE")
	}
	return in, nil
}

// This is a read-only admission check. The primitive repeats it under the group fence.
func validateFleetMembershipGroup(db *gorm.DB, token string) error {
	if core.IsSystemContext(db.Statement.Context) {
		return core.ErrNoTenant
	}
	err := db.Select("id").Where("token = ? AND membership_mode = ? AND member_type = ? AND access_scope_at IS NULL",
		token, MembershipStatic, string(entity.TypeDevice)).Take(&EntityGroup{}).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fleetErr(FleetLineGroupUnavailable, fleetGroupUnavailableDetail)
	}
	return err
}

func postFleetMembershipOnTx(tx *gorm.DB, op *FleetOperation, line *FleetOperationLine, deviceID uint, lease FleetLease) (FleetPostResult, error) {
	if op.ReversalOf.Valid || line.ReversesLineId.Valid {
		return FleetPostResult{}, errors.New("groups.membership cannot post a reversal")
	}
	var intent FleetGroupsMembershipIntent
	if err := json.Unmarshal([]byte(op.Intent), &intent); err != nil {
		return FleetPostResult{}, err
	}
	intent, err := normalizeFleetGroupsMembership(intent)
	if err != nil {
		return FleetPostResult{}, err
	}
	// Reject duplicate or unknown fields and any drift from the sealed representation.
	canonical, err := ledger.Canonical(intent)
	if err != nil || string(canonical) != op.Intent {
		return FleetPostResult{}, errors.New("invalid stored groups.membership intent")
	}
	change, err := setStaticDeviceMembershipOnTx(tx, intent.GroupToken, deviceID, intent.Action == "ADD")
	if err != nil {
		return FleetPostResult{}, err
	}
	if change.before == change.after {
		return fleetSkipUnchangedOnTx(tx, line.ID, FleetLineMembershipUnchanged, lease)
	}
	prior := fleetEnabledImage(change.before, change.beforeGeneration)
	posted := fleetEnabledImage(change.after, change.afterGeneration)
	if err := fleetClaimPostedOnTx(tx, op, line.ID, prior, posted, sql.NullInt64{}); err != nil {
		return FleetPostResult{}, err
	}
	return FleetPostResult{Outcome: FleetPosted}, fleetCheckPostLease(lease, tx)
}
