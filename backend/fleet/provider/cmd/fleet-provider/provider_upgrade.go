// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// Check the actual serving pool before starting any readers or listeners.
// As in identity's ModeVerifyOnly, every local ID and privilege is required.
// A newer grant stamp may add only the row privileges core permits.
func verifyConsoleDatabase(db *gorm.DB) error {
	err := rdb.ReadSnapshotDB(context.Background(), db, rdb.SnapshotOptions{}, func(tx *gorm.DB) error {
		ctx := tx.Statement.Context
		var database, login string
		if tx.Raw("SELECT current_database(), current_user").Row().Scan(&database, &login) != nil || login != rdb.AreaRoleName(database, "fleet") {
			return errors.New("wrong fleet login")
		}
		if _, err := rdb.VerifyRuntimePrivileges(ctx, tx, "fleet", provider.RuntimeGrants()); err != nil {
			return err
		}
		return rdb.VerifyMigrationChain(ctx, tx, "fleet", schema.Migrations, false)
	})
	if err != nil {
		return errors.New("fleet provider migration chain or runtime privileges unverified")
	}
	return nil
}
