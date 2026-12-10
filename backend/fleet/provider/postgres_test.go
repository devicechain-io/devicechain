// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestInventoryQueryUsesProjectScopedModel(t *testing.T) {
	db, err := gorm.Open(postgres.Open("host=localhost"), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	require.NoError(t, err)
	query := NewPostgresStore(db).inventory(t.Context(), "project-a").Find(&[]inventoryRow{})
	require.NoError(t, query.Error)
	stmt := query.Statement
	require.NotEqual(t, &[]inventoryRow{}, stmt.Model, "inventory must bind a model independently of the projection")
	require.Equal(t, "provider_instances", stmt.Schema.Table)
	require.Equal(t, []any{"project-a"}, stmt.Vars)
	require.Contains(t, stmt.SQL.String(), "c.project_id = provider_instances.project_id AND c.id = provider_instances.cluster_id")
	require.Contains(t, stmt.SQL.String(), "WHERE provider_instances.project_id = $1")
}
