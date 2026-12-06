// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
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
		WritersDrained: requireReplayWriterDrain,
		SourceHeads: func(context.Context) ([]messaging.ReplaySourceHead, error) {
			headsRead++
			return []messaging.ReplaySourceHead{{Route: "inbound-events", Generation: 1, LastSequence: 10}}, nil
		},
	}
	t.Setenv("DC_REPLAY_WRITER_ROLLOUT", "RollingUpdate")
	require.ErrorContains(t, replay.RecordSourceCoverage(ctx), "drain previous event writers")
	require.Zero(t, headsRead)
	covered, err := api.ReplaySourceCovered(ctx, "inbound-events", 1, 11)
	require.NoError(t, err)
	require.False(t, covered)

	t.Setenv("DC_REPLAY_WRITER_ROLLOUT", "Recreate")
	require.ErrorContains(t, replay.RecordSourceCoverage(ctx), "live publisher rollout fence")
	require.Zero(t, headsRead)
	covered, err = api.ReplaySourceCovered(ctx, "inbound-events", 1, 11)
	require.NoError(t, err)
	require.False(t, covered)
}
