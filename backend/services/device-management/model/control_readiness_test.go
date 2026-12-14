// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func TestReadinessFloorMatchesJournalSnapshot(t *testing.T) {
	p := rdb.EvidencePlacement{Known: true, Group: 1, Generation: 2}
	incarnation := rdb.TenantIncarnation{Known: true}
	floor := control.ClaimFloor{Tenant: "acme", Group: 1, Placement: 2, Presence: control.FloorAbsent, ObservedAt: time.Now()}
	require.True(t, matchesReadinessFloor(floor, "acme", p, incarnation))
	incarnation.Epoch = time.UnixMicro(3)
	require.False(t, matchesReadinessFloor(floor, "acme", p, incarnation))
	floor.Incarnation = 3
	require.True(t, matchesReadinessFloor(floor, "acme", p, incarnation))
	require.False(t, matchesReadinessFloor(floor, "other", p, incarnation))
	floor.Placement++
	require.False(t, matchesReadinessFloor(floor, "acme", p, incarnation))
	floor.Placement--
	floor.Group++
	require.False(t, matchesReadinessFloor(floor, "acme", p, incarnation))
}
