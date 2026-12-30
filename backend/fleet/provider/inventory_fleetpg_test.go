// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/schema"
	dc "github.com/devicechain-io/dc-k8s/api/v1beta1"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
)

func TestFleetPGInventoryWithoutManagement(t *testing.T) {
	db := pgtest.OpenArea(t, "fleet").Gorm
	require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).Migrate())
	require.NoError(t, db.Exec("INSERT INTO provider_projects(id) VALUES ('first')").Error)
	require.NoError(t, db.Exec(`INSERT INTO provider_clusters(id,project_id,registered_enrollment_uid,registration_state,registration_generation)
		VALUES ('east','first','uid','active','new')`).Error)
	require.NoError(t, db.Exec("ALTER TABLE provider_management_approvals RENAME TO inaccessible").Error)
	s := NewPostgresStore(db)
	at := time.Now()
	require.NoError(t, s.ObserveInventory(t.Context(), "first", "east", "new", "uid", at, verifiedEnrollment("uid"), &dc.InstanceList{}))
	require.NoError(t, s.ObserveInventory(t.Context(), "first", "east", "old", "uid", at.Add(time.Hour), nil, nil))
	var connected bool
	require.NoError(t, db.Raw("SELECT connected FROM provider_clusters WHERE id = 'east'").Scan(&connected).Error)
	require.True(t, connected)
}
