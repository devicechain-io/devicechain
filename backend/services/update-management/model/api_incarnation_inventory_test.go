// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/stretchr/testify/require"
)

// A deleted device's inventory report, queued before its token was reused, reaches the consumer
// after the replacement holds the token and has its own assignment waiting in UNKNOWN. It must
// neither record what the replacement runs nor mark the replacement's assignment UPDATED. The
// control is the identical report appended after the replacement's claim opened, which does both.
func TestAPredecessorsQueuedInventoryCannotUpdateTheReplacement(t *testing.T) {
	e := newUpdateEnv(t)
	e.api.tokenQuarantineFenceForTest = true
	e.devices.incarnations = map[string]uint64{"acme/dev-2": 2}
	opened := e.clock.Add(-time.Minute)
	e.devices.openings = map[string]*time.Time{"acme/dev-2": &opened}

	e.availableArtifact(t, "acme", "fw-2", "2.0.0", []byte("firmware two"))
	v, err := e.api.AssignArtifact(tenantCtx("acme"), "dev-2", "fw-2")
	require.NoError(t, err)
	e.mustApply(t, "acme", "dev-2", progress(v, 1, ota.StageInstalling, "b"), ota.VerdictApplied)
	e.advance(40 * time.Minute)
	_, err = e.api.SweepDeadlines(context.Background(), 100)
	require.NoError(t, err)
	require.Equal(t, ota.StateUnknown, e.state(t, "acme", v))

	queued := WithObservedAt(tenantCtx("acme"), opened.Add(-time.Second))
	got, err := e.api.ApplyReport(queued, "dev-2", inventoryOf("firmware", "2.0.0", ""))
	require.NoError(t, err)
	require.Equal(t, VerdictStaleIncarnation, got)
	require.Equal(t, ota.StateUnknown, e.state(t, "acme", v), "the predecessor's report must not reconcile the replacement")
	require.Empty(t, installed(t, e, "acme", "dev-2"), "nor record what the replacement runs")

	got, err = e.api.ApplyReport(WithObservedAt(tenantCtx("acme"), opened), "dev-2", inventoryOf("firmware", "2.0.0", ""))
	require.NoError(t, err)
	require.Equal(t, VerdictStaleIncarnation, got, "only messages strictly after the opening belong to the replacement")

	own := WithObservedAt(tenantCtx("acme"), opened.Add(time.Second))
	got, err = e.api.ApplyReport(own, "dev-2", inventoryOf("firmware", "2.0.0", ""))
	require.NoError(t, err)
	require.Equal(t, ota.VerdictApplied, got)
	require.Equal(t, ota.StateUpdated, e.state(t, "acme", v))
	require.Equal(t, "2.0.0", installed(t, e, "acme", "dev-2")["firmware"].Version)
}

func TestInventoryRejectsAnInterveningClaimAfterTokenReturnsToTheSameRow(t *testing.T) {
	e := newUpdateEnv(t)
	e.api.tokenQuarantineFenceForTest = true
	ctx := tenantCtx("acme")
	const key = "acme/dev-1"
	e.devices.incarnations = map[string]uint64{key: 17}
	e.devices.openings = map[string]*time.Time{}

	got, err := e.api.ApplyReport(WithObservedAt(ctx, e.clock), "dev-1", inventoryOf("firmware", "1.0.0", ""))
	require.NoError(t, err)
	require.Equal(t, VerdictUnknownAssignment, got)
	require.Equal(t, "1.0.0", installed(t, e, "acme", "dev-1")["firmware"].Version)

	// X changes its token, Y claims the old token and sends an inventory report, and Y
	// is deleted. X takes its original token back with a new opening and the same row ID.
	e.devices.incarnations[key] = 23
	claimedByY := e.clock.Add(time.Minute)
	e.devices.openings[key] = &claimedByY
	queuedByY := claimedByY.Add(time.Second)
	e.devices.incarnations[key] = 17
	reclaimedByX := queuedByY.Add(time.Minute)
	e.devices.openings[key] = &reclaimedByX

	got, err = e.api.ApplyReport(WithObservedAt(ctx, queuedByY), "dev-1", inventoryOf("firmware", "2.0.0", ""))
	require.NoError(t, err)
	require.Equal(t, VerdictStaleIncarnation, got)
	require.Equal(t, "1.0.0", installed(t, e, "acme", "dev-1")["firmware"].Version)

	got, err = e.api.ApplyReport(WithObservedAt(ctx, reclaimedByX.Add(time.Second)), "dev-1", inventoryOf("firmware", "3.0.0", ""))
	require.NoError(t, err)
	require.Equal(t, VerdictUnknownAssignment, got)
	require.Equal(t, "3.0.0", installed(t, e, "acme", "dev-1")["firmware"].Version)
}

// The gate fails closed: with no way to read the opening, an inventory report is refused (and so
// retried), and an answer about a device row other than the one the facts describe is not used.
func TestAnInventoryWithoutItsIncarnationIsRefused(t *testing.T) {
	e := newUpdateEnv(t)
	e.api.tokenQuarantineFenceForTest = true
	e.api.Devices = deviceLookupOnly{e.devices}
	_, err := e.api.ApplyReport(WithObservedAt(tenantCtx("acme"), e.clock), "dev-1", inventoryOf("firmware", "1.0.0", ""))
	require.ErrorIs(t, err, ErrInventoryIncarnationUnavailable)
	require.Empty(t, installed(t, e, "acme", "dev-1"))

	e = newUpdateEnv(t)
	e.api.tokenQuarantineFenceForTest = true
	e.api.Devices = movedDevice{e.devices}
	_, err = e.api.ApplyReport(WithObservedAt(tenantCtx("acme"), e.clock), "dev-1", inventoryOf("firmware", "1.0.0", ""))
	require.ErrorIs(t, err, ErrInventoryIncarnationUnavailable)
	require.ErrorContains(t, err, "changed")
	require.Empty(t, installed(t, e, "acme", "dev-1"))
}

type deviceLookupOnly struct{ d *fakeDevices }

func (l deviceLookupOnly) DeviceOf(ctx context.Context, tenant, device string) (DeviceFacts, bool, error) {
	return l.d.DeviceOf(ctx, tenant, device)
}

// movedDevice answers the opening of a different device row than DeviceOf describes.
type movedDevice struct{ *fakeDevices }

func (m movedDevice) TokenIncarnationOpened(context.Context, string, string) (uint64, *time.Time, bool, error) {
	return 99, nil, true, nil
}

func TestFencedInventoryRequiresBrokerAppendTime(t *testing.T) {
	e := newUpdateEnv(t)
	e.api.tokenQuarantineFenceForTest = true
	_, err := e.api.ApplyReport(tenantCtx("acme"), "dev-1", inventoryOf("firmware", "1.0.0", ""))
	require.ErrorIs(t, err, ErrInventoryIncarnationUnavailable)
	require.Empty(t, installed(t, e, "acme", "dev-1"))
}

func TestUnraisedTokenQuarantineRolloutFenceKeepsLegacyInventory(t *testing.T) {
	e := newUpdateEnv(t)
	opened := e.clock.Add(time.Second)
	e.devices.openings = map[string]*time.Time{"acme/dev-1": &opened}
	_, err := e.api.ApplyReport(WithObservedAt(tenantCtx("acme"), e.clock), "dev-1", inventoryOf("firmware", "1.0.0", ""))
	require.NoError(t, err)
	require.Zero(t, e.devices.incarnationLookups)
	require.Equal(t, "1.0.0", installed(t, e, "acme", "dev-1")["firmware"].Version)
}
