// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package model

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/ledger"
)

// Two replicas drive one bulk command change while its device is deleted: PostgreSQL's locks, the
// tenant epoch stored and compared in its own precision, and the erasure of a posted line.
func TestFleetPGCommandsTwoReplicasAndErasure(t *testing.T) {
	api, base, device := otaRaceFixture(t)
	owner := newCommandOwner()
	var mu sync.Mutex
	api.CommandHandoff = lockedOwner{owner, &mu}
	api.PrincipalStanding = heldStanding{}
	ctx := commandWriter(base, "command:write", "command:read")
	db := api.RDB.DB(ctx)
	other := Device{DeviceTypeId: device.DeviceTypeId}
	other.Token = "commands-second"
	require.NoError(t, db.Create(&other).Error)
	op := startCommands(t, api, ctx, device.Token, other.Token)
	cleanupFleetTestOperation(t, api, ctx, op.Token)

	found, err := api.fleetDriverCandidates(ctx)
	require.NoError(t, err)
	require.Contains(t, found, fleetDriverCandidate{TenantID: op.TenantId, Token: op.Token})

	drive := func() {
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() { _, _ = api.DriveFleetOperation(ctx, op.Token, DefaultFleetCaps) })
		}
		wg.Wait()
	}
	// Reserved while command delivery is away, so each is later looked up and decided anew under the fence.
	owner.down = true
	drive()
	mu.Lock()
	owner.down, owner.asked = false, nil
	mu.Unlock()
	require.Eventually(t, func() bool {
		drive()
		var posted int64
		require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id = ? AND posting = 'POSTED'", op.ID).Count(&posted).Error)
		return posted == 2
	}, 30*time.Second, 200*time.Millisecond)
	mu.Lock()
	require.Len(t, owner.sent, 2, "each line was sent once")
	require.Contains(t, owner.asked, "LOOKUP")
	var now time.Time
	require.NoError(t, db.Raw("SELECT clock_timestamp()").Scan(&now).Error)
	require.WithinDuration(t, now, *owner.sent[0].ValidUntil, fleetSendWindow, "the send ends by the database clock")
	owner.outcome[other.Token] = fleetCommandOutcome{Outcome: "SUCCEEDED", Version: "3"}
	mu.Unlock()
	_, err = api.DeleteDevice(ctx, device.Token)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		drive()
		return reloadCommands(t, api, ctx, op).Evidence == "CLOSED"
	}, 30*time.Second, 200*time.Millisecond)
	lines := commandLines(t, api, ctx, op)
	require.True(t, lines[0].RedactedAt.Valid)
	require.Empty(t, lines[0].TargetKey)
	require.False(t, lines[0].OTAAssignmentToken.Valid, "erasure forgets the command")
	require.Equal(t, string(ledger.SettlementConfirmed), lines[1].Settlement.String)
	require.Len(t, owner.sent, 2)
}
