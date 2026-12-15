// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"time"

	"gorm.io/gorm"
)

// WallNow samples the PostgreSQL wall clock once on db. Call it after any
// lock wait and reuse the result for decisions and stamps that must agree.
// Only non-PostgreSQL callers use fallback (typically a SQLite fixture clock).
// The caller owns any time zone conversion.
func WallNow(db *gorm.DB, fallback func() time.Time) (time.Time, error) {
	if db.Dialector.Name() != "postgres" {
		return fallback(), nil
	}
	var now time.Time
	err := db.Raw("SELECT clock_timestamp()").Scan(&now).Error
	return now, err
}

// WallNowExpr returns a volatile PostgreSQL expression evaluated where it
// appears in SQL. For a single shared reading, use WallNow. Other dialects
// get the value of fallback at the time of this call.
func WallNowExpr(db *gorm.DB, fallback func() time.Time) any {
	if db.Dialector.Name() == "postgres" {
		return gorm.Expr("clock_timestamp()")
	}
	return fallback()
}
