// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPublishDeviceProfileUsesOneDraftSnapshot(t *testing.T) {
	api, ctx := newPostgresReconcileApi(t)
	db := api.RDB.DB(ctx)
	profile := &DeviceProfile{}
	profile.Token = "profile"
	require.NoError(t, db.Create(profile).Error)
	metric := &MetricDefinition{DeviceProfileId: profile.ID, MetricKey: "old_metric", DataType: string(MetricDouble)}
	metric.Token = "metric"
	require.NoError(t, db.Create(metric).Error)
	command := &CommandDefinition{DeviceProfileId: profile.ID, CommandKey: "old_command"}
	command.Token = "command"
	require.NoError(t, db.Create(command).Error)

	// Pause the ordinary publish after its metric read. Commit two separate
	// edits on the pool so the draft goes from old/old to new/old to new/new.
	edited := false
	queries := db.Callback().Query()
	const callback = "test:edit_draft_during_publish"
	require.NoError(t, queries.After("gorm:after_query").Register(callback, func(tx *gorm.DB) {
		_, readingMetrics := tx.Statement.Dest.(*[]*MetricDefinition)
		if edited || !readingMetrics || tx.Error != nil || tx.RowsAffected == 0 {
			return
		}
		edited = true
		editCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		updatedMetric, err := api.UpdateMetricDefinition(editCtx, metric.Token, &MetricDefinitionUpdateRequest{
			MetricKey: dcgraphql.OptionalStringOf("new_metric"),
		})
		require.NoError(t, err)
		require.Equal(t, "new_metric", updatedMetric.MetricKey)
		updatedCommand, err := api.UpdateCommandDefinition(editCtx, command.Token, &CommandDefinitionUpdateRequest{
			CommandKey: dcgraphql.OptionalStringOf("new_command"),
		})
		require.NoError(t, err)
		require.Equal(t, "new_command", updatedCommand.CommandKey)
	}))
	t.Cleanup(func() { require.NoError(t, queries.Remove(callback)) })

	version, err := api.PublishDeviceProfile(ctx, profile.Token, nil, nil, "publisher")
	require.NoError(t, err)
	require.True(t, edited, "both edits must run between the draft reads")
	var stored DeviceProfileVersion
	require.NoError(t, db.First(&stored, version.ID).Error)
	snapshot, err := parseProfileSnapshot(stored.Snapshot)
	require.NoError(t, err)
	require.Len(t, snapshot.Metrics, 1)
	require.Len(t, snapshot.Commands, 1)
	require.Equal(t, [2]string{"old_metric", "old_command"}, [2]string{
		snapshot.Metrics[0].MetricKey, snapshot.Commands[0].CommandKey,
	}, "the stored version must contain the pair that existed when the metric was read")
}
