// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package model

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Use the real device lock, shared operation fence and counter triggers.
func TestFleetPGSnapshotPlanConcurrentPosters(t *testing.T) {
	t.Run("rolling-upgrade-selection", func(t *testing.T) {
		checkRollingUpgradeSelection(t, newSnapshotPlannerPG(t, 6, true))
	})
	f := newSnapshotPlannerPG(t, 1, true)
	e := startPostingPatch(t, f, false, FleetConfigSetIntent{Key: "k", ValueType: "STRING", Value: sptr("new")})
	t.Cleanup(func() {
		require.NoError(t, f.db.Model(e.op).Update("dispatch", FleetDispatchAborted).Error)
	})
	replica := stalePostingReplica(t, e)
	first := startBlockedPoster(t, f, e)
	other, err := replica.PostFleetLine(f.ctx, e.op.ID, e.line.ID, e.lease)
	first.release()
	require.NoError(t, <-first.done)
	require.NoError(t, err)
	require.Equal(t, FleetPostBusy, other.Outcome)
	require.Equal(t, FleetPosted, first.result.Outcome)
	replay, err := replica.PostFleetLine(f.ctx, e.op.ID, e.line.ID, e.lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostLostRace, replay.Outcome)
	waves, total, err := fleetCheckedWaves(f.db, e.op, false)
	require.NoError(t, err)
	require.Len(t, waves, 1)
	require.EqualValues(t, 1, total.Posted)
	require.EqualValues(t, 1, waves[0].Posted)
	require.EqualValues(t, 1, countRevisions(t, e.api, e.ctx))
	require.JSONEq(t, `{"k":"new","z":7}`, readConfig(t, e.api, e.ctx).Desired.Document)
}

// The second replica of two probes its own range of the real two-arm query: the
// first attempt and the due retry of ordinals 4 and 5, never the first replica's
// due retry of ordinal 1.
func TestFleetPGSnapshotPlanRollingUpgrade(t *testing.T) {
	r := newRollingUpgrade(t, newSnapshotPlannerPG(t, 6, true))
	_, err := r.b.DriveFleetOperation(r.f.ctx, r.op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	f6sResult(t, "rolling-upgrade-range", []int32{4, 5}, r.posted())
}

// A publish that commits between the poster's declaration read and its
// configuration lock must not be overtaken: the attempt is retried against the
// new declaration rather than minting a newer revision under the older version.
func TestFleetPGSnapshotPlanPostRacesPublish(t *testing.T) {
	f := newSnapshotPlannerPG(t, 1, true)
	e := startPostingPatch(t, f, false, FleetConfigSetIntent{Key: "k", ValueType: "STRING", Value: sptr("new")})
	t.Cleanup(func() {
		require.NoError(t, f.db.Model(e.op).Update("dispatch", FleetDispatchAborted).Error)
	})
	// Undeclared under v1, so it reaches only a document built from v2.
	value := "on"
	_, err := f.api.SetEntityAttribute(f.ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: e.dev.Token,
		Scope: string(AttributeScopeShared), AttrKey: "x", ValueType: "STRING", Value: &value})
	require.NoError(t, err)
	_, v1, err := activeConfigurationDeclaration(f.db, e.dev.ID)
	require.NoError(t, err)

	poster := startBlockedPoster(t, f, e)
	_, err = f.api.SetDeviceProfileConfigurationDeclaration(f.ctx, "prof", []ConfigurationKey{
		{Key: "z", ValueType: "LONG"}, {Key: "k", ValueType: "STRING"}, {Key: "x", ValueType: "STRING"}})
	require.NoError(t, err)
	_, err = f.api.PublishDeviceProfile(f.ctx, "prof", nil, nil, "tester")
	require.NoError(t, err)
	_, v2, err := activeConfigurationDeclaration(f.db, e.dev.ID)
	require.NoError(t, err)
	require.NotEqual(t, *v1, *v2)
	synced, err := f.api.SyncDeviceConfiguration(f.ctx, e.dev.Token, 0)
	require.NoError(t, err)
	require.NotNil(t, synced)
	require.Equal(t, *v2, *synced.ProfileVersionId)
	poster.release()
	require.NoError(t, <-poster.done)
	require.Equal(t, FleetPosted, poster.result.Outcome)

	var revs []DeviceConfigurationRevision
	require.NoError(t, f.db.Where("device_id = ?", e.dev.ID).Order("revision").Find(&revs).Error)
	require.NotEmpty(t, revs)
	latest := revs[len(revs)-1]
	require.Greater(t, latest.Revision, synced.Revision)
	require.NotNil(t, latest.ProfileVersionId)
	require.Equal(t, *v2, *latest.ProfileVersionId, "a revision minted after the publish must carry the published version")
	require.JSONEq(t, `{"k":"new","x":"on","z":7}`, string(latest.Document))
}

// A publish on every attempt exhausts the retry budget. The line must then be left
// PLANNED with a retryable DECLARATION_MOVED and a persisted backoff, and nothing
// the attempts did may survive: no attribute, revision or control effect.
func TestFleetPGSnapshotPlanPostDeclarationKeepsMoving(t *testing.T) {
	f := newSnapshotPlannerPG(t, 1, true)
	e := startPostingPatch(t, f, false, FleetConfigSetIntent{Key: "k", ValueType: "STRING", Value: sptr("new")})
	t.Cleanup(func() {
		require.NoError(t, f.db.Model(e.op).Update("dispatch", FleetDispatchAborted).Error)
	})
	// Retry bookkeeping uses the real executable scope: the fixture's build is activated.
	revisions := countRevisions(t, e.api, e.ctx)
	declarations := [][]ConfigurationKey{
		{{Key: "z", ValueType: "LONG"}, {Key: "k", ValueType: "STRING"}, {Key: "x", ValueType: "STRING"}},
		{{Key: "z", ValueType: "LONG"}, {Key: "k", ValueType: "STRING"}},
	}
	// The hook runs after the attempt read its declaration and before the
	// configuration lock re-reads it, so every attempt sees the version move.
	moves := 0
	fleetEffectHook = func() {
		_, err := f.api.SetDeviceProfileConfigurationDeclaration(f.ctx, "prof", declarations[moves%2])
		require.NoError(t, err)
		_, err = f.api.PublishDeviceProfile(f.ctx, "prof", nil, nil, "tester")
		require.NoError(t, err)
		moves++
	}
	t.Cleanup(func() { fleetEffectHook = nil })

	// The backoff is stamped on the database's clock, so compare with that clock.
	before, err := fleetDBNow(f.db)
	require.NoError(t, err)
	result, err := f.api.PostFleetLine(f.ctx, e.op.ID, e.line.ID, e.lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostResult{Outcome: FleetPostRetry, Code: "DECLARATION_MOVED"}, result)
	require.Equal(t, attributeWriteAttempts, moves, "every attempt must reach the patch and be moved")

	line := e.reload(t)
	require.Equal(t, FleetPostingPlanned, line.Posting)
	require.Equal(t, "DECLARATION_MOVED", line.LastErrorCode)
	require.EqualValues(t, 1, line.Attempts)
	require.True(t, line.NextAttemptAt.Valid)
	require.False(t, line.NextAttemptAt.Time.Before(before.Add(time.Second)),
		"the first retry must back off at least a second, not retry at once")

	var generations int64
	require.NoError(t, f.db.Model(&AttributeGeneration{}).Count(&generations).Error)
	require.Zero(t, generations)
	var written int64
	require.NoError(t, f.db.Model(&EntityAttribute{}).Where("entity_id = ? AND attr_key IN ?", e.dev.ID, []string{"k", "z"}).
		Count(&written).Error)
	require.Zero(t, written)
	require.Equal(t, revisions, countRevisions(t, e.api, e.ctx))
	require.Empty(t, e.api.controlObserver().queue)
}

type blockedPoster struct {
	release func()
	done    chan error
	result  FleetPostResult
}

// startBlockedPoster posts the line in the background and holds it at its first
// effect until released. Release is idempotent and also runs at cleanup, which then
// joins the poster before the shared hook is restored, so a failed assertion never
// leaves the poster blocked; the wait also ends with the fixture's context.
func startBlockedPoster(t *testing.T, f snapshotPlannerFixture, e *postEnv) *blockedPoster {
	t.Helper()
	entered, gate, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	b := &blockedPoster{done: make(chan error, 1)}
	var released, first sync.Once
	b.release = func() { released.Do(func() { close(gate) }) }
	// Once only picks the first caller; the wait is outside it, so a second
	// caller (an exclusion regression) proceeds at once and the test reports it
	// instead of stalling behind the first.
	fleetEffectHook = func() {
		mine := false
		first.Do(func() { mine = true; close(entered) })
		if !mine {
			return
		}
		select {
		case <-gate:
		case <-f.ctx.Done():
		}
	}
	t.Cleanup(func() { fleetEffectHook = nil })
	t.Cleanup(func() { b.release(); <-finished })
	go func() {
		defer close(finished)
		var err error
		b.result, err = f.api.PostFleetLine(f.ctx, e.op.ID, e.line.ID, e.lease)
		b.done <- err
	}()
	select {
	case <-entered:
	case err := <-b.done:
		t.Fatalf("the poster did not reach the patch: %v, %v", b.result, err)
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	return b
}
