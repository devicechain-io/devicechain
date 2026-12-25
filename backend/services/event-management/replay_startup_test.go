// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

// A pod that starts with replay off ends the activation an earlier pod recorded, before it
// stores its first event without a receipt.
func TestStartingWithReplayOffEndsTheActivation(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.AutoMigrate(&model.ReplayCutoff{}))
	savedAPI, savedReplay := Api, failedReplay
	t.Cleanup(func() { Api, failedReplay = savedAPI, savedReplay })
	Api, failedReplay = model.NewApi(&rdb.RdbManager{Database: db}), nil
	ctx := context.Background()
	heads := []model.ReplayCutoff{{Route: "inbound-events", Generation: 1, LastSequence: 10}}
	require.NoError(t, Api.ActivateReplay(ctx, 5, heads))
	covered, err := model.ReplaySourceCovered(ctx, Api.RDB.DB(ctx), 5, "inbound-events", 1, 11)
	require.NoError(t, err)
	require.True(t, covered)

	options, err := openReplay(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, options)
	require.ErrorIs(t, Api.ActivateReplay(ctx, 5, heads), model.ErrReplayActivationClosed)
}
