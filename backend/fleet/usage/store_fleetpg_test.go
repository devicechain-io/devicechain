// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package usage

import (
	"testing"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/schema"
)

func TestFleetPGUsageApplyOnMigratedSchema(t *testing.T) {
	db := pgtest.OpenArea(t, "fleet").Gorm
	require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).Migrate())
	for _, statement := range []string{
		`INSERT INTO provider_projects (id) VALUES ('p')`,
		`INSERT INTO provider_clusters (id, project_id, registered_enrollment_uid, current_enrollment_uid, enrollment_verified)
			VALUES ('east', 'p', 'e1', 'e1', true)`,
		`INSERT INTO provider_instances (id, project_id, cluster_id, enrollment_uid, instance_name, instance_uid)
			VALUES ('i', 'p', 'east', 'e1', 'acme', 'u1')`,
	} {
		require.NoError(t, db.Exec(statement).Error)
	}
	checkApply(t, db, NewStore(db))
}
