// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestInactivityAlarmSyncLockConflict(t *testing.T) {
	for _, tc := range []struct {
		code  string
		retry bool
	}{
		{"55P03", true},
		{"40P01", true}, // A backfill can lose a deadlock even with SKIP LOCKED (#3817).
		{"40001", false},
		{"57014", false},
		{"23505", false},
	} {
		t.Run(tc.code, func(t *testing.T) {
			err := fmt.Errorf("backfill: %w", &pgconn.PgError{Code: tc.code})
			require.Equal(t, tc.retry, isInactivityAlarmSyncLockConflict(err))
		})
	}
	require.False(t, isInactivityAlarmSyncLockConflict(errors.New("40P01")))
}
