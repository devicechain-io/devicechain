// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// The old model stays fixed when the integration test adds revision.
type cachedReadRow struct {
	ID   int
	Name string
}

func cachedReadByID(db *gorm.DB, projected bool) *gorm.DB {
	q := db.Table("cached_reads").Where("id = ?", 1)
	if projected {
		return q.Select("id", "name")
	}
	return q
}

// Fleet, IAM and notifications use First and Find. Pending LoRaWAN
// acknowledgements also use Take. All three select the whole database row
// even though the destination struct only declares the old fields.
func TestPostgresCachedReadProjections(t *testing.T) {
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: unreachablePool{}}), &gorm.Config{DryRun: true})
	require.NoError(t, err)
	for _, result := range []*gorm.DB{
		cachedReadByID(db, false).First(&cachedReadRow{}),
		cachedReadByID(db, false).Find(&[]cachedReadRow{}),
		cachedReadByID(db, false).Take(&cachedReadRow{}),
	} {
		require.NoError(t, result.Error)
		require.Contains(t, result.Statement.SQL.String(), `SELECT * FROM "cached_reads"`)
	}
	control := cachedReadByID(db, true).First(&cachedReadRow{})
	require.NoError(t, control.Error)
	require.Contains(t, control.Statement.SQL.String(), `SELECT "id","name" FROM "cached_reads"`)
}
