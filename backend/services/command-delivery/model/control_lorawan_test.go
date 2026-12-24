// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func lorawanProof(t *testing.T, db *gorm.DB, key dispatchTenantEpoch, want bool) {
	t.Helper()
	out := adapterEvidence(key, true)
	require.NoError(t, commandRouteEvidence(db, &out, key))
	for _, route := range []string{RouteMarkCommandSent, RouteConfirmCommandDispatch} {
		require.Contains(t, out.Routes, controljournal.RouteEvidence{Route: route, Excluded: true})
	}
	require.Contains(t, out.Routes, controljournal.RouteEvidence{Route: "LORAWAN", Excluded: want})
}

// A broker dispatch is the input to lpwan.Adapter.handle. Only the winning
// confirmation is external. Observe the proof after the command leaves SENT,
// including when the adapter cannot persist a pending acknowledgement.
func TestLoRaWANConfirmationOutlivesCommand(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reach   Reach
		status  string
		success bool
	}{
		{"queued", ReachUnanswered, CommandSuccessful.String(), true},
		{"untracked", ReachUnanswered, CommandTimeout.String(), false},
		{"acknowledged", ReachAnswered, CommandSuccessful.String(), true},
		{"refused", ReachUnsent, CommandFailed.String(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, ctx, db, key := historyFixture(t, true)
			require.NoError(t, initializeCleanHistory(db, key))
			cmd := enqueueFor(t, api, ctx, "downlink", "pump")
			before, won, err := api.MarkSent(ctx, cmd.ID)
			require.NoError(t, err)
			require.True(t, won)
			nonce, won, err := api.ConfirmDispatch(ctx, cmd.Token, before)
			require.NoError(t, err)
			require.True(t, won)
			require.NotEqual(t, before, nonce)
			checkExposure(t, db, 2)
			done, err := api.MarkResponse(ctx, cmd.Token, cmd.DeviceToken, nonce, tc.success, tc.reach, nil, nil)
			require.NoError(t, err)
			require.Equal(t, tc.status, done.Status)
			closeForHistory(t, db, RouteMarkCommandSent, RouteConfirmCommandDispatch)
			lorawanProof(t, api.RDB.DB(ctx), key, false)
		})
	}
}

func TestLoRaWANPriorQueueSurvivesPlacementChange(t *testing.T) {
	_, _, db, key := historyFixture(t, true)
	require.NoError(t, initializeCleanHistory(db, key))
	closeForHistory(t, db, RouteMarkCommandSent, RouteConfirmCommandDispatch)
	lorawanProof(t, db, key, true)
	// Contradictory history from a different placement of this tenant.
	// The network server need not have changed with the store.
	other := key
	other.placement.Group++
	old := other.historyRow(externalExposed)
	require.NoError(t, db.Create(&old).Error)
	lorawanProof(t, db, key, false)
}

func TestLoRaWANReservedHandoffIsNotDrain(t *testing.T) {
	for _, state := range []handoff.AttemptState{handoff.Reserved, handoff.InFlight, handoff.Unknown, handoff.HandedOff} {
		t.Run(string(state), func(t *testing.T) {
			_, _, db, key := historyFixture(t, true)
			require.NoError(t, initializeCleanHistory(db, key))
			closeForHistory(t, db, RouteMarkCommandSent, RouteConfirmCommandDispatch)
			row := dispatchReservation{TenantId: key.tenant, Incarnation: 1, RequestID: "broker", State: handoff.HandedOff}
			row.Attempt.Request = handoff.ReserveRequest{Site: handoff.SiteMQTT, Transport: handoff.MQTT}
			require.NoError(t, db.Create(&row).Error)
			lorawanProof(t, db, key, true)
			row.RequestID, row.State = "external", state
			row.Attempt.Request = handoff.ReserveRequest{Site: handoff.SiteLPWAN, Transport: handoff.LPWAN}
			require.NoError(t, db.Create(&row).Error)
			lorawanProof(t, db, key, false)
		})
	}
}

func TestLoRaWANUnclassifiedOrUnreadableAttemptsBlock(t *testing.T) {
	api, ctx, db, key := historyFixture(t, true)
	require.NoError(t, initializeCleanHistory(db, key))
	closeForHistory(t, db, RouteMarkCommandSent, RouteConfirmCommandDispatch)
	row := dispatchReservation{TenantId: "peer", Incarnation: 1, RequestID: "missing", State: handoff.HandedOff}
	require.NoError(t, api.RDB.DB(core.WithTenant(ctx, "peer")).Create(&row).Error)
	lorawanProof(t, db, key, true)
	row.TenantId = key.tenant
	require.NoError(t, db.Create(&row).Error)
	lorawanProof(t, db, key, false)
	require.NoError(t, db.Exec("DROP TABLE command_dispatch_reservations").Error)
	out := adapterEvidence(key, true)
	require.Error(t, commandRouteEvidence(db, &out, key))
	require.NotContains(t, out.Routes, controljournal.RouteEvidence{Route: "LORAWAN", Excluded: true})
}

func TestLoRaWANDormantProofDoesNotReadEvenWithClosures(t *testing.T) {
	api, ctx, _, key := historyFixture(t, true)
	enableRouteExclusion(t, false)
	var queries []string
	api.RDB.Database.Logger = sqlRecorder{captured: &queries}
	out := adapterEvidence(key, true)
	clean, err := adapterRouteEvidence(api.RDB.DB(ctx), &out, key, map[string]CommandRouteExclusion{
		RouteMarkCommandSent: {}, RouteConfirmCommandDispatch: {},
	})
	require.NoError(t, err)
	require.Empty(t, clean)
	require.Contains(t, out.Routes, controljournal.RouteEvidence{Route: "LORAWAN", Excluded: false})
	require.Empty(t, queries)
}
