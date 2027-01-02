// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/messaging"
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

type previewWriter struct {
	messaging.MessageWriter
	offer ota.EdgePreview
}

func (w *previewWriter) WriteToDevice(_ context.Context, _ string, msgs ...messaging.Message) error {
	return json.Unmarshal(msgs[0].Value, &w.offer)
}

func TestEdgeRuleCapability(t *testing.T) {
	api, ctx := gatewayFixture(t, "gw", "other")
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&EdgeAgent{}, &EdgeRuleReport{}))
	id := deviceOf(t, api, ctx, "gw").ID
	now := time.Now().UTC().Truncate(time.Microsecond)
	s := ota.EdgeAgentStatus{Version: "test", OS: "linux", Arch: "arm64", StartedAt: now, EverySeconds: 10}
	writer := &previewWriter{}
	send := func(at time.Time) {
		t.Helper()
		c := WithDeviceReportPublishTime(ctx, at)
		require.NoError(t, api.ApplyEdgeAgentStatus(c, "gw", s, at))
	}
	get := func() *EdgeRuleReport {
		t.Helper()
		got, err := api.FreshEdgeRules(db, id, 1, func() time.Time { return now })
		require.NoError(t, err)
		return got
	}
	send(now.Add(-2 * time.Second))
	require.Zero(t, writer.offer.GatewayID)
	api.EdgeAlarmsWriter = writer
	send(now.Add(-time.Second))
	require.Equal(t, id, writer.offer.GatewayID)
	require.Nil(t, get())
	rules := &ota.EdgeRulesStatus{GatewayID: id, Installation: "00000000-0000-0000-0000-000000000001",
		Epoch: "00000000-0000-0000-0000-000000000002", Semantics: 1}
	s.EdgeRules = rules
	send(now)
	require.NotNil(t, get())
	require.Equal(t, rules.Installation, get().Installation)
	require.Nil(t, get().Outcome)
	got, err := api.FreshEdgeRules(db, id, 1, func() time.Time { return now.Add(31 * time.Second) })
	require.NoError(t, err)
	require.Nil(t, got)
	api.EdgeAlarmsWriter = nil
	require.Nil(t, get())
	api.EdgeAlarmsWriter = writer

	t.Run("APPLIEDWithoutSemantics", func(t *testing.T) {
		rules.Outcome = &ota.EdgeRuleOutcome{Generation: 3, Digest: "sha256:" + strings.Repeat("a", 64), Status: ota.ConfigApplied}
		rules.Semantics = 0
		now = now.Add(time.Second)
		send(now)
		require.Nil(t, get())
		rules.Semantics = 1
		now = now.Add(time.Second)
		send(now)
		require.Equal(t, rules.Outcome, get().Outcome)
	})

	t.Run("PreviousGatewayIncarnation", func(t *testing.T) {
		rules.GatewayID = deviceOf(t, api, ctx, "other").ID
		now = now.Add(time.Second)
		send(now)
		require.Nil(t, get())
		rules.GatewayID = id
	})

	t.Run("ReplayedStatusAndOldWriter", func(t *testing.T) {
		now = now.Add(time.Second)
		send(now)
		require.NotNil(t, get())
		// The same publication forwarded a second time cannot renew support.
		now = now.Add(time.Second)
		require.NoError(t, api.ApplyEdgeAgentStatus(WithDeviceReportPublishTime(ctx, now.Add(-time.Second)), "gw", s, now))
		require.Nil(t, get())
		now = now.Add(time.Second)
		send(now)
		require.NotNil(t, get())
		// An old pod updates only the original table.
		now = now.Add(time.Second)
		require.NoError(t, db.Model(&EdgeAgent{}).Where("device_id = ?", id).Update("reported_at", now).Error)
		require.Nil(t, get())
		send(now.Add(-time.Second))
		require.Nil(t, get())
		now = now.Add(time.Second)
		send(now)
		require.NotNil(t, get())
		s.EdgeRules = nil
		now = now.Add(time.Second)
		send(now)
		require.Nil(t, get())
	})
}
