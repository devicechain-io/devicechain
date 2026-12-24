// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"testing"

	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
)

// An update opened before units were stamped (NULL generation, as every one carried over from
// before physical units is) belongs to the original unit: it keeps matching its device while the
// device is on generation 0 and the incarnation agrees, and never matches a replacement unit.
func TestLegacyAssignmentBelongsToTheOriginalUnit(t *testing.T) {
	on := func(incarnation uint64, generation uint) DeviceFacts {
		return DeviceFacts{Incarnation: incarnation, Unit: &unitswap.ResolvedUnit{Tenant: "acme", DeviceID: uint(incarnation), Generation: generation}}
	}
	legacy := UpdateAssignment{DeviceIncarnation: sql.NullInt64{Int64: 5, Valid: true}}
	stamped := func(generation int64) UpdateAssignment {
		return UpdateAssignment{DeviceIncarnation: sql.NullInt64{Int64: 5, Valid: true}, UnitGeneration: sql.NullInt64{Int64: generation, Valid: true}}
	}
	require.True(t, assignmentIsForDevice(legacy, on(5, 0)), "an open update survives turning the mode on")
	require.False(t, assignmentIsForDevice(legacy, on(5, 1)), "a replacement unit is not credited with the original unit's update")
	require.False(t, assignmentIsForDevice(legacy, on(6, 0)), "another device incarnation never matches")
	require.True(t, assignmentIsForDevice(legacy, DeviceFacts{Incarnation: 5}), "mode off: unchanged")
	require.False(t, assignmentIsForDevice(stamped(0), DeviceFacts{Incarnation: 5}), "a stamped row needs the unit")
	require.True(t, assignmentIsForDevice(stamped(2), on(5, 2)))
	require.False(t, assignmentIsForDevice(stamped(0), on(5, 2)))
}
