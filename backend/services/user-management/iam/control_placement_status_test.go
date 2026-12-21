// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// With enforcement off (this build), status never reads placement: an open request answers
// RECOVERY_REQUIRED from the journal alone, exactly as before the route check existed, and a
// tenant with no request answers nothing. The probe is a placement that cannot be read at all;
// the armed coordinator, which does read it for the same request, fails on it.
func TestStatusOffPathReadsNoPlacement(t *testing.T) {
	c, in := coordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	// From here placement is authoritative but unreadable (no placement tables exist).
	c.store.db.Microservice = &core.Microservice{InstanceId: "unreadable", FunctionalArea: "user-management"}

	_, err = c.Status(ctx, in.Tenant)
	require.ErrorContains(t, err, "no such table: iam_partition_config", "the armed status reads placement for an open request")

	closed := c.store.Coordinator(nil, nil, nil, "")
	status, err := closed.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, recoveryRequired, status.Phase)
	require.Equal(t, control.ModeShadow, status.Effective)
	require.False(t, status.Active)
	for _, b := range status.Blockers {
		require.NotEqual(t, placementChangedBlocker.Code, b.Code)
	}
	byID, err := closed.status(ctx, journalKey{in.Tenant, status.Incarnation, in.RequestID})
	require.NoError(t, err)
	require.Equal(t, recoveryRequired, byID.Phase)

	// Ordinary traffic: a tenant with no activation at all.
	other := Tenant{Token: "plain", Enabled: true}
	require.NoError(t, c.store.sys(ctx).Create(&other).Error)
	none, err := closed.Status(ctx, other.Token)
	require.NoError(t, err)
	require.Nil(t, none)
}
