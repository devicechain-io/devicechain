// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func tombstoneCount(t *testing.T, f *provFixture) int64 {
	t.Helper()
	var n int64
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&DeviceTokenTombstone{}).Count(&n).Error)
	return n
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
	var refusal *ProvisioningRefusal
	require.ErrorAs(t, err, &refusal, "registration cannot remove the tombstone")
	require.Equal(t, TokenQuarantinedCode, refusal.Code)
	require.Equal(t, before, broker.calls)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	_, err = f.register("pp-1", external, material(806))
	require.NoError(t, err)
}

type heldWindowBroker struct {
	*quarantineTestBroker
	entered chan struct{}
	release chan struct{}
}

func (b *heldWindowBroker) DownstreamWindow(ctx context.Context, tenant string) (time.Duration, error) {
	select {
	case b.entered <- struct{}{}:
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	select {
	case <-b.release:
		return b.quarantineTestBroker.DownstreamWindow(ctx, tenant)
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func TestRegistrationRefusesWhileWindowRefreshWaitsOnBroker(t *testing.T) {
	f := newProvFixture(t)
	base, _ := quarantineTestSetup(t, f, false)
	f.profile("pp-1", ProvisionAllowNew)
	const external = "serial-refresh"
	registered, err := f.register("pp-1", external, material(806))
	require.NoError(t, err)
	quarantineTestDelete(t, f, registered.DeviceToken)

	f.api.tokenWindow.readAt = time.Time{}
	broker := &heldWindowBroker{quarantineTestBroker: base, entered: make(chan struct{}, 2), release: make(chan struct{})}
	f.api.TokenQuarantine = broker
	refreshDone := make(chan error, 1)
	go func() {
		_, _, err := f.api.DeviceTokenQuarantine(f.ctx, registered.DeviceToken)
		refreshDone <- err
	}()
	defer func() {
		close(broker.release)
		require.NoError(t, <-refreshDone)
	}()
	select {
	case <-broker.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("status did not start refreshing retention")
	}

	done := make(chan error, 1)
	go func() {
		_, err := f.register("pp-1", external, material(806))
		done <- err
	}()
	select {
	case err := <-done:
		var refusal *ProvisioningRefusal
		require.ErrorAs(t, err, &refusal)
		require.Equal(t, TokenQuarantinedCode, refusal.Code)
	case <-time.After(2 * time.Second):
		t.Fatal("registration waited for the broker refresh")
	}
	statusDone := make(chan error, 1)
	go func() {
		_, _, err := f.api.DeviceTokenQuarantine(f.ctx, registered.DeviceToken)
		statusDone <- err
	}()
	select {
	case err := <-statusDone:
		require.NoError(t, err)
	case <-broker.entered:
		t.Fatal("a second refresh started while the first was in flight")
	case <-time.After(2 * time.Second):
		t.Fatal("a second status request waited for the first refresh")
	}
	_, err = f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: registered.DeviceToken, DeviceTypeToken: "dt-a"})
	var refusal *TokenQuarantinedError
	require.ErrorAs(t, err, &refusal)
	require.NotContains(t, refusal.Extensions(), "availableAt")
}

func TestPruneUsesLiveRetentionWhenMaxAgeWasRaised(t *testing.T) {
	f := newProvFixture(t)
	broker, now := quarantineTestSetup(t, f, false)
	f.device("retired", "serial", "dt-a", "")
	quarantineTestDelete(t, f, "retired")
	*now = now.Add(broker.window)
	broker.window *= 2

	// The old deadline has passed, but traffic may remain for the new retention window.
	_, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: "retired", DeviceTypeToken: "dt-a"})
	var refusal *TokenQuarantinedError
	require.ErrorAs(t, err, &refusal)
	require.EqualValues(t, 1, tombstoneCount(t, f))
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.EqualValues(t, 1, tombstoneCount(t, f))

	*now = now.Add(broker.window / 2)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Zero(t, tombstoneCount(t, f))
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
