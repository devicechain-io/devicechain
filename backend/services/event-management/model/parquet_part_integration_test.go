// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
)

func TestIntegrationParquetPartOwners(t *testing.T) {
	db := systemDB(newPostgresManager(t, freshInstance(t, "itowners")))
	checkPartOwners(t, db)
	plan, err := tenantpurge.Classify(t.Context(), db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(db.Statement.Context, db, plan, "a", time.Now().UTC(), nil)
	require.NoError(t, err)
	var count int64
	require.NoError(t, db.Model(&ParquetPart{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestIntegrationParquetPartReplay(t *testing.T) {
	checkPartReplay(t, systemDB(newPostgresManager(t, freshInstance(t, "itfreeze"))))
}

func TestIntegrationPublishedParts(t *testing.T) {
	db := systemDB(newPostgresManager(t, freshInstance(t, "itreceipts")))
	require.NoError(t, NewParquetReceiptsSchema().Migrate(db))
	checkPublishedParts(t, db)
}
