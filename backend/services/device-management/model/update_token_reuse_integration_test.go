// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUpdatesRefuseReusedToken(t *testing.T) {
	const token = "reused-token"
	disable := dcgraphql.OptionalBoolOf(false)

	t.Run("integration", func(t *testing.T) {
		f := newPgFixture(t)
		request := &IntegrationCreateRequest{
			Token: token, Type: string(IntegrationChirpStackV4), Enabled: true, DeviceTypeTokens: []string{"dt-a"},
		}
		original, err := f.api.CreateIntegration(f.ctx, request)
		require.NoError(t, err)
		var replacement *Integration
		interleaveUpdateLookup(t, f.mgr.Database, "integrations", func() {
			deleted, err := f.api.DeleteIntegration(f.ctx, token)
			require.NoError(t, err)
			require.True(t, deleted)
			replacement, err = f.api.CreateIntegration(f.ctx, request)
			require.NoError(t, err)
		})

		updated, err := f.api.UpdateIntegration(f.ctx, token, &IntegrationUpdateRequest{Enabled: disable})
		require.NotNil(t, replacement, "the replacement must commit before the update resumes")
		require.NotEqual(t, original.ID, replacement.ID)
		assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
		assert.Nil(t, updated)
		rows, err := f.api.IntegrationsByToken(f.ctx, []string{token})
		stored := requireOne(t, "integration", rows, err)
		assert.Equal(t, replacement.ID, stored.ID)
		assert.True(t, stored.Enabled, "the replacement must not receive the original row's edit")
	})

	t.Run("provisioning profile", func(t *testing.T) {
		f := newPgFixture(t)
		request := &ProvisioningProfileCreateRequest{
			Token: token, ProvisionKey: "key-" + token, Strategy: string(ProvisionAllowNew), DeviceTypeToken: "dt-a", Enabled: true,
		}
		original, err := f.api.CreateProvisioningProfile(f.ctx, request)
		require.NoError(t, err)
		var replacement *ProvisioningProfile
		interleaveUpdateLookup(t, f.mgr.Database, "provisioning_profiles", func() {
			deleted, err := f.api.DeleteProvisioningProfile(f.ctx, token)
			require.NoError(t, err)
			require.True(t, deleted)
			replacement, err = f.api.CreateProvisioningProfile(f.ctx, request)
			require.NoError(t, err)
		})

		updated, err := f.api.UpdateProvisioningProfile(f.ctx, token, &ProvisioningProfileUpdateRequest{Enabled: disable})
		require.NotNil(t, replacement, "the replacement must commit before the update resumes")
		require.NotEqual(t, original.ID, replacement.ID)
		assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
		assert.Nil(t, updated)
		rows, err := f.api.ProvisioningProfilesByToken(f.ctx, []string{token})
		stored := requireOne(t, "provisioning profile", rows, err)
		assert.Equal(t, replacement.ID, stored.ID)
		assert.True(t, stored.Enabled, "the replacement must not receive the original row's edit")
	})
}

func interleaveUpdateLookup(t *testing.T, db *gorm.DB, table string, replace func()) {
	t.Helper()
	fired := false
	const name = "test:replace_update_target"
	queries := db.Callback().Query()
	require.NoError(t, queries.After("gorm:after_query").Register(name, func(tx *gorm.DB) {
		if fired || tx.Statement.Table != table || tx.Error != nil || tx.RowsAffected != 1 {
			return
		}
		// The initial SELECT has finished. Commit the delete and create before the edit takes its lock.
		fired = true
		replace()
	}))
	t.Cleanup(func() { require.NoError(t, queries.Remove(name)) })
}
