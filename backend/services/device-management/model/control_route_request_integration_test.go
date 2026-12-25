// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
)

func TestClaimsV20DMRequestedRoutesPostgres(t *testing.T) {
	api, ctx, tenant, _, _ := routeExclusionPG(t)
	ask := func(verb string) map[string]cj.RouteState {
		got, err := api.controlRoutes(ctx, cj.RouteControl{Verb: verb, Tenant: tenant, RequestID: "one",
			Actor: "operator", Reason: cj.RouteRequestReason + "one: test"})
		require.NoError(t, err)
		out := map[string]cj.RouteState{}
		for _, s := range got {
			out[s.Route] = s
		}
		require.Len(t, out, 3)
		return out
	}
	// The gauge counts every tenant, and this database keeps other tests' rows.
	left := func() (n float64) {
		for _, s := range api.SampleRoutesLeftClosed() {
			n += s.Value
		}
		return n
	}
	before := left()
	require.NoError(t, pullType(api, ctx, "puller"))
	for _, verb := range []string{cj.RouteCheck, cj.RouteClose} {
		got := ask(verb)
		require.NotEmpty(t, got[RouteHTTPPull].Refusal)
		require.Equal(t, []string{"puller"}, got[RouteHTTPPull].Users)
		for _, route := range requestedDeviceRoutes {
			require.Equal(t, RouteOpen, got[route].State, "%s: one refusal closes nothing", route)
		}
	}
	_, err := api.UpdateDeviceType(ctx, "puller", &DeviceTypeUpdateRequest{CommandChannel: dcgraphql.OptionalString{Set: true}})
	require.NoError(t, err)

	_, err = api.CloseDeviceRoute(ctx, RouteMQTT5, "ops", "retired by hand")
	require.NoError(t, err)
	closed := ask(cj.RouteClose)
	for _, route := range requestedDeviceRoutes {
		require.NotEqual(t, RouteOpen, closed[route].State, route)
	}
	// Closing again would replace a record left by an earlier binding, which an
	// enforcing tenant may still rely on.
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, sys.Model(&DeviceRouteExclusion{}).Where("tenant_id = ? AND route = ?", tenant, RouteDesiredConfiguration).
		Update("erasure_epoch", 99).Error)
	require.NoError(t, sys.Exec(`INSERT INTO "device-management".control_admission_policies
		(tenant_id, requested, effective, revision, activation_epoch, synced_at) VALUES (?, 'ENFORCE', 'ENFORCE', 2, 1, now())`, tenant).Error)
	require.Equal(t, cj.RouteFencedRefusal, ask(cj.RouteClose)[RouteDesiredConfiguration].Refusal)
	require.NoError(t, sys.Exec(`DELETE FROM "device-management".control_admission_policies WHERE tenant_id = ?`, tenant).Error)
	require.NoError(t, sys.Model(&DeviceRouteExclusion{}).Where("tenant_id = ? AND route = ?", tenant, RouteDesiredConfiguration).
		Update("erasure_epoch", 0).Error)

	require.False(t, closed[RouteHTTPPull].Since.IsZero())
	require.Equal(t, before+2, left(), "the two the request closed, not the operator's")
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).Exec(`INSERT INTO "device-management".control_admission_policies
		(tenant_id, requested, effective, revision, activation_epoch, synced_at) VALUES (?, 'ENFORCE', 'ENFORCE', 2, 1, now())`, tenant).Error)
	require.Equal(t, before, left(), "an enforcing tenant's routes are meant to be closed")
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).Where("tenant_id = ?", tenant).Delete(&cj.Policy{}).Error)
	reopened := ask(cj.RouteOpen)
	require.Equal(t, RouteOpen, reopened[RouteHTTPPull].State)
	require.Equal(t, RouteOpen, reopened[RouteDesiredConfiguration].State)
	require.NotEqual(t, RouteOpen, reopened[RouteMQTT5].State, "an operator's own closure stays")
}

// A revision saved while its route is closed is delivered when the route is
// reopened, without another save and without waiting for the device to sync.
func TestClaimsV20DMReopenedRouteDeliversPostgres(t *testing.T) {
	api, ctx, tenant, _, publisher := routeExclusionPG(t)
	ask := func(verb string) {
		_, err := api.controlRoutes(ctx, cj.RouteControl{Verb: verb, Tenant: tenant, RequestID: "one",
			Actor: "operator", Reason: cj.RouteRequestReason + "one: test"})
		require.NoError(t, err)
	}
	ask(cj.RouteClose)
	rev := desiredRouteRevision(t, api, ctx, "d-arid")
	api.publishMintedConfiguration(ctx, rev.DeviceId, rev)
	require.Empty(t, publisher.sent, "a closed route publishes nothing")
	ask(cj.RouteOpen)
	for token := ""; token != "d-arid"; {
		select {
		case token = <-publisher.sent:
		case <-time.After(10 * time.Second):
			t.Fatal("the revision saved while the route was closed was not delivered")
		}
	}
}
