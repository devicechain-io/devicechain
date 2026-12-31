// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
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
