// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/test/writeradmission"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestClaimsV20DMWriterCompatibility(t *testing.T) {
	instance := fmt.Sprintf("dcdmwarm%d", time.Now().UnixNano())
	id := schema.NewControlWriterAdmissionSchema().ID
	n := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == id })
	require.Positive(t, n)
	open := func(end int) *gorm.DB {
		return postgresRdbManagerWithMigrations(t, instance, schema.Migrations[:end]).DB(core.WithSystemContext(t.Context()))
	}
	db := open(n)
	writeradmission.Compatibility(t, db, func() { open(n + 1) }, func(conn *gorm.DB, n int) {
		require.NoError(t, protocolTx(t, conn, true, func(tx *gorm.DB) error {
			return tx.Exec(protocolInsert, "peer", "device", n, "SHARED", "climate").Error
		}))
	}, "device-management")
}

func TestClaimsV20DMWriterCatalog(t *testing.T) {
	db := postgresRdbManagerWithMigrations(t, "dcdmadmit", schema.Migrations).DB(core.WithSystemContext(t.Context()))
	writeradmission.Catalog(t, db, schema.CheckControlWriterAdmission)
}

func TestClaimsV20DMWriterRaceAndReplay(t *testing.T) {
	instance := fmt.Sprintf("dcdmraise%d", time.Now().UnixNano())
	open := func() *gorm.DB {
		return postgresRdbManagerWithMigrations(t, instance, schema.Migrations).DB(core.WithSystemContext(t.Context()))
	}
	db := open()
	writeradmission.Race(t, db, func() {
		id := schema.NewControlWriterAdmissionSchema().ID
		lost := db.Exec("DELETE FROM device_management_migrations WHERE id=?", id)
		require.NoError(t, lost.Error)
		require.EqualValues(t, 1, lost.RowsAffected)
		restarted := open()
		require.NoError(t, schema.CheckControlWriterAdmission(restarted))
		var marker string
		require.NoError(t, restarted.Raw("SELECT id FROM device_management_migrations WHERE id=?", id).Row().Scan(&marker))
		require.Equal(t, id, marker)
	}, []string{"entity_attributes", "device_configuration_revisions", "control_hold_intents"})
}

func TestClaimsV20DMWriterSnapshotBeforeInstall(t *testing.T) {
	instance := fmt.Sprintf("dcdmsnap%d", time.Now().UnixNano())
	id := schema.NewControlWriterAdmissionSchema().ID
	n := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == id })
	require.Positive(t, n)
	open := func(end int) *gorm.DB {
		return postgresRdbManagerWithMigrations(t, instance, schema.Migrations[:end]).DB(core.WithSystemContext(t.Context()))
	}
	writeradmission.SnapshotBeforeInstall(t, open(n), func() { open(n + 1) })
}
