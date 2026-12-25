// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestAttributeWriteFloorAfterPostgresWait(t *testing.T) {
	for _, change := range []string{"placement", "expiry"} {
		t.Run(change, func(t *testing.T) {
			api, ctx, tenant := controlPG(t)
			_, peer, _ := controlPGOn(t, api.RDB)
			activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
			forceClaimsWriter(t, tenant)
			router := partition.NewRouter("i")
			table := partition.NewTable(1)
			require.NoError(t, router.Update(table))
			require.NoError(t, api.RDB.EnableSharding(router, map[int]*gorm.DB{1: sqlitetest.OpenMemory(t, nil)}))

			dev, err := api.ResolveEntityToken(ctx, "device", "d-humid")
			require.NoError(t, err)
			db := api.RDB.DB(ctx)
			blocker := db.Begin()
			require.NoError(t, blocker.Error)
			defer blocker.Rollback()
			holder := backendPID(t, blocker)
			var before AttributeGeneration
			require.NoError(t, blocker.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("device_id = ? AND scope = ? AND attr_key = ?", dev, "SHARED", "climate").Take(&before).Error)

			attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
			result := make(chan error, 1)
			done := make(chan struct{})
			defer func() { cancel(); <-done }()
			go func() {
				defer close(done)
				_, err := writeFloorTestAttribute(attempt, api, "changed")
				result <- err
			}()
			// The writer has already admitted the key and is waiting on its generation upsert.
			waitForRowWaiter(t, db.WithContext(core.WithSystemContext(ctx)), result, "the generation upsert", holder,
				`INSERT INTO %"entity_attribute_generations"%`)
			peerCtx, cancelPeer := context.WithTimeout(peer, time.Second)
			defer cancelPeer()
			_, err = writeFloorTestAttribute(peerCtx, api, "peer-write")
			require.NoError(t, err, "SHADOW must write while the enforcing tenant is still blocked")

			if change == "placement" {
				table.Generation++
				require.NoError(t, router.Update(table))
			} else {
				// The coverage window began before this wait. Use the database's
				// clock to keep the blocker in place through its endpoint.
				require.NoError(t, blocker.Exec("SELECT pg_sleep(?)", controlObservationReadTimeout.Seconds()).Error)
			}
			require.NoError(t, blocker.Rollback().Error)
			require.ErrorIs(t, <-result, errControlDeferred)
			assertFloorTestAttribute(t, ctx, api, "humid")
			assertFloorTestAttribute(t, peer, api, "peer-write")
			var after AttributeGeneration
			require.NoError(t, db.Where("id = ?", before.ID).Take(&after).Error)
			require.Equal(t, before.Generation, after.Generation)
		})
	}
}
