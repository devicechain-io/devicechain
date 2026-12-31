// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

var ErrBuildingPictureUnavailable = errors.New("building picture is unavailable or has different dimensions")

func lockBuildingEdit(tx *gorm.DB, token, expectedUpdatedAt string) (*Building, error) {
	b, err := lockBuilding(tx, token)
	if err != nil {
		return nil, err
	}
	if err := rdb.RefuseIfMoved(b.UpdatedAt, &expectedUpdatedAt, ErrBuildingConflict); err != nil {
		return nil, err
	}
	// Check the locked draft too. A plain replacement could erase equipment.
	if err := checkStoredPlanAccess(tx.Statement.Context, b.Draft); err != nil {
		return nil, err
	}
	return b, nil
}

func lockPlanFrame(tx *gorm.DB, b *Building, plan *buildingPlan) (*LocalFrame, error) {
	frame, err := rdb.LockPinned[LocalFrame](tx, b.FrameId, "SHARE")
	if err != nil {
		return nil, err
	}
	if plan.Frame.ID != fmt.Sprint(frame.ID) || plan.Frame.Token != frame.Token {
		return nil, ErrBuildingConflict
	}
	return frame, nil
}
