// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Use the real device lock, shared operation fence and counter triggers.
func TestFleetPGSnapshotPlanConcurrentPosters(t *testing.T) {
	f := newSnapshotPlannerPG(t, 1, true)
	e := startPostingPatch(t, f, false, FleetConfigSetIntent{Key: "k", ValueType: "STRING", Value: sptr("new")})
	t.Cleanup(func() {
		require.NoError(t, f.db.Model(e.op).Update("dispatch", FleetDispatchAborted).Error)
	})
	entered, release := make(chan struct{}), make(chan struct{})
	fleetEffectHook = func() { close(entered); <-release }
	t.Cleanup(func() { fleetEffectHook = nil })
	done := make(chan error, 1)
	var winner FleetPostResult
	go func() {
		var err error
		winner, err = f.api.PostFleetLine(f.ctx, e.op.ID, e.line.ID, e.lease)
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("first poster did not reach the patch: %v, %v", winner, err)
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	other, err := f.api.PostFleetLine(f.ctx, e.op.ID, e.line.ID, e.lease)
	close(release)
	require.NoError(t, <-done)
	require.NoError(t, err)
	require.Equal(t, FleetPostBusy, other.Outcome)
	require.Equal(t, FleetPosted, winner.Outcome)
	require.Equal(t, FleetPostLostRace, e.post(t).Outcome)
	require.EqualValues(t, 1, countRevisions(t, e.api, e.ctx))
	require.JSONEq(t, `{"k":"new","z":7}`, readConfig(t, e.api, e.ctx).Desired.Document)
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

	entered, release := make(chan struct{}), make(chan struct{})
	var once bool
	fleetEffectHook = func() {
		if !once {
			once = true
			close(entered)
			<-release
		}
	}
	t.Cleanup(func() { fleetEffectHook = nil })
	done := make(chan error, 1)
	var posted FleetPostResult
	go func() {
		var err error
		posted, err = f.api.PostFleetLine(f.ctx, e.op.ID, e.line.ID, e.lease)
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("the poster did not reach the patch: %v, %v", posted, err)
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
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
	close(release)
	require.NoError(t, <-done)
	require.Equal(t, FleetPosted, posted.Outcome)

	var revs []DeviceConfigurationRevision
	require.NoError(t, f.db.Where("device_id = ?", e.dev.ID).Order("revision").Find(&revs).Error)
	require.NotEmpty(t, revs)
	latest := revs[len(revs)-1]
	require.Greater(t, latest.Revision, synced.Revision)
	require.NotNil(t, latest.ProfileVersionId)
	require.Equal(t, *v2, *latest.ProfileVersionId, "a revision minted after the publish must carry the published version")
	require.JSONEq(t, `{"k":"new","x":"on","z":7}`, string(latest.Document))
}
