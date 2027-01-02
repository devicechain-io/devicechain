// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-ai-inference/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// checkOptIn is run on SQLite here and on PostgreSQL by the integration test.
func checkOptIn(t *testing.T, db *gorm.DB) {
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, schema.NewAssistantOptInMigration().Migrate(db.WithContext(core.WithSystemContext(context.Background()))))
	api := replica(db)
	acme := core.WithTenant(context.Background(), "acme")
	other := core.WithTenant(context.Background(), "other")

	row, err := api.AssistantOptIn(acme)
	require.NoError(t, err)
	require.False(t, row.Enabled, "a tenant with no row is off")
	for _, change := range []struct {
		enabled bool
		by      string
	}{{true, "ada@example.com"}, {false, "bo@example.com"}, {true, "ada@example.com"}} {
		_, err = api.SetAssistantOptIn(acme, change.enabled, change.by)
		require.NoError(t, err)
		row, err = replica(db).AssistantOptIn(acme)
		require.NoError(t, err)
		require.Equal(t, change.enabled, row.Enabled)
		require.Equal(t, change.by, row.ChangedBy)
		require.WithinDuration(t, time.Now(), row.ChangedAt, time.Minute)
	}
	row, err = api.AssistantOptIn(other)
	require.NoError(t, err)
	require.False(t, row.Enabled, "one tenant's switch is not another's")
	_, err = api.SetAssistantOptIn(context.Background(), true, "ada@example.com")
	require.ErrorIs(t, err, core.ErrNoTenant)
}

func TestAssistantOptInIsStoredPerTenant(t *testing.T) { checkOptIn(t, allowanceDB(t)) }
