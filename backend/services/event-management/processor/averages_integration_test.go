// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
)

func TestAverageOnPostgres(t *testing.T) {
	mgr, _ := newFenceBenchManager(t, "avgl6it", true)
	ep := &EventPersistenceWorker{Api: model.NewApi(mgr)}
	tenant := fmt.Sprintf("avg%d", time.Now().UnixNano())
	ctx := core.WithTenant(t.Context(), tenant)
	parent, avg := averagePair(t, ep, ctx)
	w := averageWriter{api: ep.Api, floor: func(context.Context, string) (uint64, error) { return 49, nil }}
	require.Zero(t, deliverAverage(t, &w, avg, tenant, 1))
	_, err := ep.PersistEvent(ctx, parent)
	require.NoError(t, err)
	for delivery := 2; delivery <= 3; delivery++ {
		require.Equal(t, 1, deliverAverage(t, &w, avg, tenant, delivery))
	}
	plantOn(t, mgr, tenant)
	avg.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Name = "fenced"
	require.Equal(t, 1, deliverAverage(t, &w, avg, tenant, 1))
	var rows []model.MeasurementEvent
	require.NoError(t, mgr.DB(ctx).Where("name IN ?", []string{"mean", "fenced"}).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "mean", rows[0].Name)
	require.Equal(t, avg.AverageOf.EventId, rows[0].EventId)
}
