// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

type operationFixture struct {
	adoptionFixture
	actor *Actor
	base  string
}

// newOperationFixture is a managed instance with a connected runner, on both sides.
func newOperationFixture(t *testing.T) operationFixture {
	t.Helper()
	return seedOperationFixture(t, pgtest.OpenArea(t, "fleet").Gorm)
}

func seedOperationFixture(t *testing.T, db *gorm.DB) operationFixture {
	t.Helper()
	f := seedAdoptionFixture(t, db)
	ctx := t.Context()
	digest := f.plan(t)
	require.NoError(t, f.AcceptPlan(ctx, "project-a", f.actor, digest, BuildCatalog("v1.14.0"), time.Minute))
	require.NoError(t, f.db.Exec(`INSERT INTO provider_project_grants (project_id, issuer, subject, incarnation, permission)
		VALUES ('project-a','issuer','actor','inc1.test','management:authorize')`).Error)

	live := newRequestFixture(t, "Upgrade")
	e := live.enrollment
	e.ResourceVersion = "11"
	e.Status.Capability.ExecutableActions = []api.OperationAction{api.ActionUpgrade}
	e.Spec.ManagedInstances[0].PlanDigest = "sha256:" + digest
	e.Spec.ManagedInstances[0].ApprovedAt = metav1.Now()
	instance := &f.list.Items[0]
	instance.Status = api.InstanceStatus{ObservedGeneration: 4, Conditions: live.target.Status.Conditions}
	require.NoError(t, f.Observe(ctx, "project-a", "cluster-1", time.Now(), e, f.list))
	require.NoError(t, f.AuthorizeManagement(ctx, "project-a", f.record.ID, digest, f.actor))

	actor := f.actor
	actor.console = true
	f.h = operationHandler(f.PostgresStore, &actor)
	return operationFixture{adoptionFixture: f, actor: &actor, base: "/instances/" + f.record.ID}
}

// operationHandler serves store with *actor at the console.
func operationHandler(store *PostgresStore, actor *Actor) http.Handler {
	h := &handler{store: store, areas: BuildCatalog("v1.14.0"), maxAge: time.Minute, now: time.Now,
		verify: func(context.Context, string) (Actor, error) { return *actor, nil },
		ops:    newOperations(store, store.db, time.Minute)}
	mux := http.NewServeMux()
	h.registerRoutes(mux.HandleFunc)
	return mux
}

// Preflight and management answer from what the observer stored.
func TestFleetPGPreflight(t *testing.T) {
	f := newOperationFixture(t)
	var managed Management
	require.NoError(t, json.Unmarshal(previewRequest(t, f.h, http.MethodGet, f.base+"/management", nil, http.StatusOK), &managed))
	require.Equal(t, ManagementActive, managed.State)
	check := func(query string) (codes []string) {
		var out Preflight
		require.NoError(t, json.Unmarshal(previewRequest(t, f.h, http.MethodGet, f.base+"/preflight?"+query, nil, http.StatusOK), &out))
		for _, p := range out.Problems {
			codes = append(codes, p.Code)
		}
		require.Equal(t, len(codes) == 0, out.Ready)
		return codes
	}
	require.Equal(t, []string{"DeliveryOff"}, check("action=Upgrade&release=v1.17.0"), "no observer sends changes yet")
	require.NoError(t, f.db.Exec("UPDATE provider_clusters SET delivery_at = now()").Error)
	require.Empty(t, check("action=Upgrade&release=v1.17.0"))
	require.Contains(t, check("action=AreaChange&enable=mcp"), "RunnerOffline")
}
