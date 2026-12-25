// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/control"
	j "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A tenant that returned to SHADOW writes SHARED attributes again, wherever the placement table
// stands. No signed statement reaches it any more.
func TestClaimsV20DMReturnedTenantWritesPostgres(t *testing.T) {
	for name, moves := range map[string]bool{"one database at generation 0": false, "another tenant moved": true} {
		t.Run(name, func(t *testing.T) {
			api, ctx, tenant := controlPG(t)
			forceClaimsWriter(t, tenant)
			shard := &movingShard{1}
			if moves {
				unused, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
				require.NoError(t, err)
				require.NoError(t, api.RDB.EnableSharding(shard, map[int]*gorm.DB{1: unused}))
			}
			activate := func(op j.OwnerOperation) {
				t.Helper()
				op.PlacementEpoch = 1
				for _, kind := range []j.ReceiptKind{j.ReceiptStaged, j.ReceiptWritersIdle, j.ReceiptAck, j.ReceiptReleased} {
					step := op
					step.Action = kind
					if kind == j.ReceiptReleased {
						step.Release = ownerRelease(op.ActivationProof, "issuer")
					}
					_, err := ownerqual.Apply(t, api, ctx, step)
					require.NoError(t, err, kind)
				}
			}
			write := func(value string) error {
				_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device",
					Entity: "d-humid", Scope: "SHARED", AttrKey: "climate", ValueType: "STRING", Value: &value})
				return err
			}
			activate(ownerFixture(ctx, 17, 3, control.ModeEnforce))
			shard.generation = 2
			require.ErrorIs(t, write("held"), errControlDeferred, "ENFORCE still needs the signed placement")
			require.ErrorIs(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
				_, err := api.readAttributeActivation(tx, api.RDB.EvidencePlacementOf(ctx), false)
				return err
			}), errControlDeferred, "nor may a claim change settle without it")
			shard.generation = 1
			activate(ownerFixture(ctx, 18, 4, control.ModeShadow))
			require.NoError(t, write("returned"))
			shard.generation = 2
			require.NoError(t, write("moved"))
			// Only the placement is free. A replaced return still writes nothing.
			require.NoError(t, api.RDB.DB(ctx).Exec(`UPDATE "device-management".control_admission_policies SET revision = 3 WHERE tenant_id = ?`, tenant).Error)
			require.ErrorIs(t, write("replaced"), errControlDeferred)
		})
	}
}
