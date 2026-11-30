// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// fleetPlannedRemains replaced `count(PLANNED) == 0` in the driver pass and under the DISPATCHED
// fence. It must give that comparison's answer in every case: lines still PLANNED, an operation
// with no lines at all, and one whose lines all rest in the other posting states. Another
// operation's PLANNED lines never count.
func TestFleetPlannedRemainsAnswersLikeTheCountItReplaced(t *testing.T) {
	e := driveFixture(t, 3, FleetSafetyRequest{})
	db := e.api.RDB.DB(e.ctx)
	count := func(opID uint) bool {
		var n int64
		require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id = ? AND posting = ?", opID, FleetPostingPlanned).Count(&n).Error)
		return n > 0
	}
	check := func(opID uint, want bool, why string) {
		t.Helper()
		got, err := fleetPlannedRemains(db, opID)
		require.NoError(t, err)
		require.Equal(t, want, got, why)
		require.Equal(t, count(opID), got, "%s: the count it replaced answers the same", why)
	}

	check(e.op.ID, true, "three PLANNED lines")

	empty := FleetOperation{Token: "empty", Dispatch: FleetDispatchRunning, DriverProtocol: 1}
	require.NoError(t, db.Create(&empty).Error)
	check(empty.ID, false, "an operation with no lines")

	var lines []FleetOperationLine
	require.NoError(t, db.Where("operation_id = ?", e.op.ID).Order("ordinal").Find(&lines).Error)
	require.Len(t, lines, 3)
	others := []string{"POSTED", "REFUSED", "SKIPPED", "CANCELLED", "DISPATCHING", "POSTING_UNKNOWN"}
	sys := e.api.RDB.DB(core.WithSystemContext(e.ctx))
	for i, posting := range others {
		require.NoError(t, sys.Model(&FleetOperationLine{}).Where("id = ?", lines[0].ID).Update("posting", posting).Error)
		check(e.op.ID, true, "one line "+posting+", two still PLANNED")
		require.NoError(t, sys.Model(&FleetOperationLine{}).Where("id IN ?", []uint{lines[1].ID, lines[2].ID}).
			Update("posting", others[(i+1)%len(others)]).Error)
		check(e.op.ID, false, "no line PLANNED, the last one "+posting)
		require.NoError(t, sys.Model(&FleetOperationLine{}).Where("operation_id = ?", e.op.ID).Update("posting", FleetPostingPlanned).Error)
		check(e.op.ID, true, "PLANNED again")
	}

	// The operation's lines all leave PLANNED; the other operation's PLANNED line must not count.
	require.NoError(t, sys.Model(&FleetOperationLine{}).Where("operation_id = ?", e.op.ID).Update("posting", "POSTED").Error)
	require.NoError(t, db.Create(&FleetOperationLine{OperationId: int64(empty.ID), Ordinal: 1, Posting: FleetPostingPlanned}).Error)
	check(empty.ID, true, "the other operation's own PLANNED line")
	check(e.op.ID, false, "another operation's PLANNED line is not this one's")
}
