// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func probedDestination(t *testing.T, db *gorm.DB, tenant string) {
	t.Helper()
	s := destinations(t, db, tenant)
	require.NoError(t, s.RecordProbe(initialDestination(t, s)))
}

func TestIntegrationParquetLifecycle(t *testing.T) {
	api := newPostgresApi(t, freshInstance(t, "itdelivery"))
	db := systemDB(api.RDB)
	require.NoError(t, reconcileParquetCapture(db, true))
	api.ParquetExportEnabled = true
	probedDestination(t, db, "acme")
	ctx := core.WithTenant(t.Context(), "acme")
	s := destinations(t, db, "acme")
	changeDelivery(t, api, s, 0, ParquetActive)
	pause := changeDelivery(t, api, s, 1, ParquetPaused)
	_, err := api.CreateMeasurementEvent(ctx, parquetReading("acme", 1))
	require.NoError(t, err)
	changeDelivery(t, api, s, 2, ParquetDraining)
	_, err = api.CreateMeasurementEvent(ctx, parquetReading("acme", 2))
	require.NoError(t, err)
	var markers []ParquetMarker
	require.NoError(t, s.DB.Find(&markers).Error)
	require.Len(t, markers, 1)
	require.Equal(t, pause.Token, markers[0].ExportID)
	require.NoError(t, NewParquetLifecycleSchema().Migrate(db))
	firstClaim(t, ParquetClaims{DB: s.DB})
}

func TestIntegrationParquetAbandonBetweenPages(t *testing.T) {
	api := newPostgresApi(t, freshInstance(t, "itabandon"))
	db := systemDB(api.RDB)
	require.NoError(t, reconcileParquetCapture(db, true))
	api.ParquetExportEnabled = true
	probedDestination(t, db, "acme")
	s := destinations(t, db, "acme")
	ctx := s.DB.Statement.Context
	e := changeDelivery(t, api, s, 0, ParquetActive)
	_, err := api.CreateMeasurementEvent(ctx, parquetReading("acme", 1))
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&ParquetJob{}).Where("export_id = ?", e.Token).Update("next_cycle", e.CoverageStart).Error)
	c := ParquetClaims{DB: s.DB}
	pin := firstClaim(t, c)
	require.NoError(t, c.Transition(pin, ParquetRunHold, nil, "CONFLICT"))
	_, err = api.changeParquetPage(ctx, e.TenantId, e.Incarnation, e.Revision, ParquetClosed, "", ParquetOptions{Action: "ABANDON"})
	require.NoError(t, err)
	_, err = api.CreateMeasurementEvent(ctx, parquetReading("acme", 2))
	require.NoError(t, err)
	var markers []ParquetMarker
	require.NoError(t, s.DB.Find(&markers).Error)
	require.Len(t, markers, 1)
}

func TestIntegrationParquetAdminLocks(t *testing.T) {
	api := newPostgresApi(t, freshInstance(t, "itparquetadmin"))
	db := systemDB(api.RDB)
	api.ParquetExportEnabled = true
	require.NoError(t, reconcileParquetCapture(db, true))
	s := destinations(t, db, "acme")
	d := initialDestination(t, s)
	require.NoError(t, s.RecordProbe(d))
	block := db.Begin()
	defer block.Rollback()
	require.NoError(t, block.Exec(`SELECT * FROM "event-management".parquet_destinations WHERE tenant_id = ? FOR UPDATE`, d.TenantId).Error)
	_, err := s.SaveDestination(d.Incarnation, d.Generation, target, []byte("rotation"))
	require.True(t, rdb.IsLockNotAvailable(err), "%v", err)
	require.True(t, rdb.IsLockNotAvailable(s.RecordProbe(d)))
	require.NoError(t, block.Rollback().Error)

	writer := db.Begin()
	defer writer.Rollback()
	require.NoError(t, writer.Exec("SELECT pg_advisory_xact_lock_shared(?)", parquetWriterKey).Error)
	_, err = api.SetParquetExport(s.DB.Statement.Context, d.Incarnation, 0, true)
	require.True(t, rdb.IsLockNotAvailable(err), "%v", err)
	require.NoError(t, writer.Rollback().Error)
	rotated, err := s.SaveDestination(d.Incarnation, d.Generation, target, []byte("rotation"))
	require.NoError(t, err)
	require.ErrorIs(t, s.RecordProbe(d), ErrParquetRevision)
	require.NoError(t, s.RecordProbe(rotated))
	_, err = api.SetParquetExport(s.DB.Statement.Context, d.Incarnation, 0, true, ParquetOptions{Action: "ENABLE", Reviewed: d.Generation})
	require.ErrorIs(t, err, ErrParquetRevision)
	changeDelivery(t, api, s, 0, ParquetActive)
}
