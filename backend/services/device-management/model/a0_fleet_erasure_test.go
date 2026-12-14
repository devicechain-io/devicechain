// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestFleetErasureOrdersCountersAcrossChunks(t *testing.T) {
	e := postFixture(t, "v1", false)
	db := e.api.RDB.DB(e.ctx)
	other := *e.op
	other.ID, other.Token = 0, "erase-other"
	require.NoError(t, db.Create(&other).Error)
	// Give the earlier line to the later operation.
	require.NoError(t, db.Model(&e.line).Update("operation_id", other.ID).Error)
	line := FleetOperationLine{OperationId: int64(e.op.ID), Ordinal: 1, TargetId: e.line.TargetId, Posting: "PLANNED"}
	require.NoError(t, db.Create(&line).Error)
	require.Less(t, e.line.ID, line.ID)

	previous := fleetErasureChunk
	fleetErasureChunk = 1
	t.Cleanup(func() { fleetErasureChunk = previous })
	var locked []uint
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:erasure-locks", func(tx *gorm.DB) {
		lines, ok := tx.Statement.Dest.(*[]fleetErasureLine)
		lock, locking := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
		if ok && locking && lock.Strength == "UPDATE" {
			for _, l := range *lines {
				locked = append(locked, l.ID)
			}
		}
	}))
	var operations []int64
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:erasure-chunks", func(tx *gorm.DB) {
		if lines, ok := tx.Statement.Model.(*[]FleetOperationLine); ok {
			require.Equal(t, []uint{e.line.ID, line.ID}, locked, "lock all lines by ID before the first counter")
			require.Len(t, *lines, 1)
			operations = append(operations, (*lines)[0].OperationId)
		}
	}))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return redactFleetDeviceOnTx(tx, e.dev.ID)
	}))
	require.Equal(t, []int64{int64(e.op.ID), int64(other.ID)}, operations)
}

func TestFleetErasureRejectsLateLines(t *testing.T) {
	e := postFixture(t, "v1", false)
	db := e.api.RDB.DB(e.ctx)
	other := *e.op
	other.ID, other.Token = 0, "late"
	require.NoError(t, db.Create(&other).Error)
	late := FleetOperationLine{OperationId: int64(other.ID), Ordinal: 1, TargetId: e.line.TargetId, Posting: "PLANNED"}
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:late-line", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*[]FleetOperationLine); ok && late.ID == 0 {
			require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Create(&late).Error)
		}
	}))
	err := db.Transaction(func(tx *gorm.DB) error {
		return redactFleetDeviceOnTx(tx, e.dev.ID)
	})
	require.ErrorContains(t, err, "lines changed during device erasure")
	require.False(t, e.reload(t).RedactedAt.Valid)
}
