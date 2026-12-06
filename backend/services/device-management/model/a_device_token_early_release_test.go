// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

// stagedQuarantineBroker is the test broker with a downstream drain: two stages, each drained
// when the test says so, and every cut recorded.
type stagedQuarantineBroker struct {
	*quarantineTestBroker
	drainedStages map[int]bool
	replaced      bool
	cuts          []int
	checks        int
	blockCut      bool
	checkErr      error
}

func (b *stagedQuarantineBroker) DownstreamStages() int { return 2 }

func (b *stagedQuarantineBroker) DownstreamCut(ctx context.Context, stage int) ([]TokenStreamCut, error) {
	b.cuts = append(b.cuts, stage)
	if b.blockCut {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return []TokenStreamCut{{
		Stream: fmt.Sprintf("stage-%d", stage), LastSequence: 27, CreatedAt: time.Unix(12, 0).UTC(),
	}}, nil
}

func (b *stagedQuarantineBroker) DownstreamDrained(_ context.Context, stage int, _ []TokenStreamCut) (bool, error) {
	b.checks++
	if stage == 1 && b.checkErr != nil {
		return false, b.checkErr
	}
	if b.replaced && stage == 1 {
		b.replaced = false
		return false, ErrTokenDownstreamCutInvalidated
	}
	return b.drainedStages[stage], nil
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
	f.api.TokenQuarantineEarlyReleases = prometheus.NewCounter(prometheus.CounterOpts{Name: "test_early_releases_total"})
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
	require.Zero(t, testutil.ToFloat64(f.api.TokenQuarantineEarlyReleases))

	// Every stage drained: the quarantine ends, well inside the retention bound.
	broker.drainedStages[1] = true
	row, found, err := f.api.DeviceTokenQuarantine(f.ctx, "retired")
	require.NoError(t, err)
	require.True(t, found)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Zero(t, earlyReleaseTombstoneCount(t, f))
	require.True(t, now.Before(deadline))
	require.EqualValues(t, 1, testutil.ToFloat64(f.api.TokenQuarantineEarlyReleases))
	var audit rdb.AuditEvent
	require.NoError(t, f.api.RDB.DB(f.ctx).Where("operation = ?", "device.token-quarantine-early-release").Take(&audit).Error)
	require.Equal(t, row.TenantId, audit.TenantId)
	require.Equal(t, "system", audit.Actor)
	require.Contains(t, audit.EntityLabel, "retired ")
	require.Contains(t, audit.EntityLabel, fmt.Sprintf(`"generation":%d`, row.Generation))
	require.Contains(t, audit.EntityLabel, `"stageCuts":`)
	require.Contains(t, audit.EntityLabel, `[{"stream":"stage-0","lastSequence":27,"createdAt":"1970-01-01T00:00:12Z"}]`)
	require.Contains(t, audit.EntityLabel, `[{"stream":"stage-1","lastSequence":27,"createdAt":"1970-01-01T00:00:12Z"}]`)
	_, err = f.api.CreateDevice(f.ctx, request)
	require.NoError(t, err)
}

func TestPruneSharesDownstreamProbesAcrossSettledTombstones(t *testing.T) {
	f := newProvFixture(t)
	f.api.tokenQuarantineFenceForTest = true
	base, now := quarantineTestSetup(t, f, false)
	broker := &stagedQuarantineBroker{quarantineTestBroker: base, drainedStages: map[int]bool{0: true, 1: true}}
	f.api.TokenQuarantine = broker
	for i := range 24 {
		require.NoError(t, f.api.RDB.DB(f.ctx).Create(&DeviceTokenTombstone{
			Token: fmt.Sprintf("retired-%02d", i), DeletedAt: *now, Generation: int64(i + 1),
		}).Error)
	}
	*now = now.Add(time.Minute)

	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	// Each test stage represents one stream, with a StreamInfo on capture and on verification.
	require.Equal(t, []int{0, 1}, broker.cuts)
	require.Equal(t, 2, broker.checks)
	require.Zero(t, earlyReleaseTombstoneCount(t, f))
}

func TestTransientDownstreamFailuresPreserveFixedCuts(t *testing.T) {
	for _, probeErr := range []error{errors.New("stream has an unsettled replica"), context.DeadlineExceeded} {
		t.Run(probeErr.Error(), func(t *testing.T) {
			f, broker, now := downstreamPruneFixture(t, 1)
			require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
			require.Equal(t, []int{0, 1}, broker.cuts)

			*now = now.Add(6 * 24 * time.Hour)
			broker.drainedStages[1] = true
			broker.checkErr = probeErr
			require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
			require.EqualValues(t, 1, earlyReleaseTombstoneCount(t, f), "an unverified cut cannot release a token")

			*now = now.Add(24 * time.Hour)
			broker.checkErr = nil
			require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
			require.Equal(t, []int{0, 1}, broker.cuts, "resume the original multi-day drain")
			require.Zero(t, earlyReleaseTombstoneCount(t, f))
		})
	}
}

func TestDownstreamDrainResumesAfterReplicaRestart(t *testing.T) {
	f, broker, now := downstreamPruneFixture(t, 1)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Equal(t, []int{0, 1}, broker.cuts)

	*now = now.Add(7 * 24 * time.Hour)
	broker.drainedStages[1] = true
	f.api = &Api{RDB: f.api.RDB, TokenQuarantine: broker, ownershipNow: f.api.ownershipNow, tokenQuarantineFenceForTest: true}
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Equal(t, []int{0, 1}, broker.cuts, "the next replica must verify the original cuts")
	require.Zero(t, earlyReleaseTombstoneCount(t, f))
}

func TestCompletedDownstreamProofCoversAllFivePrunePages(t *testing.T) {
	// Keep the per-token audit logs from truncating the test result on failure.
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.Disabled)
	t.Cleanup(func() { zerolog.SetGlobalLevel(level) })

	f, broker, now := downstreamPruneFixture(t, 500)
	for range 2 {
		require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
		*now = now.Add(30 * time.Second)
	}
	require.EqualValues(t, 500, earlyReleaseTombstoneCount(t, f))
	broker.drainedStages[1] = true
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.EqualValues(t, 400, earlyReleaseTombstoneCount(t, f), "the proof completes on page three")

	for range 5 {
		*now = now.Add(30 * time.Second)
		require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	}
	require.Equal(t, []int{0, 1}, broker.cuts, "every covered page uses the completed proof")
	require.Zero(t, earlyReleaseTombstoneCount(t, f))
}

func downstreamPruneFixture(t *testing.T, count int) (*provFixture, *stagedQuarantineBroker, *time.Time) {
	t.Helper()
	f := newProvFixture(t)
	f.api.tokenQuarantineFenceForTest = true
	base, now := quarantineTestSetup(t, f, false)
	base.window = 21 * 24 * time.Hour
	broker := &stagedQuarantineBroker{quarantineTestBroker: base, drainedStages: map[int]bool{0: true}}
	f.api.TokenQuarantine = broker
	for i := range count {
		require.NoError(t, f.api.RDB.DB(f.ctx).Create(&DeviceTokenTombstone{
			Token: fmt.Sprintf("retired-%03d", i), DeletedAt: now.Add(-time.Minute), Generation: int64(i + 1),
		}).Error)
	}
	return f, broker, now
}

func TestSlowDownstreamProbeLeavesTimeForRetentionExpiry(t *testing.T) {
	f := newProvFixture(t)
	f.api.tokenQuarantineFenceForTest = true
	base, now := quarantineTestSetup(t, f, false)
	broker := &stagedQuarantineBroker{quarantineTestBroker: base, blockCut: true}
	f.api.TokenQuarantine = broker
	require.NoError(t, f.api.RDB.DB(f.ctx).Create(&DeviceTokenTombstone{
		Token: "a-probe", DeletedAt: now.Add(-time.Minute), Generation: 1,
	}).Error)
	require.NoError(t, f.api.RDB.DB(f.ctx).Create(&DeviceTokenTombstone{
		Token: "z-expired", DeletedAt: now.Add(-2 * base.window), Generation: 2,
	}).Error)

	ctx, cancel := context.WithTimeout(f.ctx, 500*time.Millisecond)
	defer cancel()
	require.NoError(t, f.api.PruneDeviceTokenTombstones(ctx))
	require.Equal(t, []int{0}, broker.cuts)
	var remaining DeviceTokenTombstone
	require.NoError(t, f.api.RDB.DB(f.ctx).Take(&remaining).Error)
	require.Equal(t, "a-probe", remaining.Token)
	require.EqualValues(t, 1, earlyReleaseTombstoneCount(t, f))
}

func TestPruneCutsOnlyCoverTombstonesSettledBeforeTheFirstCut(t *testing.T) {
	f := newProvFixture(t)
	f.api.tokenQuarantineFenceForTest = true
	base, now := quarantineTestSetup(t, f, false)
	broker := &stagedQuarantineBroker{quarantineTestBroker: base, drainedStages: map[int]bool{}}
	f.api.TokenQuarantine = broker
	require.NoError(t, f.api.RDB.DB(f.ctx).Create(&DeviceTokenTombstone{
		Token: "a-settled", DeletedAt: now.Add(-time.Minute), Generation: 1,
	}).Error)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Equal(t, []int{0}, broker.cuts)
	require.NoError(t, f.api.RDB.DB(f.ctx).Create(&DeviceTokenTombstone{
		Token: "z-later", DeletedAt: *now, Generation: 2,
	}).Error)

	*now = now.Add(time.Minute)
	broker.drainedStages[0], broker.drainedStages[1] = true, true
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.EqualValues(t, 1, earlyReleaseTombstoneCount(t, f))
	var remaining DeviceTokenTombstone
	require.NoError(t, f.api.RDB.DB(f.ctx).Take(&remaining).Error)
	require.Equal(t, "z-later", remaining.Token)

	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Zero(t, earlyReleaseTombstoneCount(t, f))
}

func TestUnraisedTokenQuarantineRolloutFenceKeepsRetention(t *testing.T) {
	f := newProvFixture(t)
	base, now := quarantineTestSetup(t, f, false)
	broker := &stagedQuarantineBroker{quarantineTestBroker: base, drainedStages: map[int]bool{0: true, 1: true}}
	f.api.TokenQuarantine = broker
	f.device("retired", "serial", "dt-a", "")
	quarantineTestDelete(t, f, "retired")
	migrator := f.api.RDB.DB(f.ctx).Migrator()

	*now = now.Add(time.Minute)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.False(t, migrator.HasTable(&deviceTokenDownstreamCheckpoint{}), "the unraised fence must leave the checkpoint table absent")
	require.Empty(t, broker.cuts)
	require.EqualValues(t, 1, earlyReleaseTombstoneCount(t, f))

	*now = now.Add(base.window)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Zero(t, earlyReleaseTombstoneCount(t, f))
	require.Empty(t, broker.cuts)
}

func TestRaisedTokenQuarantineRolloutFenceCreatesCheckpointOnDemand(t *testing.T) {
	f, broker, _ := downstreamPruneFixture(t, 1)
	db := f.api.RDB.DB(f.ctx)
	require.False(t, db.Migrator().HasTable(&deviceTokenDownstreamCheckpoint{}))
	broker.drainedStages[1] = true

	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	var checkpoint deviceTokenDownstreamCheckpoint
	require.NoError(t, db.Take(&checkpoint, tokenDownstreamCheckpointID).Error)
	require.EqualValues(t, 2, checkpoint.Revision)
	require.Zero(t, earlyReleaseTombstoneCount(t, f))
}
