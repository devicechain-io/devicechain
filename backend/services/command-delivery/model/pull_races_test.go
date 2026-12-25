// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPullReclaimFromSameSentSnapshot(t *testing.T) {
	api, ctx := pullApi(t)
	enqueuePull(t, api, ctx, "retry", nil, ptr(int32(3)))
	first, err := api.PullCommands(ctx, "d", 1)
	require.NoError(t, err)
	require.Len(t, first, 1)
	ageSent(t, api, ctx, "retry", 2*PullAckWait)
	seen, err := api.loadCommand(ctx, first[0].Command.ID)
	require.NoError(t, err)
	require.Equal(t, CommandSent.String(), seen.Status)
	require.True(t, seen.DispatchNonce.Valid)

	// Both reads precede either write. The attempt ceiling still permits a third send.
	stale := *seen
	winner, err := api.claimForPull(pagePinned(t, api, ctx), seen, "d")
	require.NoError(t, err)
	require.NotNil(t, winner)
	require.True(t, winner.DispatchNonce.Valid)
	require.NotEqual(t, stale.DispatchNonce, winner.DispatchNonce)
	loser, err := api.claimForPull(pagePinned(t, api, ctx), &stale, "d")
	require.NoError(t, err)
	require.Nil(t, loser, "the old nonce was already spent")
	saved, err := api.loadCommand(ctx, seen.ID)
	require.NoError(t, err)
	require.Equal(t, winner.DispatchNonce, saved.DispatchNonce)
	require.Equal(t, winner.DeliveryAttempts, saved.DeliveryAttempts)
	require.EqualValues(t, 2, saved.DeliveryAttempts.Int32)
	require.Equal(t, CommandSent.String(), saved.Status)
}

func TestPullRechecksGatesAfterSelection(t *testing.T) {
	for _, change := range []string{"disabled", "closed", "unchanged"} {
		t.Run(change, func(t *testing.T) {
			api, ctx := pullApi(t)
			enqueuePull(t, api, ctx, "candidate", nil, nil)
			db := api.RDB.DB(ctx)
			var seen Command
			require.NoError(t, db.Where("token = ?", "candidate").Take(&seen).Error)
			switch change {
			case "disabled":
				require.NoError(t, db.Create(withOriginClass(&DeviceGate{TenantId: "A", DeviceToken: "d", Disabled: true})).Error)
			case "closed":
				now := time.Now()
				require.NoError(t, db.Model(&Command{}).Where("id = ?", seen.ID).Updates(map[string]any{
					"dispatch_after": now.Add(-2 * time.Hour), "dispatch_until": now.Add(-time.Hour),
				}).Error)
			}
			got, err := api.claimForPull(pagePinned(t, api, ctx), &seen, "d")
			require.NoError(t, err)
			saved, err := api.loadCommand(ctx, seen.ID)
			require.NoError(t, err)
			if change == "unchanged" {
				require.NotNil(t, got)
				require.Equal(t, CommandSent.String(), saved.Status)
				require.True(t, saved.DispatchNonce.Valid)
				require.EqualValues(t, 1, saved.DeliveryAttempts.Int32)
				return
			}
			require.Nil(t, got, "claim proceeded after %s", change)
			require.Equal(t, CommandQueued.String(), saved.Status)
			require.False(t, saved.DispatchNonce.Valid)
			require.False(t, saved.DeliveryAttempts.Valid)
		})
	}
}

func TestAcknowledgementLosingConditionalUpdate(t *testing.T) {
	for _, winner := range []string{"ack", "exhaustion"} {
		t.Run(winner, func(t *testing.T) {
			api, ctx := pullApi(t)
			enqueuePull(t, api, ctx, "race", nil, ptr(int32(1)))
			got, err := api.PullCommands(ctx, "d", 1)
			require.NoError(t, err)
			require.Len(t, got, 1)
			ageSent(t, api, ctx, "race", 2*PullAckWait)
			var won *Command
			inserted := false
			require.NoError(t, api.RDB.Database.Callback().Update().Before("gorm:begin_transaction").Register("test:win_ack_race", func(tx *gorm.DB) {
				if inserted || tx.Statement.Table != "commands" {
					return
				}
				inserted = true
				if winner == "ack" {
					ok, err := api.AcknowledgeDelivery(ctx, "race", "d")
					require.NoError(t, err)
					require.True(t, ok)
				} else {
					_, err := api.FailUnacknowledgedPulls(ctx, "d", time.Now())
					require.NoError(t, err)
				}
				won, err = api.loadCommand(ctx, got[0].Command.ID)
				require.NoError(t, err)
			}))
			ok, err := api.AcknowledgeDelivery(ctx, "race", "d")
			require.NoError(t, err)
			require.NotNil(t, won)
			require.Equal(t, winner == "ack", ok, "wrong result after %s won", winner)
			saved, err := api.loadCommand(ctx, won.ID)
			require.NoError(t, err)
			require.Equal(t, won.DeliveredTime, saved.DeliveredTime)
			require.Equal(t, won.DeliveryEvidence, saved.DeliveryEvidence)
			if winner == "ack" {
				require.True(t, saved.DeliveredTime.Valid)
				require.Equal(t, EvidenceDeviceAck, saved.DeliveryEvidence.String)
			} else {
				require.Equal(t, CommandFailed.String(), saved.Status)
				require.False(t, saved.DeliveredTime.Valid)
				require.False(t, saved.DeliveryEvidence.Valid)
			}
		})
	}
}
