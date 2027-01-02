// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestDiagnosticModelsMatchStorage(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, schema.NewDiagnosticsSchema().Migrate(db))
	live := sqlitetest.OpenMemory(t, nil)
	models := []any{&DiagnosticRequest{}, &DiagnosticAttempt{}, &DiagnosticQuota{}, &DiagnosticDeletion{}, &DiagnosticConsent{}}
	require.NoError(t, live.AutoMigrate(models...))
	for _, table := range []string{"diagnostic_requests", "diagnostic_attempts", "diagnostic_quotas", "diagnostic_deletions", "diagnostic_consents"} {
		want := tableShape(t, db, table)
		require.NotEmpty(t, want)
		require.Equal(t, want, tableShape(t, live, table), table)
	}
	require.NoError(t, rdb.RegisterTenantScoping(db))
	for _, row := range models {
		require.ErrorIs(t, db.Find(row).Error, core.ErrNoTenant)
	}
}
