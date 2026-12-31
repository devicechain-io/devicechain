// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestParquetTwoPodsShareSlots(t *testing.T) {
	db := claimDB(t)
	a := seedClaim(t, db, "a", 1)
	b := seedClaim(t, db, "b", 2)
	c := seedClaim(t, db, "c", 3)
	d := seedClaim(t, db, "d", 4)
	firstClaim(t, a)
	second, err := b.Claim("two")
	require.NoError(t, err)
	require.NotNil(t, second)
	for i, candidate := range []ParquetClaims{c, d} {
		got, err := candidate.Claim([]string{"one", "two"}[i])
		require.NoError(t, err)
		require.Nil(t, got, "replicas must share the two slots")
	}
	require.NoError(t, b.Transition(*second, ParquetRunHold, nil, "CONFLICT"))
	firstClaim(t, c)
}

func TestParquetExpiredSlot(t *testing.T) {
	db := claimDB(t)
	a := seedClaim(t, db, "a", 1)
	b := seedClaim(t, db, "b", 2)
	c := seedClaim(t, db, "c", 3)
	old := firstClaim(t, a)
	firstClaim(t, b)
	require.NoError(t, db.Model(&old).Update("lease_until", old.Cycle).Error)
	firstClaim(t, c)
	got, err := a.Claim("two")
	require.NoError(t, err)
	require.Nil(t, got, "takeover needs a free slot too")
}

func TestParquetEndlessTenantYields(t *testing.T) {
	db := claimDB(t)
	a := seedClaim(t, db, "a", 1, 2, 3)
	seedClaim(t, db, "b", 1)
	run := firstClaim(t, a)
	require.NoError(t, a.Renew(run))
	var stored ParquetRun
	require.NoError(t, db.First(&stored).Error)
	require.True(t, stored.LeaseUntil.Equal(run.LeaseUntil), "heartbeat extended the turn")
	next, err := (ParquetClaims{DB: db}).Due(run.LeaseUntil.Add(time.Second), 2)
	require.NoError(t, err)
	require.Equal(t, []string{"b", "a"}, next)
}
