// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func esimPostgresDevices(t *testing.T, api *Api, ctx context.Context) (*Device, *Device) {
	t.Helper()
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "modem"})
	require.NoError(t, err)
	a, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "modem-a", DeviceTypeToken: "modem"})
	require.NoError(t, err)
	b, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "modem-b", DeviceTypeToken: "modem"})
	require.NoError(t, err)
	return a, b
}

// The writer asks before it writes, so a race is the only way to the unique index: the first
// write is uncommitted, and therefore invisible, when the second one asks.
func TestESIMConcurrentDuplicateIsRefusedPostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	stamp := time.Now().UnixNano()
	ctx := core.WithTenant(context.Background(), fmt.Sprintf("esim-race-%d", stamp))
	a, b := esimPostgresDevices(t, api, ctx)
	at := time.Now().Add(-time.Hour)
	for name, in := range map[string]ESIMInventory{
		"esim_eid":   {EID: strp("89049032123451234512345678901235")},
		"esim_iccid": {ICCID: strp("8947010000123456784")},
	} {
		t.Run(name, func(t *testing.T) {
			at = at.Add(time.Minute)
			in.Source, in.ObservedAt = ESIMDeviceReport, &at
			id := in.EID
			if id == nil {
				id = in.ICCID
			}
			tx := api.RDB.DB(ctx).Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			require.NoError(t, writeESIMColumns(tx, a.ID, map[string]any{name: *id}))
			done := make(chan error, 1)
			go func() { _, err := api.RecordESIMObservation(ctx, b.ID, in); done <- err }()
			waitForBlockedBackend(t, api.RDB.Database)
			require.NoError(t, tx.Commit().Error)
			select {
			case err := <-done:
				require.ErrorIs(t, err, ErrESIMIdentifierInUse)
				require.NotContains(t, err.Error(), *id)
			case <-time.After(30 * time.Second):
				t.Fatal("the duplicate did not finish after the first write committed")
			}
			// Another tenant may hold the same identifier.
			otherCtx := core.WithTenant(context.Background(), fmt.Sprintf("esim-other-%s-%d", name[5:], stamp))
			other, _ := esimPostgresDevices(t, api, otherCtx)
			changed, err := api.RecordESIMObservation(otherCtx, other.ID, in)
			require.NoError(t, err)
			require.True(t, changed)
		})
	}

	// A soft-deleted device does not keep its identifiers.
	require.NoError(t, api.RDB.DB(ctx).Model(&Device{}).Where("id = ?", a.ID).Update("deleted_at", time.Now()).Error)
	at = at.Add(time.Minute)
	changed, err := api.RecordESIMObservation(ctx, b.ID, ESIMInventory{ICCID: strp("8947010000123456784"), Source: ESIMDeviceReport, ObservedAt: &at})
	require.NoError(t, err)
	require.True(t, changed)
}

// A cancelled concurrent build leaves an invalid index under the final name. The replay must
// rebuild it: IF NOT EXISTS alone would skip it, and nothing would be unique.
func TestESIMMigrationReplayRebuildsAnInvalidIndexPostgres(t *testing.T) {
	mgr := postgresRdbManagerWithMigrations(t, "dcesimreplay", schema.Migrations)
	db := mgr.Database.WithContext(core.WithSystemContext(context.Background()))
	valid := func(name string) (ok bool) {
		t.Helper()
		require.NoError(t, db.Raw(`SELECT i.indisvalid AND i.indisunique FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
 JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'device-management' AND c.relname = ?`, name).Scan(&ok).Error)
		return ok
	}
	for _, name := range []string{"uix_devices_tenant_esim_eid", "uix_devices_tenant_esim_iccid"} {
		require.True(t, valid(name))
		require.NoError(t, db.Exec(`UPDATE pg_index SET indisvalid = false WHERE indexrelid = ('"device-management".'||?)::regclass`, name).Error)
		require.False(t, valid(name))
	}
	for range 2 {
		require.NoError(t, schema.NewDeviceESIMSchema().Migrate(db))
		require.True(t, valid("uix_devices_tenant_esim_eid"))
		require.True(t, valid("uix_devices_tenant_esim_iccid"))
	}
}
