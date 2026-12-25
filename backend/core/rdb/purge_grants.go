// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"fmt"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// WriterFloorTables decide which logins may write claims. The tenant purge has no rights on them,
// since their catalog check allows none but the owner's, and leaves them out of its sweep
// (tenantpurge.writerFloorExemption).
var WriterFloorTables = []string{"control_writer_admission", "control_writer_generations"}

// grantTenantPurge lets the tenant deletion login read and write the rows of a schema that the
// instance's login no longer reaches (config.SchemaOwnerLoginKey). The owner grants it, after the
// chain and under the migration lock, so a table a release adds is covered when it is created. It
// gives no CREATE on the schema and no TRUNCATE, TRIGGER or REFERENCES on a table.
func grantTenantPurge(ctx context.Context, db *gorm.DB, ms *core.Microservice) error {
	area := ms.FunctionalArea
	if config.SchemaOwnerLoginKey(area) == "" || db.Dialector.Name() != "postgres" {
		return nil
	}
	login := config.LoginRoleName(ms.InstanceId, "tenant-purge")
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var exists bool
		if err := tx.Raw("SELECT EXISTS (SELECT FROM pg_roles WHERE rolname = ?)", login).Scan(&exists).Error; err != nil {
			return err
		}
		if !exists {
			log.Warn().Str("login", login).Msg("The tenant deletion login does not exist, so it was given no rights on this schema. `dcctl upgrade` creates it. Restart this service afterwards.")
			return nil
		}
		schema, role := QuoteIdentifier(area), QuoteIdentifier(login)
		stmts := []string{
			fmt.Sprintf("GRANT USAGE ON SCHEMA %s TO %s", schema, role),
			fmt.Sprintf("GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %s TO %s", schema, role),
			fmt.Sprintf("GRANT USAGE ON ALL SEQUENCES IN SCHEMA %s TO %s", schema, role),
		}
		for _, table := range WriterFloorTables {
			if tx.Migrator().HasTable(area + "." + table) {
				stmts = append(stmts, fmt.Sprintf("REVOKE ALL ON %s.%s FROM %s", schema, table, role))
			}
		}
		for _, stmt := range stmts {
			if err := tx.Exec(stmt).Error; err != nil {
				return fmt.Errorf("granting the tenant deletion login its rows in %s: %w", area, err)
			}
		}
		return nil
	})
}
