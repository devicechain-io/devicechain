// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto/md5"
	"encoding/hex"
	"testing"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

// The activation check and readiness compare md5(prosrc) of the installed function with a constant
// compiled into the service; the migration ships the text. This holds the two in step, so a change
// to either one fails here rather than reading as NOT_INSTALLED on every instance.
func TestEnforcementFunctionHashIsPinned(t *testing.T) {
	sum := md5.Sum([]byte(schema.AttributeWriterProtocolFunctionSource))
	require.Equal(t, FleetOperationEnforcementFunctionMD5, hex.EncodeToString(sum[:]),
		"the enforcing function's text changed: it is frozen once shipped; add a new function and migration instead")
	sum = md5.Sum([]byte(schema.AttributeWriterOriginFunctionSource))
	require.Equal(t, FleetOperationOriginFunctionMD5, hex.EncodeToString(sum[:]),
		"the origin guard's text changed: it is frozen once shipped; add a new function and migration instead")
}

func TestActivationCheckRefusesWithoutAGuardItCanSee(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	// Outside a transaction it cannot take the lock that makes its answer last.
	err := CheckFleetOperationActivation(db)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrFleetOperationNotActivated, "refusing to answer is not the same as answering no")
	require.Error(t, CheckFleetOperationActivation(nil))
	// Inside one, SQLite has no such guard to find: fail closed, never a plausible yes.
	require.ErrorIs(t, db.Transaction(CheckFleetOperationActivation), ErrFleetOperationNotActivated)
}

func TestTheMigrationIsANoOpWhereThereAreNoTriggers(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	migration := schema.NewAttributeWriterProtocolSchema()
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, migration.Migrate(db))
	require.Error(t, migration.Rollback(db))
}

func TestFleetOperationCatalogDecisionOverFromStates(t *testing.T) {
	require.Equal(t, "ENFORCED", fleetOperationEnforcementFromStates([]string{"O", "A"}))
	require.Equal(t, "DISABLED", fleetOperationEnforcementFromStates([]string{"O"}))
	require.Equal(t, "NOT_INSTALLED", fleetOperationEnforcementFromStates(nil))

	// Readiness reads the guard as a pair: ENFORCED only when both triggers are ALWAYS.
	guard := func(rows ...string) string {
		var rs []fleetOperationGuardRow
		for i := 0; i+1 < len(rows); i += 2 {
			rs = append(rs, fleetOperationGuardRow{Guard: rows[i], State: rows[i+1]})
		}
		return fleetOperationEnforcementFromStates(fleetOperationGuardStates(rs))
	}
	require.Equal(t, "ENFORCED", guard("protocol", "A", "origin", "A"))
	require.Equal(t, "NOT_INSTALLED", guard("protocol", "A"), "the first guard alone is not enforcement")
	require.Equal(t, "NOT_INSTALLED", guard("origin", "A"))
	require.Equal(t, "NOT_INSTALLED", guard())
	require.Equal(t, "DISABLED", guard("protocol", "A", "origin", "O"))
	require.Equal(t, "DISABLED", guard("protocol", "D", "origin", "A"))
	require.Equal(t, "DISABLED", guard("protocol", "R", "origin", "D"))
}
