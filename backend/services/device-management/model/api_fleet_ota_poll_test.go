// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A line whose evidence has not advanced is polled slowly the longer it has been posted, capped at
// five minutes; a fresh line, or one with no posting time, is polled every second.
func TestFleetOTAPollDelayGrowsWithAge(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	at := func(age time.Duration) sql.NullTime { return sql.NullTime{Time: now.Add(-age), Valid: true} }
	require.Equal(t, time.Second, fleetOTAPollDelay(sql.NullTime{}, now))
	require.Equal(t, time.Second, fleetOTAPollDelay(at(10*time.Second), now))
	require.Equal(t, 3*time.Minute, fleetOTAPollDelay(at(time.Hour), now))
	require.Equal(t, 5*time.Minute, fleetOTAPollDelay(at(30*24*time.Hour), now))
}
