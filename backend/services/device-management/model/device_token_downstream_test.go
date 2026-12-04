// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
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

func (b *stagedQuarantineBroker) DownstreamCut(_ context.Context, stage int) (messaging.TokenReuseCut, error) {
	b.cuts = append(b.cuts, stage)
	return messaging.TokenReuseCut{"stage": {Group: stage, LastSeq: uint64(len(b.cuts))}}, nil
}

func (b *stagedQuarantineBroker) DownstreamDrained(_ context.Context, cut messaging.TokenReuseCut) (bool, error) {
	if b.replaced {
		b.replaced = false
		return false, messaging.ErrTokenReuseCutReplaced
	}
	return b.drainedStages[cut["stage"].Group], nil
}

func tombstoneCount(t *testing.T, f *provFixture) int64 {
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
	base, now := quarantineTestSetup(t, f, true)
	broker := &stagedQuarantineBroker{quarantineTestBroker: base, drainedStages: map[int]bool{0: true, 1: true}}
	f.api.TokenQuarantine = broker
	f.device("retired", "serial", "dt-a", "")
	quarantineTestDelete(t, f, "retired")
	request := &DeviceCreateRequest{Token: "retired", DeviceTypeToken: "dt-a"}

	// The MQTT store has not drained: a drained downstream proves nothing yet.
	*now = now.Add(time.Minute)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.EqualValues(t, 1, tombstoneCount(t, f))
	require.Empty(t, broker.cuts, "no cut is taken while the MQTT store is still draining")

	// Drained now, but the settle interval after the drain has not passed.
	base.drained = true
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	deadline := now.Add(base.window) // the bound runs from the drain
	require.EqualValues(t, 1, tombstoneCount(t, f))
	require.Empty(t, broker.cuts, "no cut before the settle interval")

	// Past it: stage 0 is cut and has not drained.
	broker.drainedStages = map[int]bool{}
	*now = now.Add(tokenDownstreamSettle + time.Second)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.EqualValues(t, 1, tombstoneCount(t, f))
	_, err := f.api.CreateDevice(f.ctx, request)
	var refusal *TokenQuarantinedError
	require.ErrorAs(t, err, &refusal)
	require.True(t, refusal.AvailableAt.Equal(deadline), "the retention bound is still the ceiling a refusal names")

	// Stage 0 drains; stage 1 is cut and has not; then its stream is replaced, which starts over.
	broker.drainedStages[0] = true
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.EqualValues(t, 1, tombstoneCount(t, f))
	require.Equal(t, []int{0, 1}, broker.cuts)
	broker.replaced = true
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Equal(t, []int{0, 1, 0, 1}, broker.cuts, "a replaced stream is cut again from the first stage")
	require.EqualValues(t, 1, tombstoneCount(t, f))

	// Every stage drained: the quarantine ends, well inside the retention bound.
	broker.drainedStages[1] = true
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Zero(t, tombstoneCount(t, f))
	require.True(t, now.Before(deadline))
	_, err = f.api.CreateDevice(f.ctx, request)
	require.NoError(t, err)
}

// countingQuarantineBroker counts every broker call, for the create paths that must make none.
type countingQuarantineBroker struct {
	*quarantineTestBroker
	calls int
}

func (b *countingQuarantineBroker) CaptureBarrier(ctx context.Context) (TokenDrainBarrier, error) {
	b.calls++
	return b.quarantineTestBroker.CaptureBarrier(ctx)
}

func (b *countingQuarantineBroker) BarrierDrained(ctx context.Context, tenant, token string, barrier TokenDrainBarrier) (bool, error) {
	b.calls++
	return b.quarantineTestBroker.BarrierDrained(ctx, tenant, token, barrier)
}

func (b *countingQuarantineBroker) DownstreamWindow(ctx context.Context, tenant string) (time.Duration, error) {
	b.calls++
	return b.quarantineTestBroker.DownstreamWindow(ctx, tenant)
}

// A registration holds its provisioning profile FOR UPDATE while it checks the token, so the
// check must not wait on the broker: the refusal is decided from the tombstone row and the
// replica's cached retention window, both while the MQTT store drains and after. The prune pass
// is the control: it is where the broker is asked, and the count sees it.
func TestARefusedRegistrationAsksTheBrokerNothing(t *testing.T) {
	f := newProvFixture(t)
	base, now := quarantineTestSetup(t, f, true)
	broker := &countingQuarantineBroker{quarantineTestBroker: base}
	f.api.TokenQuarantine = broker
	f.profile("pp-1", ProvisionAllowNew)
	const external = "serial-9"
	_, err := f.register("pp-1", external, material(806))
	require.NoError(t, err)
	quarantineTestDelete(t, f, ProvisionedDeviceToken(external))

	register := func() {
		t.Helper()
		before := broker.calls
		_, err := f.register("pp-1", external, material(806))
		var refusal *ProvisioningRefusal
		require.ErrorAs(t, err, &refusal)
		require.Equal(t, TokenQuarantinedCode, refusal.Code)
		require.Equal(t, before, broker.calls, "a refused registration called the broker under the profile lock")
	}
	register() // still draining the MQTT store

	before := broker.calls
	base.drained = true
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Greater(t, broker.calls, before, "control: the prune pass asks the broker")
	register() // drained, waiting on the retention window

	// Another replica, whose copy of the window is missing or stale: it still refuses, and still
	// without asking.
	f.api.tokenWindow.mu.Lock()
	f.api.tokenWindow.readAt = time.Time{}
	f.api.tokenWindow.mu.Unlock()
	register()
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))

	*now = now.Add(base.window)
	before = broker.calls
	_, err = f.register("pp-1", external, material(806))
	require.NoError(t, err, "the window has passed: the cached window decides without the broker")
	require.Equal(t, before, broker.calls)
}

// With no copy of the retention window the create path refuses rather than ask the broker.
func TestTheCreatePathRefusesWithoutAWindowRatherThanAskTheBroker(t *testing.T) {
	var cache tokenWindowCache
	broker := &countingQuarantineBroker{quarantineTestBroker: &quarantineTestBroker{window: time.Hour}}
	_, ok := cache.get(context.Background(), broker, "acme", false)
	require.False(t, ok)
	require.Zero(t, broker.calls)
	window, ok := cache.get(context.Background(), broker, "acme", true)
	require.True(t, ok)
	require.Equal(t, time.Hour, window)
	clock := time.Now()
	cache.now = func() time.Time { return clock }
	cache.readAt = clock
	_, ok = cache.get(context.Background(), broker, "acme", false)
	require.True(t, ok)
	clock = clock.Add(tokenWindowTTL)
	_, ok = cache.get(context.Background(), broker, "acme", false)
	require.False(t, ok, "a stale copy is not used")
	require.Equal(t, 1, broker.calls)
}
