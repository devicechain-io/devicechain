// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAttributeWriteRechecksFloorAtCommit(t *testing.T) {
	for _, change := range []string{"placement", "expiry", "shadow"} {
		t.Run(change, func(t *testing.T) {
			api, ctx, advance := controlFixture(t)
			peer := attributeTestTenant("peer")
			_, err := api.CreateDeviceType(peer, &DeviceTypeCreateRequest{Token: "sensor"})
			require.NoError(t, err)
			seedDevice(t, api, peer, "d-humid")
			setSharedClimate(t, api, peer, "d-humid", "humid")
			claimsWriter(t, &postEnv{api: api, ctx: ctx})
			router := partition.NewRouter("i")
			table := partition.NewTable(1)
			require.NoError(t, router.Update(table))
			require.NoError(t, api.RDB.EnableSharding(router, map[int]*gorm.DB{1: sqlitetest.OpenMemory(t, nil)}))
			if change == "shadow" {
				ctx = peer
			}
			hookCalls := 0
			attributeBeforeCommitHook = func(*gorm.DB) error {
				hookCalls++
				if change != "expiry" {
					table.Generation++
					return router.Update(table)
				}
				advance(controlObservationReadTimeout)
				return nil
			}
			t.Cleanup(func() { attributeBeforeCommitHook = nil })

			want := "changed"
			_, err = writeFloorTestAttribute(ctx, api, want)
			require.Equal(t, 1, hookCalls, "the write must have reached the end of its transaction")
			if change == "shadow" {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, errControlDeferred)
				want = "humid"
			}
			assertFloorTestAttribute(t, ctx, api, want)
		})
	}
}

func writeFloorTestAttribute(ctx context.Context, api *Api, value string) (*EntityAttribute, error) {
	return api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: "d-humid",
		Scope: "SHARED", AttrKey: "climate", ValueType: "STRING", Value: &value})
}

func assertFloorTestAttribute(t *testing.T, ctx context.Context, api *Api, want string) {
	t.Helper()
	id, err := api.ResolveEntityToken(ctx, "device", "d-humid")
	require.NoError(t, err)
	var row EntityAttribute
	require.NoError(t, api.RDB.DB(ctx).Where("entity_type = ? AND entity_id = ? AND scope = ? AND attr_key = ?",
		"device", id, "SHARED", "climate").Take(&row).Error)
	require.Equal(t, want, row.Value.String)
}
