// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	j "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A tenant that returned to SHADOW sends commands again, wherever the placement table stands. No
// signed statement reaches it any more, so the generation its activation pinned must not matter.
func TestClaimsV20CDReturnedTenantSendsPostgres(t *testing.T) {
	for name, moves := range map[string]bool{"one database at generation 0": false, "another tenant moved": true} {
		t.Run(name, func(t *testing.T) {
			api, ctx, sys := historyPostgres(t, "dcclaimsreturned")
			require.NoError(t, sys.Exec(`TRUNCATE command_dispatch_gates, command_dispatch_reservations, control_activation_identities,
 control_activation_releases, control_activation_stages, control_activation_undo, control_admission_policies`).Error)
			shard := &movingShard{1}
			if moves {
				unused, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
				require.NoError(t, err)
				require.NoError(t, api.RDB.EnableSharding(shard, map[int]*gorm.DB{1: unused}))
			}
			activate := func(op j.OwnerOperation) {
				t.Helper()
				op.PlacementEpoch = 1
				for _, kind := range []j.ReceiptKind{j.ReceiptStaged, j.ReceiptWritersIdle, j.ReceiptGrantsClear, j.ReceiptAck, j.ReceiptReleased} {
					step := op
					step.Action = kind
					if kind == j.ReceiptAck || kind == j.ReceiptReleased {
						step.DeviceErasureEpoch = new(int64)
					}
					if kind == j.ReceiptReleased {
						step.Release = commandReleaseFor(t, op.ActivationProof)
					}
					_, err := ownerqual.Apply(t, api, ctx, step)
					require.NoError(t, err, kind)
				}
			}
			now := time.Now().UTC().Truncate(time.Microsecond)
			activate(commandOwnerFixture(control.ModeEnforce, now))
			shard.generation = 2
			_, err := api.commandActivation(api.RDB.DB(ctx))
			require.ErrorIs(t, err, errControlDeferred, "ENFORCE still needs the signed placement")
			shard.generation = 1

			back := commandOwnerFixture(control.ModeShadow, now)
			back.Epoch, back.Revision, back.RequestID = 19, 5, "return"
			activate(back)
			for range 2 {
				active, err := api.commandActivation(api.RDB.DB(ctx))
				require.NoError(t, err, "generation %d", shard.generation)
				require.False(t, active.Verified)
				cmd := enqueueFor(t, api, ctx, fmt.Sprintf("returned-%t-%d", moves, shard.generation), "pump")
				_, sent, err := api.MarkSent(ctx, cmd.ID)
				require.NoError(t, err)
				require.True(t, sent)
				shard.generation = 2
			}
			// Only the placement is free. An unreleased or replaced return still sends nothing.
			require.NoError(t, sys.Exec(`UPDATE control_admission_policies SET revision = 4`).Error)
			_, err = api.commandActivation(api.RDB.DB(ctx))
			require.ErrorIs(t, err, errControlDeferred)
		})
	}
}
