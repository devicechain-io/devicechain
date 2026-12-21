// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

// 105 locks entity_attributes behind a 500 ms lock_timeout while previous-release
// pods still write attributes. Losing that wait, or a deadlock, is retried a
// bounded number of times; any other failure is returned at once.
func TestOwnerMigrationRetriesOnlyLockLoss(t *testing.T) {
	// The bound is pinned here, not read from the constant, so a change to it is seen.
	const bound = 3
	for code, attempts := range map[string]int{"55P03": bound, "40P01": bound, "23514": 1, "": 1} {
		n := 0
		failure := error(&pgconn.PgError{Code: code})
		if code == "" {
			failure = errors.New("unexpected device control catalog")
		}
		err := retryOwnerMigration(t.Context(), ownerMigrationAttempts, func() error { n++; return failure })
		require.ErrorIs(t, err, failure, code)
		require.Equal(t, attempts, n, code)
	}
	n := 0
	require.NoError(t, retryOwnerMigration(t.Context(), ownerMigrationAttempts, func() error {
		if n++; n < bound {
			return &pgconn.PgError{Code: "55P03"}
		}
		return nil
	}))
	require.Equal(t, bound, n)
}
