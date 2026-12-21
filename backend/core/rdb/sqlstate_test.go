// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestSQLStatePredicates(t *testing.T) {
	for _, tc := range []struct {
		code                                    string
		unavailable, canceled, full, contention bool
	}{
		{"28P01", false, false, false, false},
		{"28000", false, false, false, false},
		{"55P03", true, false, false, true},
		{"40P01", false, false, false, true},
		{"40001", false, false, false, true},
		{"57014", false, true, false, false},
		{"53200", false, false, true, false},
		{"25P03", false, false, false, false},
		{"23505", false, false, false, false},
		{"", false, false, false, false},
	} {
		pg := &pgconn.PgError{Code: tc.code}
		errs := []error{pg, fmt.Errorf("wrapped: %w", pg)}
		if tc.code == "" {
			errs = []error{nil, errors.New("SQLSTATE 55P03")}
		}
		for _, err := range errs {
			if got := SQLState(err); got != tc.code {
				t.Errorf("SQLState(%v) = %q, want %q", err, got, tc.code)
			}
			if IsTooManyConnections(err) {
				t.Errorf("%v classified as too_many_connections", err)
			}
			if IsInvalidPassword(err) != (tc.code == "28P01") {
				t.Errorf("wrong password classification for %v", err)
			}
			if IsDeadlock(err) != (tc.code == "40P01") || IsSerializationFailure(err) != (tc.code == "40001") ||
				IsIdleInTransactionTimeout(err) != (tc.code == "25P03") {
				t.Errorf("wrong transaction state for %v", err)
			}
			if IsLockNotAvailable(err) != tc.unavailable || IsStatementCanceled(err) != tc.canceled ||
				IsLockTableFull(err) != tc.full || IsLockContention(err) != tc.contention {
				t.Errorf("unexpected classification for %v: unavailable=%t canceled=%t full=%t contention=%t",
					err, IsLockNotAvailable(err), IsStatementCanceled(err), IsLockTableFull(err), IsLockContention(err))
			}
		}
	}
}

func TestTooManyConnections(t *testing.T) {
	if !IsTooManyConnections(fmt.Errorf("connecting: %w", &pgconn.PgError{Code: "53300"})) {
		t.Error("a wrapped too_many_connections was not recognized")
	}
	if IsTooManyConnections(&pgconn.PgError{Code: "53200"}) || IsTooManyConnections(nil) {
		t.Error("another state was classified as too_many_connections")
	}
}

func TestServerAndSchemaStates(t *testing.T) {
	for _, code := range []string{"57P01", "57P02", "57P03", "57P04", "42P01", "42501", "42P06", "42P07"} {
		err := fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: code})
		if IsServerUnavailable(err) != (code == "57P01" || code == "57P02" || code == "57P03") ||
			IsUndefinedTable(err) != (code == "42P01") || IsInsufficientPrivilege(err) != (code == "42501") ||
			IsDuplicateSchema(err) != (code == "42P06") {
			t.Errorf("wrong server or schema classification for %s", code)
		}
	}
}
