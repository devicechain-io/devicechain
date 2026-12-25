// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	j "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A tenant that returned to SHADOW writes SHARED attributes again, wherever the placement table
// stands. No signed statement reaches it any more.
func TestClaimsV20DMReturnedTenantWritesPostgres(t *testing.T) {
	for name, moves := range map[string]bool{"one database at generation 0": false, "another tenant moved": true} {
		t.Run(name, func(t *testing.T) {
			api, ctx, tenant := controlPG(t)
			forceClaimsWriter(t, tenant)
			shard := &movingShard{1}
			if moves {
				unused, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
				require.NoError(t, err)
				require.NoError(t, api.RDB.EnableSharding(shard, map[int]*gorm.DB{1: unused}))
			}
			activate := func(op j.OwnerOperation) {
				t.Helper()
				op.PlacementEpoch = 1
				if op.Target == control.ModeEnforce {
					closeRoutesForTest(t, api, ctx)
				}
				for _, kind := range []j.ReceiptKind{j.ReceiptStaged, j.ReceiptWritersIdle, j.ReceiptAck, j.ReceiptReleased} {
					step := op
					step.Action = kind
					if kind == j.ReceiptReleased {
						step.Release = ownerRelease(op.ActivationProof, "issuer")
					}
					_, err := ownerqual.Apply(t, api, ctx, step)
					require.NoError(t, err, kind)
				}
			}
			write := func(value string) error {
				_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device",
					Entity: "d-humid", Scope: "SHARED", AttrKey: "climate", ValueType: "STRING", Value: &value})
				return err
			}
			activate(ownerFixture(ctx, 17, 3, control.ModeEnforce))
			shard.generation = 2
			require.ErrorIs(t, write("held"), errControlDeferred, "ENFORCE still needs the signed placement")
			require.ErrorIs(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
				_, err := api.readAttributeActivation(tx, api.RDB.EvidencePlacementOf(ctx), false)
				return err
			}), errControlDeferred, "nor may a claim change settle without it")
			shard.generation = 1
			activate(ownerFixture(ctx, 18, 4, control.ModeShadow))
			require.NoError(t, write("returned"))
			shard.generation = 2
			require.NoError(t, write("moved"))
			// Only the placement is free. A replaced return still writes nothing.
			require.NoError(t, api.RDB.DB(ctx).Exec(`UPDATE "device-management".control_admission_policies SET revision = 3 WHERE tenant_id = ?`, tenant).Error)
			require.ErrorIs(t, write("replaced"), errControlDeferred)
		})
	}
}

// While a tenant enforces, its closed routes stay closed. After its return to SHADOW they open, and
// a configuration saved in between reaches the device without another save.
func TestClaimsV20DMReturnedTenantDeliversPostgres(t *testing.T) {
	api, ctx, tenant, _, publisher := routeExclusionPG(t)
	routes := func(verb string) ([]j.RouteState, error) {
		return api.controlRoutes(ctx, j.RouteControl{Verb: verb, Tenant: tenant, RequestID: "one",
			Actor: "operator", Reason: j.RouteRequestReason + "one: test"})
	}
	activate := func(op j.OwnerOperation) {
		t.Helper()
		for _, step := range []j.ReceiptKind{j.ReceiptStaged, j.ReceiptWritersIdle, ownerCommit, j.ReceiptReleased} {
			require.NoError(t, ownerStep(api, ctx, step, op), step)
		}
	}
	require.Eventually(t, func() bool { // asked again until every route has drained, as a request does
		got, err := routes(j.RouteClose)
		return err == nil && !slices.ContainsFunc(got, func(r j.RouteState) bool { return r.State != RouteClosed })
	}, 2*mqtt5RouteDrainWait, 100*time.Millisecond)
	activate(ownerFixture(ctx, 17, 3, control.ModeEnforce))
	device, err := api.deviceIdByToken(ctx, "d-arid")
	require.NoError(t, err)
	rev := &DeviceConfigurationRevision{DeviceId: device, Revision: 1, Document: "{}", Digest: ConfigurationDigest([]byte("{}"))}
	require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error { // with the marker of an admitted write
		return errors.Join(tx.Exec("SELECT set_config('devicechain.control_write', ?, true)",
			controlWriteMarker(control.PolicyStamp{Tenant: tenant, Epoch: 17, Revision: 3})).Error, tx.Create(rev).Error)
	}))
	api.publishMintedConfiguration(ctx, rev.DeviceId, rev)
	_, err = routes(j.RouteOpen)
	require.ErrorIs(t, err, ErrDeviceRouteFenced, "an enforcing tenant's routes stay closed")
	require.Empty(t, publisher.sent)

	activate(ownerFixture(ctx, 18, 4, control.ModeShadow))
	require.Empty(t, publisher.sent, "the return alone opens nothing")
	opened, err := routes(j.RouteOpen)
	require.NoError(t, err)
	require.Len(t, opened, len(requestedDeviceRoutes))
	for _, r := range opened {
		require.Equal(t, RouteOpen, r.State, r.Route)
	}
	for token := ""; token != "d-arid"; {
		select {
		case token = <-publisher.sent:
		case <-time.After(10 * time.Second):
			t.Fatal("the configuration saved while the tenant enforced was not delivered")
		}
	}
}
