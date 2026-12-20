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
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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

// A claim waits for the competing transaction and rejects the duplicate before sending an
// UPDATE with an identifier. A direct write then verifies the separate storage constraint.
func TestESIMConcurrentDuplicateIsRefusedPostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	stamp := time.Now().UnixNano()
	tenant := fmt.Sprintf("esim-race-%d", stamp)
	ctx := core.WithTenant(context.Background(), tenant)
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
			require.NoError(t, tx.Exec(`SELECT pg_advisory_xact_lock(?)`, rdb.AdvisoryLockKey(tenant+"\x00esim-claim\x00")).Error)
			require.NoError(t, writeESIMColumns(tx, a.ID, map[string]any{name: *id}))
			done := make(chan error, 1)
			go func() {
				if in.ICCID != nil {
					in.ICCID = strp(*in.ICCID + "F")
				}
				_, err := api.RecordESIMObservation(ctx, b.ID, in)
				done <- err
			}()
			waitForBlockedBackend(t, api.RDB.Database)
			require.NoError(t, tx.Commit().Error)
			select {
			case err := <-done:
				require.ErrorIs(t, err, ErrESIMIdentifierInUse)
				require.NotContains(t, err.Error(), *id)
			case <-time.After(30 * time.Second):
				t.Fatal("the duplicate did not finish after the first write committed")
			}
			err := writeESIMColumns(api.RDB.DB(ctx), b.ID, map[string]any{name: *id})
			require.True(t, rdb.IsUniqueViolation(err), "the index also refuses a write outside the observation writer")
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

// A failed concurrent build leaves an invalid index under the final name. The replay must
// rebuild it: IF NOT EXISTS alone would skip it, and nothing would be unique.
func TestESIMMigrationReplayRebuildsAnInvalidIndexPostgres(t *testing.T) {
	instance := fmt.Sprintf("dcesimreplay%d", time.Now().UnixNano())
	mgr := postgresRdbManagerWithMigrations(t, instance, schema.Migrations)
	ctx := core.WithTenant(t.Context(), "esim-replay")
	a, b := esimPostgresDevices(t, NewApi(mgr), ctx)
	db := mgr.Database.WithContext(core.WithSystemContext(context.Background()))
	valid := func(name string) (ok bool) {
		t.Helper()
		require.NoError(t, db.Raw(`SELECT i.indisvalid AND i.indisunique FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
 JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'device-management' AND c.relname = ?`, name).Scan(&ok).Error)
		return ok
	}
	for column, identifier := range map[string]string{"esim_eid": "89049032123451234512345678901235", "esim_iccid": "8947010000123456784"} {
		name := "uix_devices_tenant_" + column
		require.True(t, valid(name))
		require.NoError(t, db.Exec(`DROP INDEX CONCURRENTLY "device-management".`+name).Error)
		for _, device := range []*Device{a, b} {
			require.NoError(t, writeESIMColumns(mgr.DB(ctx), device.ID, map[string]any{column: identifier}))
		}
		err := db.Exec(`CREATE UNIQUE INDEX CONCURRENTLY ` + name +
			` ON "device-management".devices (tenant_id, ` + column + `) WHERE deleted_at IS NULL AND ` + column + ` IS NOT NULL`).Error
		require.True(t, rdb.IsUniqueViolation(err))
		require.False(t, valid(name))
		require.NoError(t, writeESIMColumns(mgr.DB(ctx), b.ID, map[string]any{column: nil}))
	}
	for range 2 {
		require.NoError(t, schema.NewDeviceESIMSchema().Migrate(db))
		require.True(t, valid("uix_devices_tenant_esim_eid"))
		require.True(t, valid("uix_devices_tenant_esim_iccid"))
	}
}

// Exercise a prepared old-pod read across the actual ALTER, and a legacy update
// after pgx has discarded the invalid plan. A held old read bounds the DDL wait.
func TestESIMMigrationKeepsOldDeviceWritesPostgres(t *testing.T) {
	migrations := schema.Migrations
	migration := schema.NewDeviceESIMSchema()
	require.Equal(t, migration.ID, migrations[len(migrations)-1].ID)
	instance := fmt.Sprintf("dcesimskew%d", time.Now().UnixNano())
	mgr := postgresRdbManagerWithMigrations(t, instance, migrations[:len(migrations)-1])
	ctx := core.WithTenant(t.Context(), "old-pod")
	oldDevice, _ := esimPostgresDevices(t, NewApi(mgr), ctx)
	schemaDB := mgr.Database.WithContext(core.WithSystemContext(t.Context()))
	require.NoError(t, func() error {
		conn := mgr.DB(ctx)
		// Read through the pool, as the previous release's pods do. A connection pinned with
		// Connection() never drops its cached plan and keeps failing; a pooled one is discarded
		// on the first failure, so the next read succeeds.
		read := func(db *gorm.DB) error {
			var device Device
			err := db.Raw(`SELECT * FROM "device-management".devices WHERE tenant_id = ? AND token = ?`,
				oldDevice.TenantId, oldDevice.Token).Scan(&device).Error
			if err == nil {
				require.Equal(t, oldDevice.ID, device.ID)
			}
			return err
		}
		require.NoError(t, read(conn))
		held := conn.Begin()
		defer held.Rollback()
		require.NoError(t, read(held))
		wait, cancel := context.WithTimeout(schemaDB.Statement.Context, 3*time.Second)
		defer cancel()
		require.True(t, rdb.IsLockNotAvailable(migration.Migrate(schemaDB.WithContext(wait))))
		require.NoError(t, held.Rollback().Error)
		require.NoError(t, migration.Migrate(schemaDB))
		// Whichever pooled connection serves a read may or may not hold the old plan. Every
		// refusal must be the cached-plan one, and reads settle within a few tries.
		for attempt := 0; ; attempt++ {
			err := read(conn)
			if err == nil && attempt > 0 {
				break
			}
			if err != nil {
				require.Equal(t, "0A000", rdb.SQLState(err))
			}
			require.Less(t, attempt, 8, "reads did not recover from the cached plan failure")
		}
		for range 3 {
			require.NoError(t, read(conn))
		}

		at := time.Now().Add(-time.Minute)
		inventory := ESIMInventory{ICCID: strp("8947010000123456784"), Source: ESIMDeviceReport, ObservedAt: &at}
		changed, err := NewApi(mgr).RecordESIMObservation(ctx, oldDevice.ID, inventory)
		require.NoError(t, err)
		require.True(t, changed)
		require.NoError(t, conn.Exec(`UPDATE "device-management".devices SET name = ? WHERE tenant_id = ? AND id = ?`,
			"legacy update", oldDevice.TenantId, oldDevice.ID).Error)
		var got Device
		require.NoError(t, conn.First(&got, oldDevice.ID).Error)
		require.Equal(t, "legacy update", got.Name.String)
		require.Equal(t, inventory.ICCID, got.ESIM.ICCID)
		// An old pod journals the replacement using its original columns only.
		require.NoError(t, conn.Exec(`INSERT INTO "device-management".device_replacements
			(tenant_id, device_id, occurred_time, retired_credential_tokens, new_credential_token, new_credential_type)
			VALUES (?, ?, now(), '[]', 'new-unit', 'ACCESS_TOKEN')`, oldDevice.TenantId, oldDevice.ID).Error)
		require.Equal(t, ESIMInventory{}, storedESIM(t, NewApi(mgr), ctx, oldDevice.ID))
		require.NoError(t, migration.Migrate(schemaDB))
		require.NoError(t, read(conn))
		return nil
	}())
}

func TestESIMRefusesUnredactedSQLLoggingPostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	ctx := core.WithTenant(t.Context(), fmt.Sprintf("esim-log-%d", time.Now().UnixNano()))
	ctx = auth.WithClaims(ctx, &auth.Claims{Authorities: []string{string(auth.DeviceESIMIdentifiersRead)}})
	device, _ := esimPostgresDevices(t, api, ctx)
	db := api.RDB.Database
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	defer pool.SetMaxOpenConns(0)
	require.NoError(t, db.Exec(`SET log_min_duration_statement = 0`).Error)
	require.NoError(t, db.Exec(`SET log_parameter_max_length = -1`).Error)
	t.Cleanup(func() {
		_ = db.Exec(`RESET log_min_duration_statement`).Error
		_ = db.Exec(`RESET log_parameter_max_length`).Error
	})
	at := time.Now().Add(-time.Minute)
	input := ESIMInventory{ICCID: strp("8947010000123456784"), Source: ESIMDeviceReport, ObservedAt: &at}
	changed, err := api.RecordESIMObservation(ctx, device.ID, input)
	require.ErrorIs(t, err, errESIMSQLLogging)
	require.False(t, changed)
	page, err := api.Devices(ctx, DeviceSearchCriteria{ICCID: input.ICCID})
	require.ErrorIs(t, err, errESIMSQLLogging)
	require.Nil(t, page)
	require.NoError(t, db.Exec(`SET log_parameter_max_length = 0`).Error)
	changed, err = api.RecordESIMObservation(ctx, device.ID, input)
	require.NoError(t, err)
	require.True(t, changed)
	page, err = api.Devices(ctx, DeviceSearchCriteria{ICCID: input.ICCID})
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
}
