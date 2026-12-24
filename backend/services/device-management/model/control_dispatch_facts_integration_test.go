// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A hold that commits in another session after the coverage read and before the dispatch facts
// are read must change neither the floor nor the clearance: all of it is one snapshot, and the
// instant of the floor is the instant of the entries.
func TestDispatchFactsAreOneSnapshotOnPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	t.Cleanup(func() { require.NoError(t, api.CloseCommandEvidence()) })
	person := ctx
	ctx = signedFloorContext(t, ctx, enableLogicalFloors(t))
	ctx = auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeService, Tenant: tenant, Authorities: []string{"device:read"}})
	// A tenant with no claim head never reaches the read hook, so it holds one claim already.
	_, err := api.PlaceControlHold(person, pgDeviceHold("d-humid"))
	require.NoError(t, err)
	before, err := api.ControlAdmissionEvidenceFor(ctx, dispatchRequest(true))
	require.NoError(t, err)
	require.True(t, *before.Dispatch.Clear)

	var raced atomic.Bool
	controlCoverageReadHook = func(*gorm.DB) {
		if raced.Swap(true) {
			return
		}
		other := core.WithSystemContext(ctx)
		_, err := api.PlaceControlHold(person, pgDeviceHold("d-arid"))
		require.NoError(t, err)
		require.NoError(t, api.RDB.Database.WithContext(other).Create(&holdIntent{TenantId: tenant, RequestID: uuid.NewString(), Phase: holdPending, Request: []byte("{}"), Seal: []byte("{}"), StartedAt: time.Now()}).Error)
	}
	t.Cleanup(func() { controlCoverageReadHook = nil })
	got, err := api.ControlAdmissionEvidenceFor(ctx, dispatchRequest(true))
	require.NoError(t, err)
	require.True(t, raced.Load(), "the other session never committed")
	require.Equal(t, before.Generation, got.Generation, "the entries saw the later hold")
	require.Equal(t, got.Generation, got.Dispatch.Floor.Generation, "the floor saw another snapshot than the entries")
	require.True(t, got.Dispatch.Floor.ObservedAt.Equal(got.At), "two instants in one answer")
	require.True(t, *got.Dispatch.Clear, "the clearance saw a hold the entries did not")

	controlCoverageReadHook = nil
	after, err := api.ControlAdmissionEvidenceFor(ctx, dispatchRequest(true))
	require.NoError(t, err)
	require.Greater(t, after.Generation, got.Generation)
	require.False(t, *after.Dispatch.Clear)
}
