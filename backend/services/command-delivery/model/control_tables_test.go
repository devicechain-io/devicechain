// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/controljournal/controltest"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"gorm.io/gorm"
)

func init() { sqlitetest.Prepare = controlTables }

// controlTables gives a SQLite fixture the tables an admission and a dispatch read. A fixture
// that opens its database without sqlitetest calls it itself.
func controlTables(t testing.TB, db *gorm.DB) {
	t.Helper()
	controltest.Tables(t, db)
	if err := db.AutoMigrate(&dispatchReservation{}, &handoffReceipt{}, &externalRouteHistory{},
		&httpPullExclusion{}, &CommandRouteExclusion{}, &rdb.PurgedTenant{}); err != nil {
		t.Fatalf("control tables: %v", err)
	}
}
