// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

// MemoryHistory supplies the raw event tables used by the history readers.
func MemoryHistory(t *testing.T) *rdb.RdbManager {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}, &model.EntityDeletionWatermark{}, &model.DeviceTokenHolder{}))
	require.NoError(t, db.Exec("CREATE UNIQUE INDEX holder_key ON device_token_holders (tenant_id, device_token)").Error)
	require.NoError(t, db.Exec(`CREATE TABLE events (
		tenant_id text, event_id blob, device_token text, device_incarnation bigint,
		occurred_time datetime, event_type integer, processed_time datetime)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE measurement_events (
		tenant_id text, event_id blob, device_token text, payload_id blob, occurred_time datetime,
		event_type integer, name text, unit text, data_type text, value real, text_value text)`).Error)
	return &rdb.RdbManager{Database: db}
}

// Viewer has tenant-wide event and device read authority.
func Viewer(t *testing.T) context.Context {
	t.Helper()
	ctx := core.WithTenant(t.Context(), "sample")
	claims := &auth.Claims{
		Tenant: "sample", Username: "viewer", TokenType: auth.TokenTypeAccess, SessionID: "sample-session",
		Authorities: []string{string(auth.DeviceRead), string(auth.EventRead)},
	}
	claims.Subject = claims.Username
	return auth.WithBearer(auth.WithClaims(ctx, claims), "pretend")
}
