// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claims_dormant

// The shipped build cannot dispatch without PostgreSQL (the update issuer), so on SQLite these run
// in the claims_dormant pass; rollout_schedule_integration_test.go covers the shipped build.
package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/stretchr/testify/require"
)

func (e *rolloutEnv) schedule(t *testing.T, maxInFlight int, startAt *time.Time) {
	t.Helper()
	ctx := tenantCtx("acme")
	_, err := e.api.CreateRollout(ctx, RolloutCreateRequest{Token: "r1", ArtifactToken: "fw-2", GroupToken: "fleet",
		MaxInFlight: maxInFlight, StartAt: startAt})
	require.NoError(t, err)
	_, err = e.api.StartRollout(ctx, "r1")
	require.NoError(t, err)
}

func (e *rolloutEnv) pass(t *testing.T) {
	t.Helper()
	_, err := e.api.AdvanceRollouts(context.Background())
	require.NoError(t, err)
}

func TestARolloutTellsNobodyBeforeItsStartTime(t *testing.T) {
	e := newRolloutEnv(t, 2)
	at := e.clock.Add(3 * time.Hour)
	e.schedule(t, 5, &at)
	e.groups.set("acme", "fleet", "dev-0", "dev-1", "dev-2")
	e.pass(t)
	r := e.rollout(t, "r1")
	require.Equal(t, RolloutRunning, r.Rollout.State)
	require.Equal(t, 2, r.Progress.Pending, "the group was frozen at the start, not at the start time")
	require.True(t, e.api.RolloutWaitingUntil(r.Rollout).Equal(at))
	require.Empty(t, e.desired.sent)
	require.Equal(t, -5, r.Rollout.MaxInFlight, "a pod that does not know the start time must find no free slot")
	require.Equal(t, 5, r.Rollout.InFlightLimit())

	e.advance(3 * time.Hour)
	e.pass(t)
	require.Equal(t, 2, e.rollout(t, "r1").Progress.InFlight)
	require.Equal(t, []string{ota.KindUpdateAssignment}, e.desired.kinds(t, "dev-0"))
}
