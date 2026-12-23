// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backfill

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// setStatementTimeout changes the timeout on the pinned rollup session. Zero is
// reserved for an indivisible hourly refresh. Round a positive sub-millisecond
// allowance up to PostgreSQL's smallest finite timeout. A nonzero deadline
// supplies the remaining allowance of a two-level refresh on every attempt.
func setStatementTimeout(db *gorm.DB, timeout time.Duration, deadline time.Time) error {
	// A plain SET needs no prepare round trip, but PostgreSQL still starts the
	// old timer before executing it. Retry only this idempotent SET, and only
	// when that timer fires. Keep the caller's context on subsequent work.
	setup, cancel := context.WithTimeout(db.Statement.Context, time.Second)
	defer cancel()
	for {
		if err := setup.Err(); err != nil {
			return err
		}
		if !deadline.IsZero() {
			timeout = time.Until(deadline)
			if timeout <= 0 {
				break
			}
		}
		millis := timeout.Milliseconds()
		if timeout > 0 {
			millis = max(1, millis)
		}
		query := `SET statement_timeout = ` + strconv.FormatInt(millis, 10)
		err := db.WithContext(setup).Exec(query).Error
		if err == nil && !deadline.IsZero() && !time.Now().Before(deadline) {
			break
		}
		var pgErr *pgconn.PgError
		if !rdb.IsStatementCanceled(err) || !errors.As(err, &pgErr) ||
			pgErr.Message != "canceling statement due to statement timeout" {
			return err
		}
	}
	return &pgconn.PgError{Code: "57014", Message: "the window's refresh budget was spent on the minute aggregate"}
}
