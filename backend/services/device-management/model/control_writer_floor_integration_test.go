// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Each case reaches the raise one defect away from a good one, and the last
// case raises. A refused raise leaves the floor at 0.
func TestClaimsV20DMWriterFloorRaise(t *testing.T) {
	db := postgresRdbManagerWithMigrations(t, fmt.Sprintf("dcdmfloor%d", time.Now().UnixNano()), schema.Migrations).DB(core.WithSystemContext(t.Context()))
	floor := schema.ControlWriterFloor
	role := fmt.Sprintf("dcfloor_%d", time.Now().UnixNano())
	require.NoError(t, db.Exec(`CREATE ROLE `+role+` LOGIN`).Error)
	t.Cleanup(func() {
		db.Exec(`DELETE FROM "device-management".control_writer_generations`)
		db.Exec(`DROP ROLE IF EXISTS ` + role)
	})
	minimum := func() (n int64) {
		require.NoError(t, db.Raw(`SELECT minimum_protocol FROM "device-management".control_writer_admission`).Scan(&n).Error)
		return
	}
	gen := func() int64 {
		n, err := floor.Generation(t.Context(), db)
		require.NoError(t, err)
		return n
	}
	raise := func() error {
		return floor.Raise(t.Context(), db, controljournal.WriterRaise{Protocol: 3, ExpectedGeneration: gen()})
	}

	require.ErrorIs(t, raise(), controljournal.ErrNoWriters)

	var owner string
	require.NoError(t, db.Raw(`SELECT session_user`).Scan(&owner).Error)
	require.ErrorIs(t, floor.Register(t.Context(), db, owner, 3), controljournal.ErrWriterNotQualified, "a superuser login")
	// The schema owner's login is shared with older pods. Make the new role the owner, so only that rule applies to it.
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec(`ALTER SCHEMA "device-management" OWNER TO `+role).Error)
		require.ErrorIs(t, floor.Register(t.Context(), tx, role, 3), controljournal.ErrWriterNotQualified, "the schema owner's login")
		return gorm.ErrInvalidTransaction // roll the owner change back
	}), gorm.ErrInvalidTransaction)
	require.ErrorIs(t, floor.Register(t.Context(), db, "no_such_login", 3), controljournal.ErrWriterNotQualified)

	require.NoError(t, floor.Register(t.Context(), db, role, 2))
	require.ErrorIs(t, raise(), controljournal.ErrWriterNotQualified, "registered below the protocol")
	require.NoError(t, floor.Register(t.Context(), db, role, 3))

	stale := gen()
	require.NoError(t, floor.Register(t.Context(), db, role, 3)) // any registration change advances it
	require.ErrorIs(t, floor.Raise(t.Context(), db, controljournal.WriterRaise{Protocol: 3, ExpectedGeneration: stale}), controljournal.ErrStaleWriterSnapshot)

	require.NoError(t, db.Exec(`ALTER ROLE `+role+` NOLOGIN`).Error)
	require.ErrorIs(t, raise(), controljournal.ErrWriterNotQualified, "login switched off after registration")
	require.NoError(t, db.Exec(`ALTER ROLE `+role+` LOGIN`).Error)

	// A guard whose condition never holds is still an enabled guard to the database's count.
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec(`CREATE OR REPLACE TRIGGER dc_admit_control_writer BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON "device-management".control_activation_stages FOR EACH STATEMENT WHEN (false) EXECUTE FUNCTION "device-management".dc_admit_control_writer(); ALTER TABLE "device-management".control_activation_stages ENABLE ALWAYS TRIGGER dc_admit_control_writer`).Error)
		require.ErrorContains(t, floor.Raise(t.Context(), tx, controljournal.WriterRaise{Protocol: 3, ExpectedGeneration: gen()}), "catalog")
		return gorm.ErrInvalidTransaction // roll the plant back
	}), gorm.ErrInvalidTransaction)
	require.EqualValues(t, 0, minimum())

	require.NoError(t, raise())
	require.EqualValues(t, 3, minimum())
}
