// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	j "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type movingShard struct{ generation uint64 }

func (s *movingShard) ShardGroup(string) (int, error)             { return 0, nil }
func (s *movingShard) ShardPlacement(string) (int, uint64, error) { return 0, s.generation, nil }

// The owner serves an ENFORCE activation only with its routes, stages it only while it holds
// the very closures the manifest names, and answers every later step from the round it stored.
func TestClaimsV20DMRouteOperationPostgres(t *testing.T) {
	api, ctx, tenant, sys, _ := routeExclusionPG(t)
	forceClaimsWriter(t, tenant)
	ownerqual.RaiseWriterFloor(t, sys, j.DeviceManagement)
	shard := &movingShard{1}
	unused, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, api.RDB.EnableSharding(shard, map[int]*gorm.DB{1: unused}))
	settle := func(route string) {
		t.Helper()
		_, err := api.CloseDeviceRoute(ctx, route, "ops", "retire")
		require.NoError(t, err)
		require.Eventually(t, func() bool { _, err := api.SettleDeviceRoute(ctx, route); return err == nil },
			2*mqtt5RouteDrainWait, 100*time.Millisecond, route)
	}
	for _, route := range []string{RouteHTTPPull, RouteDesiredConfiguration, RouteMQTT5} {
		settle(route)
	}
	op := ownerFixture(ctx, 17, 3, control.ModeEnforce)
	op.PlacementEpoch = 1
	o := ownerqual.New(t, op.Boot)
	o.Table.Generation = 1
	api.PlacementMirror = o.Mirror
	parts := func() []j.RouteComponentEvidence {
		t.Helper()
		out := j.ReadinessEvidence{Tenant: tenant}
		require.NoError(t, deviceRouteEvidence(sys, &out, routeBinding{tenant: tenant, placement: api.RDB.EvidencePlacementOf(ctx), known: true}))
		return out.RouteComponents
	}
	step := func(r ownerqual.Round, kind j.ReceiptKind) error {
		op := op
		op.Action, op.ActivationProof = kind, r.Proof
		if kind == j.ReceiptReleased {
			op.Release = ownerRelease(r.Proof, "issuer")
		}
		return o.Route(t, api, ctx, r, op)
	}
	rounds := func() (rows []j.ActivationRound) {
		t.Helper()
		require.NoError(t, sys.Where("tenant_id = ?", tenant).Find(&rows).Error)
		return rows
	}
	own := parts()
	require.Len(t, own, 4)
	round := o.NewRound(t, j.DeviceManagement, op.ActivationProof, own, 1)

	t.Run("no legacy ENFORCE", func(t *testing.T) {
		legacy := op
		legacy.Action = j.ReceiptStaged
		require.ErrorIs(t, o.Plain(t, api, ctx, legacy), errControlDeferred)
	})
	t.Run("own parts must stand", func(t *testing.T) {
		require.Error(t, step(round, j.ReceiptWritersIdle), "nothing was staged")
		for i := range own {
			for name, change := range map[string]func(*j.RouteComponentEvidence){
				"digest":    func(c *j.RouteComponentEvidence) { c.Digest = slices.Repeat([]byte{9}, 32) },
				"admission": func(c *j.RouteComponentEvidence) { c.AdmissionGeneration++ },
			} {
				wrong := slices.Clone(own)
				change(&wrong[i])
				require.ErrorIs(t, step(o.NewRound(t, j.DeviceManagement, op.ActivationProof, wrong, 1), j.ReceiptStaged),
					errControlDeferred, "%s %s %s", own[i].Route, own[i].Part, name)
			}
		}
		// The route reopens and closes again between the scan and the stage.
		_, err := api.ReopenDeviceRoute(ctx, RouteDesiredConfiguration, "ops", "restore")
		require.NoError(t, err)
		require.ErrorIs(t, step(round, j.ReceiptStaged), errControlDeferred, "open again")
		settle(RouteDesiredConfiguration)
		require.ErrorIs(t, step(round, j.ReceiptStaged), errControlDeferred, "a later closure is not the scanned one")
		require.Zero(t, stageCount(t, api, tenant))
		require.Empty(t, rounds())
	})
	own = parts()
	round = o.NewRound(t, j.DeviceManagement, op.ActivationProof, own, 1)
	for range 2 {
		require.NoError(t, step(round, j.ReceiptStaged))
	}
	require.EqualValues(t, []j.ActivationRound{{TenantId: tenant, Incarnation: op.Incarnation, Epoch: op.Epoch, ProofRound: 1,
		RequestID: op.RequestID, CensusHash: round.Proof.CensusHash, Manifest: round.Routes.Manifest}}, rounds())

	// A peer's evidence changed: only a later round may replace the stored one.
	changed := o.NewRound(t, j.DeviceManagement, op.ActivationProof, own, 2)
	require.Error(t, step(changed, j.ReceiptStaged))
	require.Error(t, step(changed, j.ReceiptWritersIdle))
	next := op.ActivationProof
	next.ProofRound++
	second := o.NewRound(t, j.DeviceManagement, next, own, 2)
	require.Error(t, step(second, j.ReceiptWritersIdle), "not staged in this round")
	require.NoError(t, step(second, j.ReceiptStaged))
	require.Error(t, step(round, j.ReceiptStaged), "a delayed request of the round before")

	// The placement table advances. The closures stay bound to the generation the tenant pinned.
	shard.generation, o.Table.Generation = 2, 2
	bound := op
	bound.ActivationProof = second.Proof
	api.ControlJournal = j.New(nil, api.RDB, j.StageAttributeObservation, nil)
	moved := o.Bind(t, ctx, &bound)
	// Only OTA is missing: this fixture proves no update history.
	require.EqualError(t, api.CheckRelease(moved), j.ErrOwnerProof.Error()+": not excluded: OTA", "a release outlives another tenant's move")
	full, err := api.ControlReadiness(moved, tenant)
	require.NoError(t, err)
	require.Equal(t, own, full.RouteComponents)
	// STAGED pins the other two routes, which refuses them earlier.
	_, err = api.CloseDeviceRoute(ctx, RouteDesiredConfiguration, "ops", "again")
	require.ErrorIs(t, err, ErrDeviceRouteFenced, "a staged activation relies on the record")
	owner := sys.Begin()
	defer owner.Rollback()
	require.NoError(t, owner.Exec("SELECT pg_advisory_xact_lock(hashtextextended('dm:control:' || ?, 0))", tenant).Error)
	_, err = api.CloseDeviceRoute(ctx, RouteDesiredConfiguration, "ops", "again")
	require.True(t, rdb.IsLockNotAvailable(err), "a close waits for the activation's own transaction: %v", err)
	require.NoError(t, owner.Rollback().Error)
	require.NoError(t, step(second, j.ReceiptWritersIdle))

	// An unfinished publish takes PUBLISHERS_CLEAR away, and with it the next step.
	require.NoError(t, sys.Exec(`ALTER TABLE `+desiredObligationTable+` DISABLE TRIGGER dc_refuse_pending_desired_delete`).Error)
	t.Cleanup(func() {
		sys.Exec(`ALTER TABLE ` + desiredObligationTable + ` ENABLE TRIGGER dc_refuse_pending_desired_delete`)
	})
	require.NoError(t, sys.Exec(`INSERT INTO `+desiredObligationTable+`
 (tenant_id, route, attempt_id, boot_id, placement_group, placement_epoch, erasure_epoch, device_token, revision, digest)
 VALUES (?, ?, 'late', 'old-pod', 0, 0, 0, 'unit', 1, ?)`, tenant, RouteDesiredConfiguration, "sha256:"+strings.Repeat("a", 64)).Error)
	require.ErrorIs(t, step(second, j.ReceiptAck), errControlDeferred, "a publish is unfinished")
	// After COMMIT that would strand the tenant. Under this owner's delivery hold, and only then,
	// a recovery step finishes the activation without the part.
	recovery := second
	recovery.Recovery = true
	require.ErrorIs(t, step(recovery, j.ReceiptAck), errControlDeferred, "no hold, no recovery")
	now := time.Now().UTC().Truncate(time.Microsecond)
	raw, err := j.DeliveryOperation{Held: second.Proof.ActivationBinding, Boot: o.Boot, Deadline: now.Add(10 * time.Second),
		Continuity: o.Statement(t, second.Proof, &second.Pin.Floors, now.Add(20*time.Second))}.Encode()
	require.NoError(t, err)
	_, err = api.AnswerDelivery(ctx, o.OwnerProcess, o.Sign(t, j.PurposeActivationBinding, raw))
	require.NoError(t, err)
	require.ErrorIs(t, step(second, j.ReceiptAck), errControlDeferred, "an ordinary step still needs the part")
	require.Error(t, step(recovery, j.ReceiptStaged), "recovery stages nothing")
	require.NoError(t, step(recovery, j.ReceiptAck))
	require.NoError(t, sys.Exec(`DELETE FROM `+desiredObligationTable+` WHERE tenant_id = ?`, tenant).Error)
	for _, kind := range []j.ReceiptKind{j.ReceiptAck, j.ReceiptAck, j.ReceiptReleased, j.ReceiptReleased} {
		require.NoError(t, step(second, kind), kind)
	}
	require.NoError(t, step(recovery, j.ReceiptReleased), "the hold outlives the release")
	next.ProofRound++
	third := o.NewRound(t, j.DeviceManagement, next, own, 3)
	require.Error(t, step(third, j.ReceiptStaged), "a committed epoch takes no new round")
	require.EqualValues(t, 2, rounds()[0].ProofRound)
}

// A single database records its closures at generation 0, whatever the placement table says.
func TestClaimsV20DMRouteOperationOnOneDatabasePostgres(t *testing.T) {
	api, ctx, tenant, sys, _ := routeExclusionPG(t)
	forceClaimsWriter(t, tenant)
	ownerqual.RaiseWriterFloor(t, sys, j.DeviceManagement)
	for _, route := range []string{RouteHTTPPull, RouteDesiredConfiguration, RouteMQTT5} {
		_, err := api.CloseDeviceRoute(ctx, route, "ops", "retire")
		require.NoError(t, err)
		require.Eventually(t, func() bool { _, err := api.SettleDeviceRoute(ctx, route); return err == nil },
			2*mqtt5RouteDrainWait, 100*time.Millisecond, route)
	}
	op := ownerFixture(ctx, 17, 3, control.ModeEnforce)
	op.PlacementEpoch, op.Action = 1, j.ReceiptStaged
	o := ownerqual.New(t, op.Boot)
	o.Table.Generation = 1
	api.PlacementMirror = o.Mirror
	own := j.ReadinessEvidence{Tenant: tenant}
	require.NoError(t, deviceRouteEvidence(sys, &own, routeBinding{tenant: tenant, placement: api.RDB.EvidencePlacementOf(ctx), known: true}))
	round := o.NewRound(t, j.DeviceManagement, op.ActivationProof, own.RouteComponents, 1)
	require.NoError(t, o.Route(t, api, ctx, round, op))
}

// ABORT has no routes. It compares no closure, and reaches an owner that never staged the round it cancels.
func TestClaimsV20DMRouteAbortPostgres(t *testing.T) {
	api, ctx, tenant, sys, _ := routeExclusionPG(t)
	forceClaimsWriter(t, tenant)
	op := ownerFixture(ctx, 17, 3, control.ModeEnforce)
	o := ownerqual.New(t, op.Boot)
	api.PlacementMirror = o.Mirror
	var own []j.RouteComponentEvidence
	for _, need := range j.RouteRequirements() {
		if need.Owner == j.DeviceManagement {
			own = append(own, j.RouteComponentEvidence{Route: need.Route, Part: need.Part, Generation: 1, Digest: slices.Repeat([]byte{4}, 32), AdmissionGeneration: 1})
		}
	}
	round := o.NewRound(t, j.DeviceManagement, op.ActivationProof, own, 1)
	op.Action = j.ReceiptStaged
	require.ErrorIs(t, o.Route(t, api, ctx, round, op), errControlDeferred, "no closure stands")
	op.ActivationProof, op.Deadline = round.Proof, time.Now().UTC().Truncate(time.Microsecond)
	abort := abortRequest(t, op, "lost a route")
	for range 2 {
		require.NoError(t, o.Plain(t, api, ctx, abort))
	}
	var n int64
	require.NoError(t, sys.Model(&j.ActivationAbort{}).Where("tenant_id = ?", tenant).Count(&n).Error)
	require.EqualValues(t, 1, n)
}
