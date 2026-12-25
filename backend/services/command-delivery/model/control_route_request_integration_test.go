// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestClaimsV20CDRequestedRoutesPostgres(t *testing.T) {
	api, ctx, _ := historyPostgres(t, "dcclaimsrequested")
	db, key := api.RDB.DB(ctx), historyKey(t, api, ctx)
	require.NoError(t, initializeCleanHistory(db, key))
	ask := func(verb string) map[string]cj.RouteState {
		got, err := api.controlRoutes(ctx, cj.RouteControl{Verb: verb, Tenant: "acme", RequestID: "one",
			Actor: "operator", Reason: cj.RouteRequestReason + "one: test"})
		require.NoError(t, err)
		out := map[string]cj.RouteState{}
		for _, s := range got {
			out[s.Route] = s
		}
		require.Len(t, out, 3)
		return out
	}
	require.Equal(t, RouteOpen, ask(cj.RouteCheck)[RouteMarkCommandSent].State)

	// A command already SENT keeps the route CLOSING, and a request cut short
	// there is still undone.
	routeCommand(t, api, ctx, "held")
	nonce, won, err := api.MarkSentByToken(ctx, "held")
	require.NoError(t, err)
	require.True(t, won)
	// A send an outside transport took before any closure is history a closure
	// cannot undo: nothing closes, and the adapter routes stay unproven.
	require.NotEmpty(t, ask(cj.RouteClose)[RouteMarkCommandSent].Refusal)
	require.Equal(t, RouteOpen, ask(cj.RouteCheck)[RouteMarkCommandSent].State)
	checkAdapters(t, db, key, true, false)
	require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&externalRouteHistory{}).Error)
	require.NoError(t, initializeCleanHistory(db, key))
	// A pull the device may still answer is waited for too, not an error.
	pulled := func(attempts any) {
		require.NoError(t, db.Model(&Command{}).Where("tenant_id = ? AND token = ?", "acme", "held").
			UpdateColumn("delivery_attempts", attempts).Error)
	}
	pulled(1)
	closing := ask(cj.RouteClose)
	require.Equal(t, RouteClosing, closing[RouteHTTPPull].State)
	require.Contains(t, closing[RouteHTTPPull].Note, "outstanding attempts")
	pulled(nil)
	require.Equal(t, RouteClosing, closing[RouteMarkCommandSent].State)
	require.EqualValues(t, 1, closing[RouteMarkCommandSent].Total)
	require.NotEmpty(t, closing[RouteMarkCommandSent].Note)
	undone := ask(cj.RouteOpen)
	require.Equal(t, RouteOpen, undone[RouteMarkCommandSent].State)
	require.Equal(t, RouteOpen, undone[RouteConfirmCommandDispatch].State)

	_, err = api.MarkResponse(ctx, "held", "pump-held", nonce, true, ReachAnswered, nil, nil)
	require.NoError(t, err)
	_, err = api.CloseCommandRoute(ctx, RouteConfirmCommandDispatch, "ops", "retired by hand")
	require.NoError(t, err)
	closed := ask(cj.RouteClose)
	for _, route := range requestedCommandRoutes {
		require.Equal(t, RouteClosed, closed[route].State, route)
	}
	checkAdapters(t, db, key, true, true) // what the closures were for
	reopened := ask(cj.RouteOpen)
	require.Equal(t, RouteOpen, reopened[RouteMarkCommandSent].State)
	require.Equal(t, RouteOpen, reopened[RouteHTTPPull].State)
	require.NotEqual(t, RouteOpen, reopened[RouteConfirmCommandDispatch].State, "an operator's own closure stays")

	// Closing again would replace a record left by an earlier binding, which an
	// enforcing tenant may still rely on.
	_, err = api.CloseCommandRoute(ctx, RouteMarkCommandSent, "ops", "again")
	require.NoError(t, err)
	_, err = api.SettleCommandRoute(ctx, RouteMarkCommandSent)
	require.NoError(t, err)
	require.NoError(t, db.Model(&CommandRouteExclusion{}).Where("tenant_id = ? AND route = ?", "acme", RouteMarkCommandSent).
		Update("erasure_epoch", 99).Error)
	system := api.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, system.Exec(`INSERT INTO "command-delivery".control_admission_policies
		(tenant_id, requested, effective, revision, activation_epoch, synced_at) VALUES ('acme', 'ENFORCE', 'ENFORCE', 2, 1, now())`).Error)
	fenced := ask(cj.RouteClose)
	require.Equal(t, cj.RouteFencedRefusal, fenced[RouteMarkCommandSent].Refusal)
	require.NoError(t, system.Exec(`DELETE FROM "command-delivery".control_admission_policies WHERE tenant_id = 'acme'`).Error)
	_, err = api.ReopenCommandRoute(ctx, RouteMarkCommandSent, "ops", "again")
	require.NoError(t, err)

	// So does an exposure left under another binding, which a LoRaWAN server may still hold.
	stale := key.historyRow("EXPOSED")
	stale.ErasureEpoch++
	require.NoError(t, db.Create(&stale).Error)
	require.NotEmpty(t, ask(cj.RouteClose)[RouteMarkCommandSent].Refusal)
	require.NoError(t, db.Where("tenant_id = ? AND erasure_epoch = ?", "acme", stale.ErasureEpoch).Delete(&externalRouteHistory{}).Error)

	// An adapter's own send, which the history does not record, refuses it too.
	native := dispatchReservation{TenantId: "acme", Incarnation: 1, RequestID: uuid.NewString(), ReservationID: uuid.NewString(),
		WinningNonce: "native", Sequence: 1, CommandID: 1, Device: "pump", State: handoff.HandedOff, StartBefore: time.Now()}
	require.NoError(t, db.Create(&native).Error)
	require.NotEmpty(t, ask(cj.RouteClose)[RouteMarkCommandSent].Refusal)
	require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&dispatchReservation{}).Error)

	// No history at all is not a clean one.
	require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&externalRouteHistory{}).Error)
	require.NotEmpty(t, ask(cj.RouteClose)[RouteMarkCommandSent].Refusal)
	require.NoError(t, initializeCleanHistory(db, key))

	// A history that shows an outside transport may hold commands closes nothing.
	require.NoError(t, db.Model(&externalRouteHistory{}).Where("tenant_id = ?", "acme").Update("state", "EXPOSED").Error)
	refused := ask(cj.RouteClose)
	require.NotEmpty(t, refused[RouteMarkCommandSent].Refusal)
	require.Equal(t, RouteOpen, refused[RouteMarkCommandSent].State)
}
