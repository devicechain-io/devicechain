// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A caller that passes its own declaration (the snapshot post) must see a failed
// SHARED attribute read as an error, and its transaction must roll back. With the
// read's error shadowed, the nil document it returned was dereferenced instead.
func TestDeclaredReconcilePropagatesAttributeReadFailure(t *testing.T) {
	api, ctx := configTestApi(t)
	dev := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	db := api.RDB.DB(ctx)
	keys, version, err := activeConfigurationDeclaration(db, dev.ID)
	require.NoError(t, err)
	require.NotNil(t, version)
	require.NoError(t, db.Exec("CREATE TABLE declared_read_probe (n INTEGER)").Error)

	boom := errors.New("injected attribute read failure")
	failing := false
	const name = "test:fail_declared_attribute_read"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(name, func(tx *gorm.DB) {
		if failing && tx.Statement.Table == "entity_attributes" {
			_ = tx.AddError(boom)
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove(name) })

	var minted *DeviceConfigurationRevision
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("INSERT INTO declared_read_probe (n) VALUES (1)").Error; err != nil {
			return err
		}
		failing = true
		defer func() { failing = false }()
		var err error
		minted, err = api.reconcileDeclaredConfiguration(ctx, tx, dev.ID,
			&configurationDeclaration{keys: keys, version: version}, []string{"k"}, true, nil)
		return err
	})
	require.ErrorIs(t, err, boom)
	require.Nil(t, minted)

	var probes int64
	require.NoError(t, db.Raw("SELECT COUNT(*) FROM declared_read_probe").Scan(&probes).Error)
	require.Zero(t, probes, "the transaction's earlier write must roll back")
	require.Zero(t, countRevisions(t, api, ctx))
}
