// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Use the real device lock, shared operation fence and counter triggers.
func TestFleetPGSnapshotPlanConcurrentPosters(t *testing.T) {
	t.Run("rolling-upgrade-selection", func(t *testing.T) {
		checkRollingUpgradeSelection(t, newSnapshotPlannerPG(t, 8, true))
	})
	f := newSnapshotPlannerPG(t, 1, true)
	e := startPostingPatch(t, f, false, FleetConfigSetIntent{Key: "k", ValueType: "STRING", Value: sptr("new")})
	t.Cleanup(func() {
		require.NoError(t, f.db.Model(e.op).Update("dispatch", FleetDispatchAborted).Error)
	})
	replica := stalePostingReplica(t, e)
	// The competing call only needs the device key held. Hold it in a fixture
	// transaction so the successful poster spends no time waiting for the replica.
	require.NoError(t, f.api.runDeviceAttributeTx(f.ctx, "fleet", func(tx *gorm.DB) error {
		require.NoError(t, lockDeviceAttributes(tx.Statement.Context, tx, e.dev.ID))
		other, err := replica.PostFleetLine(f.ctx, e.op.ID, e.line.ID, e.lease)
		require.NoError(t, err)
		require.Equal(t, FleetPostBusy, other.Outcome)
		return nil
	}))

	// Verify the real poster still owns the same key when applying the effect.
	// A separate session's nonblocking probe must fail even before the attribute
	// writer reacquires the key.
	probed := false
	require.NoError(t, f.db.Connection(func(observer *gorm.DB) error {
		fleetEffectHook = func() {
			var got bool
			require.NoError(t, observer.Raw(`SELECT "device-management".dc_entity_attr_try_lock('device', ?)`, e.dev.ID).Scan(&got).Error)
			require.False(t, got, "the poster must own the device key at the effect boundary")
			probed = true
		}
		defer func() { fleetEffectHook = nil }()
		first, err := f.api.PostFleetLine(f.ctx, e.op.ID, e.line.ID, e.lease)
		require.NoError(t, err)
		require.True(t, probed)
		require.Equal(t, FleetPosted, first.Outcome)
		return nil
	}))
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
// due retry of ordinal 5 and the first attempt of 6, never the first replica's
// due retry of ordinal 1.
func TestFleetPGSnapshotPlanRollingUpgrade(t *testing.T) {
	r := newRollingUpgrade(t, newSnapshotPlannerPG(t, 8, true))
	_, err := r.b.DriveFleetOperation(r.f.ctx, r.op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	f6sResult(t, "rolling-upgrade-range", []int32{5, 6}, r.posted())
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

	_, err = f.api.SetDeviceProfileConfigurationDeclaration(f.ctx, "prof", []ConfigurationKey{
		{Key: "z", ValueType: "LONG"}, {Key: "k", ValueType: "STRING"}, {Key: "x", ValueType: "STRING"}})
	require.NoError(t, err)

	// Publish through the pool at the effect boundary: the poster has already read v1 by
	// then, and the publish commits before it takes the configuration lock. A sync cannot
	// run there: where claims are enforced it waits for the device lock, which the poster holds.
	var v2 *uint
	committed := false
	fleetEffectHook = func() {
		if committed {
			return
		}
		committed = true
		// A short deadline turns a lock mistake into a failure rather than a hang.
		ctx, cancel := context.WithTimeout(f.ctx, 20*time.Second)
		defer cancel()
		_, err := f.api.PublishDeviceProfile(ctx, "prof", nil, nil, "tester")
		require.NoError(t, err)
		_, v2, err = activeConfigurationDeclaration(f.db, e.dev.ID)
		require.NoError(t, err)
		require.NotEqual(t, *v1, *v2)
	}
	defer func() { fleetEffectHook = nil }()
	posted, err := f.api.PostFleetLine(f.ctx, e.op.ID, e.line.ID, e.lease)
	require.NoError(t, err)
	require.True(t, committed)
	require.Equal(t, FleetPosted, posted.Outcome)

	var revs []DeviceConfigurationRevision
	require.NoError(t, f.db.Where("device_id = ?", e.dev.ID).Order("revision").Find(&revs).Error)
	require.NotEmpty(t, revs)
	latest := revs[len(revs)-1]
	require.NotNil(t, latest.ProfileVersionId)
	require.Equal(t, *v2, *latest.ProfileVersionId, "a revision minted after the publish must carry the published version")
	require.JSONEq(t, `{"k":"new","x":"on","z":7}`, string(latest.Document))

	synced, err := f.api.SyncDeviceConfiguration(f.ctx, e.dev.Token, 0)
	require.NoError(t, err)
	require.NotNil(t, synced)
	require.Equal(t, latest.Revision, synced.Revision, "a sync after the post finds the document current")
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
	profile, err := f.api.deviceProfileByToken(f.ctx, "prof")
	require.NoError(t, err)
	require.True(t, profile.ActiveVersion.Valid)
	versions := make([]int32, attributeWriteAttempts)
	for i := range versions {
		_, err := f.api.SetDeviceProfileConfigurationDeclaration(f.ctx, "prof", declarations[i%2])
		require.NoError(t, err)
		version, err := f.api.PublishDeviceProfile(f.ctx, "prof", nil, nil, "tester")
		require.NoError(t, err)
		versions[i] = version.Version
	}
	// The backoff is stamped on the database's clock, so compare with that clock.
	before, err := fleetDBNow(f.db)
	require.NoError(t, err)
	require.NoError(t, f.db.Connection(func(publisher *gorm.DB) error {
		// These frozen versions carry no scoped rules. Only the active pointer
		// needs to move while the poster's transaction is open.
		activate := func(version int32) {
			t.Helper()
			changed := publisher.Model(&DeviceProfile{}).Where("id = ?", profile.ID).UpdateColumn("active_version", version)
			require.NoError(t, changed.Error)
			require.EqualValues(t, 1, changed.RowsAffected)
		}
		activate(profile.ActiveVersion.Int32)
		moves := 0
		fleetEffectHook = func() {
			require.Less(t, moves, len(versions))
			activate(versions[moves])
			moves++
		}
		defer func() { fleetEffectHook = nil }()
		result, err := f.api.PostFleetLine(f.ctx, e.op.ID, e.line.ID, e.lease)
		require.NoError(t, err)
		require.Equal(t, FleetPostResult{Outcome: FleetPostRetry, Code: "DECLARATION_MOVED"}, result)
		require.Equal(t, attributeWriteAttempts, moves, "every attempt must reach the patch and be moved")
		return nil
	}))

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
