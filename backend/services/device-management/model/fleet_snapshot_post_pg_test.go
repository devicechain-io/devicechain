// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Use the real device lock, shared operation fence and counter triggers.
func TestSnapshotPatchConcurrentPosters(t *testing.T) {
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
