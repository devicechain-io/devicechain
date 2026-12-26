// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// The list names every gateway: those with devices behind them and those whose agent reported,
// each with the newest report. GUARD: kills an older report replacing a newer one.
func TestEdgeGatewaysShowTheNewestReport(t *testing.T) {
	api, ctx := gatewayFixture(t, "gw", "silent", "c1", "c2", "c3", "alone")
	require.NoError(t, api.RDB.DB(ctx).AutoMigrate(&EdgeAgent{}))
	checkEdgeGateways(t, api, ctx)
}

func checkEdgeGateways(t *testing.T, api *Api, ctx context.Context) {
	t.Helper()
	for child, gateway := range map[string]string{"c1": "gw", "c2": "gw", "c3": "silent"} {
		_, err := api.AssignDeviceGateway(ctx, child, gateway)
		require.NoError(t, err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond) // what PostgreSQL keeps
	status := ota.EdgeAgentStatus{Version: "2.1.0", OS: "linux", Arch: "arm64", StartedAt: now, EverySeconds: 60, BacklogEvents: 7}
	require.NoError(t, api.ApplyEdgeAgentStatus(ctx, "gw", status, now))
	older := status
	older.Version = "2.0.0"
	require.NoError(t, api.ApplyEdgeAgentStatus(ctx, "gw", older, now.Add(-time.Hour)))

	list := func(ctx context.Context) map[string]EdgeGateway {
		t.Helper()
		page, err := api.EdgeGateways(ctx, rdb.Pagination{PageNumber: 1, PageSize: 10})
		require.NoError(t, err)
		out := map[string]EdgeGateway{}
		for _, g := range page.Results {
			out[g.Device.Token] = g
		}
		require.EqualValues(t, len(out), page.Pagination.TotalRecords)
		return out
	}
	got := list(ctx)
	require.Len(t, got, 2)
	require.EqualValues(t, 2, got["gw"].Devices)
	require.Equal(t, "2.1.0", got["gw"].Status.Version)
	require.False(t, got["gw"].Status.Overdue(now.Add(3*time.Minute)))
	require.True(t, got["gw"].Status.Overdue(now.Add(3*time.Minute+time.Second)))
	require.EqualValues(t, 1, got["silent"].Devices)
	require.Nil(t, got["silent"].Status)
	require.Empty(t, list(core.WithTenant(context.Background(), "other")))

	status.Version = "2.1.1"
	require.NoError(t, api.ApplyEdgeAgentStatus(ctx, "gw", status, now.Add(time.Minute)))
	require.Equal(t, "2.1.1", list(ctx)["gw"].Status.Version)

	_, err := api.UpdateDevice(ctx, "gw", &DeviceUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)})
	require.NoError(t, err)
	require.Equal(t, ReportRejectedDeviceDisabled, refusalReason(api.ApplyEdgeAgentStatus(ctx, "gw", status, now.Add(time.Hour))))
	require.Equal(t, ReportRejectedUnknownDevice, refusalReason(api.ApplyEdgeAgentStatus(ctx, "nobody", status, now)))
}
