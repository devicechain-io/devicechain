// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestLookAtClaims(t *testing.T) {
	api, ctx, advance := controlFixture(t)
	tenant, _ := core.TenantFromContext(ctx)
	background := t.Context() // an owner request carries neither a tenant nor a caller
	look := func(after uint64) controljournal.ClaimsSeen {
		t.Helper()
		seen, err := api.LookAtClaims(background, controljournal.ClaimsLook{Tenant: tenant, After: after})
		require.NoError(t, err)
		return seen
	}
	require.Equal(t, controljournal.ClaimsSeen{}, look(0))

	device, err := api.PlaceControlHold(ctx, deviceHold("d-arid"))
	require.NoError(t, err)
	group, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	seen := look(0)
	require.Equal(t, controlGeneration(t, api, ctx), seen.Generation)
	require.EqualValues(t, 2, seen.Live)
	require.Zero(t, seen.Next)
	require.Equal(t, []controljournal.LiveClaim{
		{ID: uint64(device.ID), Token: device.Token, Holder: device.HolderRef, ScopeKind: "DEVICE", Scope: "d-arid", Reason: "pump service", ExpiresAt: device.LeaseUntil.UTC()},
		{ID: uint64(group.ID), Token: group.Token, Holder: group.HolderRef, ScopeKind: "GROUP_VERSION", Scope: "arid@1", Reason: "site work", ExpiresAt: group.LeaseUntil.UTC()},
	}, seen.Claims)
	require.Len(t, look(uint64(device.ID)).Claims, 1)
	other, err := api.LookAtClaims(background, controljournal.ClaimsLook{Tenant: "another"})
	require.NoError(t, err)
	require.Equal(t, controljournal.ClaimsSeen{}, other)

	// A page is bounded by rows and by bytes, and the pages together miss nothing.
	db := api.RDB.DB(ctx)
	for i := range controljournal.MaxClaimsPage + 10 {
		c := *device
		c.ID, c.Token = 0, fmt.Sprintf("bulk-%d", i)
		if i < 10 {
			c.Reason = strings.Repeat("<", MaxControlHoldReasonBytes) // six bytes each once encoded
		}
		require.NoError(t, db.Create(&c).Error)
	}
	total, pages, after := 0, 0, uint64(0)
	for {
		seen := look(after)
		require.LessOrEqual(t, len(seen.Claims), controljournal.MaxClaimsPage)
		total, pages = total+len(seen.Claims), pages+1
		require.EqualValues(t, controljournal.MaxClaimsPage+12, seen.Live)
		if after = seen.Next; after == 0 {
			break
		}
	}
	require.Equal(t, controljournal.MaxClaimsPage+12, total)
	require.Greater(t, pages, 2, "long reasons end a page early")

	// A claim whose lease ran out holds nothing, whether or not the sweep has seen it.
	advance(2 * time.Hour)
	require.Zero(t, look(0).Live)
	require.Empty(t, look(0).Claims)
}
