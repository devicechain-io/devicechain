// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestLatestTextStorageByteBoundary(t *testing.T) {
	api := newSQLiteProjectionApi(t, "latest-text-byte-boundary")
	ctx := core.WithTenant(context.Background(), "acme")
	for _, size := range []int{1024, 1025, 4096} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			text := strings.Repeat("界", size/3) + strings.Repeat("x", size%3)
			token := fmt.Sprintf("device-%d", size)
			require.NoError(t, api.MergeLatestMeasurements(ctx, token, []LatestMeasurementInput{
				{Name: "mode", TextValue: &text, OccurredTime: time.Now().UTC()},
			}))

			var row LatestMeasurement
			require.NoError(t, api.RDB.DB(ctx).Where("device_token = ? AND name = ?", token, "mode").Take(&row).Error)
			if size == 1024 {
				require.NotNil(t, row.TextValue)
				require.Equal(t, text, *row.TextValue)
				require.Empty(t, row.TextDigest)
			} else {
				require.Nil(t, row.TextValue, "long text must stay off the hot row")
				require.Len(t, row.TextDigest, 32)
				var sibling LatestMeasurementText
				require.NoError(t, api.RDB.DB(ctx).Where("device_token = ? AND name = ?", token, "mode").Take(&sibling).Error)
				require.Equal(t, row.TextDigest, sibling.TextDigest)
				require.Equal(t, text, sibling.TextValue)
			}
			served := mustServedReading(t, api, ctx, token, "mode")
			require.NotNil(t, served.TextValue)
			require.Equal(t, text, *served.TextValue)
		})
	}
}

func TestLatestTextSiblingFailureRollsBackMainRow(t *testing.T) {
	ctx := core.WithTenant(context.Background(), "acme")
	for _, batch := range []bool{false, true} {
		t.Run(fmt.Sprintf("batch=%v", batch), func(t *testing.T) {
			api := newSQLiteProjectionApi(t, "latest-text-rollback")
			at := time.Now().UTC()
			const token = "device"
			short, long := "short", strings.Repeat("x", 4096)
			require.NoError(t, api.MergeLatestMeasurements(ctx, token, []LatestMeasurementInput{
				{Name: "mode", TextValue: &short, OccurredTime: at},
			}))
			const rejectLatestText = `CREATE TRIGGER reject_latest_text BEFORE INSERT ON latest_measurement_texts
				BEGIN SELECT RAISE(ABORT, 'reject latest text'); END`
			require.NoError(t, api.RDB.Database.Exec(rejectLatestText).Error)

			next := LatestMeasurementInput{Name: "mode", TextValue: &long, OccurredTime: at.Add(time.Second)}
			var err error
			if batch {
				update := data("acme", token, next.OccurredTime)
				update.Measurements = []LatestMeasurementInput{next}
				err = api.MergeProjectionBatch(context.Background(), []ProjectionUpdate{update})
			} else {
				err = api.MergeLatestMeasurements(ctx, token, []LatestMeasurementInput{next})
			}
			require.ErrorContains(t, err, "reject latest text")
			served := mustServedReading(t, api, ctx, token, "mode")
			require.NotNil(t, served.TextValue)
			require.Equal(t, short, *served.TextValue)
			require.True(t, served.OccurredTime.Equal(at.Truncate(time.Microsecond)))
		})
	}
}
