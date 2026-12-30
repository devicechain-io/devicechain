// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// ObserverRole is the separate DBA-created inventory login.
func ObserverRole(database string) string {
	return rdb.AreaRoleName(database, "fleet_observer")
}

// ObserverGrants follows observe's cluster fence, deletion sweep and storeObservation.
// The conflict target and the values read from EXCLUDED require column SELECT.
func ObserverGrants() []rdb.Grant {
	const s, i, u = rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate
	return []rdb.Grant{
		{Table: rdb.MigrationTableName("fleet"), Privs: []rdb.Priv{s}},
		{Table: "provider_clusters", Columns: map[rdb.Priv][]string{
			s: {"project_id", "id", "checked_at", "registration_generation", "registration_state", "registered_enrollment_uid"},
			u: {"current_enrollment_uid", "enrollment_verified", "connected", "checked_at", "executor"},
		}},
		{Table: "provider_instances", Columns: map[rdb.Priv][]string{
			s: {"project_id", "cluster_id", "enrollment_uid", "instance_uid", "deleting", "generation", "observed_at", "spec", "status"},
			i: {"id", "project_id", "cluster_id", "enrollment_uid", "instance_name", "instance_uid", "deleting", "generation", "observed_at", "spec", "status"},
			u: {"deleting", "generation", "observed_at", "spec", "status"},
		}},
	}
}

// ApplyObserverGrants runs as the Fleet owner under the migration lock.
func ApplyObserverGrants(ctx context.Context, owner *gorm.DB, database string) error {
	return rdb.ApplyAuxiliaryGrants(ctx, owner, "fleet", ObserverRole(database), ObserverGrants())
}

// VerifyObserverDatabase checks the reader's own serving pool before polling.
// Use the connected database to derive the expected login, never the DSN user.
func VerifyObserverDatabase(ctx context.Context, db *gorm.DB) error {
	err := rdb.ReadSnapshotDB(ctx, db, rdb.SnapshotOptions{}, func(tx *gorm.DB) error {
		ctx := tx.Statement.Context
		var database string
		if err := tx.Raw("SELECT current_database()").Row().Scan(&database); err != nil {
			return err
		}
		if err := rdb.VerifyAuxiliaryPrivileges(ctx, tx, "fleet", ObserverRole(database), ObserverGrants()); err != nil {
			return err
		}
		return rdb.VerifyMigrationChain(ctx, tx, "fleet", schema.Migrations, false)
	})
	if err != nil {
		return errors.New("fleet observer login, privileges or migration chain unverified")
	}
	return nil
}
