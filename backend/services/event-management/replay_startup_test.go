// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-event-management/processor"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestReplayCoverageWaitsForOldWriters(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.AutoMigrate(&model.ReplayCutoff{}))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	ctx := context.Background()
	headsRead := 0
	replay := processor.FailedReplay{
		API:            api,
		WritersDrained: replayWriterDrain(false),
		SourceHeads: func(context.Context) ([]messaging.ReplaySourceHead, error) {
			headsRead++
			return []messaging.ReplaySourceHead{{Route: "inbound-events", Generation: 1, LastSequence: 10}}, nil
		},
	}
	t.Setenv("DC_REPLAY_WRITER_ROLLOUT", "RollingUpdate")
	require.ErrorContains(t, replay.RecordSourceCoverage(ctx), "only a Recreate rollout shows")
	require.Zero(t, headsRead)
	covered, err := api.ReplaySourceCovered(ctx, "inbound-events", 1, 11)
	require.NoError(t, err)
	require.False(t, covered)

	t.Setenv("DC_REPLAY_WRITER_ROLLOUT", "Recreate")
	require.NoError(t, replay.RecordSourceCoverage(ctx))
	covered, err = api.ReplaySourceCovered(ctx, "inbound-events", 1, 11)
	require.NoError(t, err)
	require.True(t, covered)
}

// Only the FIRST enablement needs a Recreate rollout. Once the identity watermark is recorded,
// every writer reads it at startup whether replay is on or off, so an ordinary rolling update
// has no older writer to drain and replay starts without one.
func TestReplayNeedsNoDrainOnceTheIdentityWatermarkIsRecorded(t *testing.T) {
	ctx := context.Background()
	t.Setenv("DC_REPLAY_WRITER_ROLLOUT", "RollingUpdate")
	require.NoError(t, replayWriterDrain(true)(ctx))
	err := replayWriterDrain(false)(ctx)
	require.Error(t, err)
	var start *replayStartError
	require.ErrorAs(t, err, &start)
	require.Equal(t, replayReasonDrainUnproven, start.reason)
	t.Setenv("DC_REPLAY_WRITER_ROLLOUT", "")
	require.Error(t, replayWriterDrain(false)(ctx))
	t.Setenv("DC_REPLAY_WRITER_ROLLOUT", "Recreate")
	require.NoError(t, replayWriterDrain(false)(ctx))
}

// A replay that cannot start turns itself off on this pod, with a reason, and never returns an
// error that would stop the service.
func TestReplayStartFailureDisablesTheFeatureOnly(t *testing.T) {
	replay := &processor.FailedReplay{}
	disableReplay(replay, replayStartFailed(replayReasonCapabilityKey, errors.New("missing")))
	require.Error(t, replay.Unavailable)
	disableReplay(replay, errors.New("anything else"))
	require.ErrorContains(t, replay.Unavailable, "anything else")
}
