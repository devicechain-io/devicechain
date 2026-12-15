// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestArmLockRetry(t *testing.T) {
	busy := &pgconn.PgError{Code: "55P03"}
	drift := errors.New("incorrect guard")
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"busy", busy, 3},
		{"drift", drift, 1},
		{"recovered", nil, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempts := 0
			err := retryGuardLock(t.Context(), func() error {
				attempts++
				if attempts == 1 && tc.err == nil {
					return busy
				}
				return tc.err
			})
			require.ErrorIs(t, err, tc.err)
			require.Equal(t, tc.want, attempts)
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, retryGuardLock(ctx, func() error { return busy }), context.Canceled)
}
