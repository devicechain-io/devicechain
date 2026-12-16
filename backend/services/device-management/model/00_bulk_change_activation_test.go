// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/stretchr/testify/require"
)

// Exercise real registration, heartbeat, inventory, raise and reader. Only
// PostgreSQL implements Inspect, so feed its database-time snapshot below.
func activateSnapshotFixture(t *testing.T, api *Api) (rolloutfence.Inspection, rolloutfence.Process) {
	t.Helper()
	ctx := t.Context()
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.Exec(`CREATE TABLE rollout_protocol_floors (
instance TEXT, area TEXT, level INTEGER, PRIMARY KEY(instance,area))`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE rollout_protocol_advertisements (
instance TEXT, area TEXT, pod_uid TEXT, pod_name TEXT, incarnation TEXT, image_digest TEXT,
level INTEGER, last_seen INTEGER, PRIMARY KEY(instance,area,pod_uid,incarnation))`).Error)
	p := rolloutfence.Process{Area: snapshotWriter, PodUID: "uid", PodName: "writer", Incarnation: "container",
		ImageDigest: "sha256:" + strings.Repeat("a", 64), State: rolloutfence.Running}
	observe := func(_ context.Context, _ string, areas []string, _ []rolloutfence.Evidence) ([]rolloutfence.Process, error) {
		require.Equal(t, []string{"device-management"}, areas)
		pod := p
		pod.Area = "device-management"
		return []rolloutfence.Process{pod}, nil
	}
	a, err := newFleetSnapshotActivation(db, "instance", time.Minute, observe)
	require.NoError(t, err)
	api.fleetSnapshots = a
	verify := func(context.Context, string) (rolloutfence.Identity, error) {
		return rolloutfence.Identity{Instance: "instance", Process: p}, nil
	}
	registrar, err := rolloutfence.NewRegistrar(a.ledger, verify, verify, rolloutfence.Manifest{snapshotWriter: {p.ImageDigest: 1}})
	require.NoError(t, err)
	require.ErrorIs(t, a.raise(ctx), rolloutfence.ErrBlocked)
	require.NoError(t, registrar.Register(ctx, "startup"))
	require.NoError(t, registrar.Heartbeat(ctx, "projected"))
	require.NoError(t, a.reader.Refresh(ctx))
	require.NoError(t, a.raise(ctx))
	in := rolloutfence.Inspection{Status: rolloutfence.Status{Floors: snapshotRequirements()}, AsOfMillis: 100000,
		Evidence: []rolloutfence.Evidence{{Area: p.Area, PodUID: p.PodUID, PodName: p.PodName, Incarnation: p.Incarnation,
			ImageDigest: p.ImageDigest, Level: 1, LastSeenMillis: 99000}}}
	a.publish(time.Now(), in, []rolloutfence.Process{p})
	require.False(t, api.snapshotActivated(), "reader has not observed the commit")
	require.NoError(t, a.reader.Refresh(ctx))
	require.True(t, api.snapshotActivated())
	return in, p
}

func TestSnapshotWriterConvergence(t *testing.T) {
	api := new(Api)
	require.False(t, api.SnapshotCapabilities().StartActivated)
	in, p := activateSnapshotFixture(t, api)
	a := api.fleetSnapshots
	for _, test := range []string{"empty", "missing", "old", "mixed", "changed", "restart", "stale", "future", "expired", "pending", "floor", "unobserved"} {
		t.Run(test, func(t *testing.T) {
			a.publish(time.Now(), in, []rolloutfence.Process{p})
			c := api.SnapshotCapabilities()
			require.True(t, c.CanStart(FleetKindConfigSet))
			require.EqualValues(t, 100000, c.MaxTargets)
			bad := in
			bad.Evidence = append([]rolloutfence.Evidence(nil), in.Evidence...)
			ad := &bad.Evidence[0]
			writers := []rolloutfence.Process{p}
			start := time.Now()
			switch test {
			case "empty":
				writers, bad.Evidence = nil, nil
			case "missing":
				bad.Evidence = nil
			case "old":
				ad.Level = 0
			case "mixed":
				old := p
				old.PodUID = "v116"
				writers = append(writers, old)
			case "changed":
				ad.ImageDigest = "sha256:" + strings.Repeat("b", 64)
			case "restart":
				writers[0].Incarnation = "replacement"
			case "stale":
				ad.LastSeenMillis -= 60000
			case "future":
				ad.LastSeenMillis = in.AsOfMillis + 1
			case "expired":
				start = start.Add(-59 * time.Second)
			case "pending":
				bad.Pending = map[string]rolloutfence.PendingRaise{snapshotWriter: {Epoch: 2}}
			case "floor":
				bad.Floors = map[string]int64{"device-management": 2}
			case "unobserved":
				extra := *ad
				extra.PodUID = "gone"
				bad.Evidence = append(bad.Evidence, extra)
			}
			a.publish(start, bad, writers)
			require.False(t, api.SnapshotCapabilities().StartActivated)
		})
	}
}

func TestSnapshotInterruptedUpgrade(t *testing.T) {
	armed(t)
	f := newSnapshotCopyFixture(t, 3)
	api := f.api
	create := func() (*FleetOperation, error) {
		return api.CreateFleetSnapshotOperation(f.ctx, &f.snap.Token, f.req, nil, nil, "creator")
	}
	_, err := create()
	require.ErrorIs(t, err, errSnapshotInactive)
	require.Nil(t, f.op())
	in, p := activateSnapshotFixture(t, api)
	a := api.fleetSnapshots
	restore := func() { a.publish(time.Now(), in, []rolloutfence.Process{p}) }
	interrupt := func() { a.publish(time.Now(), in, nil) }

	_, err = api.planSnapshot(f.ctx, api.snapshotActivated, f.snap.ID, f.req, "creator", nil, fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	legacy := f.op()
	require.False(t, api.fleetCanControl(legacy, fleetEventStart))
	require.False(t, api.fleetCanControl(legacy, fleetEventResume))
	require.False(t, api.fleetCanControl(legacy, fleetEventAbort))
	// Losing evidence while waiting for admission cannot leave a reservation.
	f.req.Token = "v2"
	interrupt()
	_, err = api.planSnapshot(f.ctx, api.snapshotActivated, f.snap.ID, f.req, "creator", nil, fleetSnapshotPlanHooks{})
	require.ErrorIs(t, err, errSnapshotInactive)
	require.Nil(t, f.op())
	restore()
	op, err := create()
	require.NoError(t, err)
	require.EqualValues(t, 2, op.ContractVersion)
	installWaveRecount(t, f)
	var due int64
	require.NoError(t, fleetExpiryCandidates(f.db.Model(&FleetOperation{}), time.Now().Add(48*time.Hour)).Count(&due).Error)
	require.Zero(t, due)
	require.False(t, api.fleetCanControl(op, fleetEventExpire))
	require.NoError(t, fleetRetentionProtocol(f.db.Model(&FleetOperation{})).Count(&due).Error)
	require.Zero(t, due)
	_, err = api.StartFleetOperation(f.ctx, op.Token, "forged", alice)
	requireFleetCode(t, err, FleetCodeContractDigestMismatch)
	interrupt()
	_, err = api.StartFleetOperation(f.ctx, op.Token, op.ContractDigest, alice)
	require.Error(t, err)
	require.Equal(t, FleetDispatchReady, f.op().Dispatch)
	restore()
	op, err = api.StartFleetOperation(f.ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	require.True(t, api.fleetCanPost(op))
	line := f.lines(op)[0]
	lease := FleetLease{Epoch: op.ExecutionEpoch, Grantee: op.Grantee, Deadline: time.Now().Add(time.Minute)}
	interrupt()
	post, err := api.PostFleetLine(f.ctx, op.ID, line.ID, lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostFenceRefused, post.Outcome)
	refusal, err := api.recordFleetRefusal(f.ctx, op.TenantId, op.ID, line.ID, lease, fleetDecision{posting: "REFUSED"})
	require.NoError(t, err)
	require.Equal(t, FleetPostFenceRefused, refusal.Outcome)
	require.Equal(t, FleetPostingPlanned, f.lines(op)[0].Posting)
	_, err = api.PauseFleetOperation(f.ctx, op.Token, alice.Name)
	require.NoError(t, err)
	_, err = api.ResumeFleetOperation(f.ctx, op.Token, op.ContractDigest, nil, alice)
	require.Error(t, err)
	require.Equal(t, FleetDispatchPaused, f.op().Dispatch)
	restore()
	_, err = api.ResumeFleetOperation(f.ctx, op.Token, op.ContractDigest, nil, alice)
	require.NoError(t, err)
	interrupt()
	_, err = api.AbortFleetOperation(f.ctx, op.Token, alice.Name)
	require.NoError(t, err)
	require.NoError(t, api.RetainFleetOperations(f.ctx, time.Now()))
	require.True(t, f.op().LinesPurgedAt.Valid)
	require.NotEmpty(t, f.lines(legacy))
}
