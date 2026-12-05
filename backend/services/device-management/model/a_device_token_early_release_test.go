// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// stagedQuarantineBroker is the test broker with a downstream drain: two stages, each drained
// when the test says so, and every cut recorded.
type stagedQuarantineBroker struct {
	*quarantineTestBroker
	drainedStages map[int]bool
	replaced      bool
	cuts          []int
}

func (b *stagedQuarantineBroker) DownstreamStages() int { return 2 }

func (b *stagedQuarantineBroker) DownstreamCut(_ context.Context, stage int) (func(context.Context) (bool, error), error) {
	b.cuts = append(b.cuts, stage)
	return func(context.Context) (bool, error) {
		if b.replaced && stage == 1 {
			b.replaced = false
			return false, errors.New("stream replaced")
		}
		return b.drainedStages[stage], nil
	}, nil
}

func earlyReleaseTombstoneCount(t *testing.T, f *provFixture) int64 {
	t.Helper()
	var n int64
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&DeviceTokenTombstone{}).Count(&n).Error)
	return n
}

// The quarantine ends as soon as the streams below the MQTT store are proved drained, stage by
// stage, long before the retention bound; never while the MQTT store itself is still draining,
// never before the settle interval, and a stream replaced under a cut starts the proof again.
func TestADrainedBacklogEndsTheQuarantineBeforeTheRetentionBound(t *testing.T) {
	f := newProvFixture(t)
	f.api.tokenQuarantineFenceForTest = true
	base, now := quarantineTestSetup(t, f, true)
	broker := &stagedQuarantineBroker{quarantineTestBroker: base, drainedStages: map[int]bool{0: true, 1: true}}
	f.api.TokenQuarantine = broker
	f.device("retired", "serial", "dt-a", "")
	quarantineTestDelete(t, f, "retired")
	request := &DeviceCreateRequest{Token: "retired", DeviceTypeToken: "dt-a"}

	// The MQTT store has not drained: a drained downstream proves nothing yet.
	*now = now.Add(time.Minute)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.EqualValues(t, 1, earlyReleaseTombstoneCount(t, f))
	require.Empty(t, broker.cuts, "no cut is taken while the MQTT store is still draining")

	// Drained now, but the settle interval after the drain has not passed.
	base.drained = true
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	deadline := now.Add(base.window) // the bound runs from the drain
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.EqualValues(t, 1, earlyReleaseTombstoneCount(t, f))
	require.Empty(t, broker.cuts, "no cut before the settle interval")

	// Past it: stage 0 is cut and has not drained.
	broker.drainedStages = map[int]bool{}
	*now = now.Add(31 * time.Second)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.EqualValues(t, 1, earlyReleaseTombstoneCount(t, f))
	_, err := f.api.CreateDevice(f.ctx, request)
	var refusal *TokenQuarantinedError
	require.ErrorAs(t, err, &refusal)
	require.True(t, refusal.AvailableAt.Equal(deadline), "the retention bound is still the ceiling a refusal names")

	// Stage 0 drains; stage 1 is cut and has not; then its stream is replaced, which starts over.
	broker.drainedStages[0] = true
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.EqualValues(t, 1, earlyReleaseTombstoneCount(t, f))
	require.Equal(t, []int{0, 1}, broker.cuts)
	broker.replaced = true
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Equal(t, []int{0, 1, 0, 1}, broker.cuts, "a replaced stream is cut again from the first stage")
	require.EqualValues(t, 1, earlyReleaseTombstoneCount(t, f))

	// Every stage drained: the quarantine ends, well inside the retention bound.
	broker.drainedStages[1] = true
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Zero(t, earlyReleaseTombstoneCount(t, f))
	require.True(t, now.Before(deadline))
	_, err = f.api.CreateDevice(f.ctx, request)
	require.NoError(t, err)
}
func TestUnraisedTokenQuarantineRolloutFenceKeepsRetention(t *testing.T) {
	f := newProvFixture(t)
	base, now := quarantineTestSetup(t, f, false)
	broker := &stagedQuarantineBroker{quarantineTestBroker: base, drainedStages: map[int]bool{0: true, 1: true}}
	f.api.TokenQuarantine = broker
	f.device("retired", "serial", "dt-a", "")
	quarantineTestDelete(t, f, "retired")

	*now = now.Add(time.Minute)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Empty(t, broker.cuts)
	require.EqualValues(t, 1, earlyReleaseTombstoneCount(t, f))

	*now = now.Add(base.window)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Zero(t, earlyReleaseTombstoneCount(t, f))
	require.Empty(t, broker.cuts)
}
