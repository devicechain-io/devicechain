// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestEventScopeCacheOnlyAnswersForCurrentVersion(t *testing.T) {
	for _, tier := range []struct {
		name string
		opts []messaging.CacheOption
	}{{"local", nil}, {"KV", []messaging.CacheOption{messaging.WithoutLocalCache()}}} {
		t.Run(tier.name, func(t *testing.T) {
			capi, stores, ctx, id := readAheadStoresWith(t, tier.opts...)
			ctx = WithEventScopeVersion(ctx, "")
			db := capi.RDB.DB(ctx)
			require.NoError(t, db.Exec("CREATE TABLE event_scope_versions (tenant_id text PRIMARY KEY, version text NOT NULL)").Error)
			require.NoError(t, db.Exec("INSERT INTO event_scope_versions VALUES ('other', 'unrelated')").Error)
			version := func() string {
				tokens, err := capi.CurrentDeviceTokens(ctx, "acme", []uint{id})
				require.NoError(t, err)
				require.Equal(t, "dev1", tokens[id].Token)
				return tokens[id].ScopeVersion
			}
			device := &Device{}
			device.ID = id
			oldVersion := version()
			require.Equal(t, "initial", oldVersion)
			old := WithEventScopeVersion(ctx, oldVersion)
			warm, err := ReadAheadForEvent(old, capi, device).TrackedRelationshipsForDevice(old, id)
			require.NoError(t, err)
			require.Len(t, warm.Results, 1)
			legacy, err := capi.TrackedRelationshipsForDevice(ctx, id)
			require.NoError(t, err)
			require.Len(t, legacy.Results, 1)

			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Delete(&warm.Results[0]).Error; err != nil {
					return err
				}
				return tx.Exec("INSERT INTO event_scope_versions VALUES ('acme', 'revoked')").Error
			}))
			stillOld, err := ReadAheadForEvent(old, capi, device).TrackedRelationshipsForDevice(old, id)
			require.NoError(t, err)
			require.Len(t, stillOld.Results, 1, "the fixture must keep the cached edge")
			require.Equal(t, 2, stores["relationships"].Puts, "a matching version must not refill the cache")

			noVersion, err := ReadAheadForEvent(ctx, capi, device).TrackedRelationshipsForDevice(ctx, id)
			require.NoError(t, err)
			require.Empty(t, noVersion.Results, "the legacy entry cannot answer for an event")

			newVersion := version()
			require.Equal(t, "revoked", newVersion)
			current := WithEventScopeVersion(ctx, newVersion)
			fresh, err := ReadAheadForEvent(current, capi, device).TrackedRelationshipsForDevice(current, id)
			require.NoError(t, err)
			require.Empty(t, fresh.Results)
		})
	}
}

func TestEventScopeKeysKeepTheTenantPurgePrefix(t *testing.T) {
	const tenant = "acme"
	for _, key := range []string{tenant, relationshipsBySourceKey(tenant, 17), membershipsByEntityKey(tenant, "device", 17)} {
		versioned := eventScopeCacheKey(key)
		require.NotEqual(t, key, versioned)
		require.True(t, strings.HasPrefix(versioned, tenant+"|"))
	}
}
