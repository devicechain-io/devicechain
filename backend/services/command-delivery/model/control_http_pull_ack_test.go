// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A copy of a command can still sit in some response when the route closes. The device may
// act on it only after an accepted ACK, so from CLOSED on every ACK is refused.
func TestHTTPPullAckIsRefusedOnlyOnAClosedRoute(t *testing.T) {
	api, ctx, db, _ := historyFixture(t, true)
	require.NoError(t, db.AutoMigrate(&Campaign{}, &CampaignCycle{}, &CampaignElement{}))
	batch, err := api.CreateCommandBatch(ctx, batchRequest("night", deviceTokens(2)))
	require.NoError(t, err)
	campaign := Campaign{Name: "lights"}
	campaign.Token = "lights"
	require.NoError(t, db.Create(&campaign).Error)
	cycle := CampaignCycle{CampaignId: campaign.ID, CycleKey: "k"}
	require.NoError(t, db.Create(&cycle).Error)
	tokens := map[string]string{}
	for _, d := range deviceTokens(2) {
		require.NoError(t, db.Create(&CampaignElement{CampaignId: campaign.ID, CycleId: cycle.ID, DeviceToken: d, DueAt: time.Now(),
			Status: string(ElementDispatched), BatchToken: rdb.NullStrOf(&batch.Token), OriginClass: rdb.NullStrOf(ptr("SCHEDULE"))}).Error)
		if d == "pump-0000" {
			require.NoError(t, db.Model(&Command{}).Where("device_token = ?", d).Update("delivery_mode", DeliveryModeOneway).Error)
		}
		got, err := api.PullCommands(ctx, d, 1)
		require.NoError(t, err)
		require.Len(t, got, 1)
		tokens[d] = got[0].Command.Token
	}
	oneway, twoway := tokens["pump-0000"], tokens["pump-0001"]
	ack := func(token, device string) bool {
		t.Helper()
		ok, err := api.AcknowledgeDelivery(ctx, token, device)
		require.NoError(t, err)
		return ok
	}
	row := func(token string) (c Command) {
		t.Helper()
		require.NoError(t, db.Where("token = ?", token).Take(&c).Error)
		return c
	}
	summary := func() CampaignCycleCounts {
		t.Helper()
		counts, err := api.CampaignCycleSummary(ctx, "lights", "k")
		require.NoError(t, err)
		return *counts
	}
	require.True(t, ack(oneway, "pump-0000"))
	require.True(t, ack(twoway, "pump-0001"))
	_, err = api.RecordPulledResponse(ctx, twoway, "pump-0001", true, nil, nil)
	require.NoError(t, err)
	require.Equal(t, 2, summary().Succeeded)
	var before CommandBatch
	require.NoError(t, db.Take(&before, batch.ID).Error)

	now := time.Now()
	closure := CommandRouteExclusion{TenantId: "acme", Route: RouteHTTPPull, Generation: 1, State: RouteClosing, ClosingAt: now}
	require.NoError(t, routeRecords(db, RouteHTTPPull).Create(&closure).Error)
	require.True(t, ack(oneway, "pump-0000"), "a closing route still drains")
	require.NoError(t, routeRecords(db, RouteHTTPPull).Where("tenant_id = ?", "acme").Update("state", RouteClosed).Error)

	// A build that closes no route answers as before, and never reads the record.
	enableRouteExclusion(t, false)
	var queries []string
	quiet := api.RDB.Database.Logger
	api.RDB.Database.Logger = sqlRecorder{captured: &queries}
	require.True(t, ack(oneway, "pump-0000"))
	api.RDB.Database.Logger = quiet
	require.Len(t, queries, 1)
	require.NotContains(t, queries[0], "control_http_pull_exclusions")
	require.Equal(t, CommandSuccessful.String(), row(oneway).Status)

	enableRouteExclusion(t, true)
	require.False(t, ack(oneway, "pump-0000"))
	first := row(oneway)
	require.Equal(t, CommandFailed.String(), first.Status)
	require.Equal(t, OutcomeUnknown.String(), first.Outcome.String)
	require.Equal(t, PullAckRefusedReason, first.Error.String)
	require.True(t, first.DeliveredTime.Valid, "the evidence of the first ACK stands")
	require.False(t, ack(oneway, "pump-0000"))
	require.Equal(t, first, row(oneway), "corrected once")
	require.False(t, ack(twoway, "pump-0001"))
	require.Equal(t, CommandSuccessful.String(), row(twoway).Status, "the device itself reported this one")

	// The finished parents hold no outcome of their own.
	counts := summary()
	require.Equal(t, []int{1, 1, 0, 0, 2}, []int{counts.Succeeded, counts.Unknown, counts.Failed, counts.InFlight, counts.Dispatched})
	var after CommandBatch
	require.NoError(t, db.Take(&after, batch.ID).Error)
	require.Equal(t, before, after)
	_, err = api.RetryCommandBatch(ctx, &CommandBatchRetryRequest{Token: "again", Of: batch.Token})
	require.Error(t, err, "nothing is repeated unasked")

	// Nor does the route hand it out again once it is open.
	require.NoError(t, routeRecords(db, RouteHTTPPull).Where("tenant_id = ?", "acme").Update("state", RouteOpen).Error)
	again, err := api.PullCommands(ctx, "pump-0000", 1)
	require.NoError(t, err)
	require.Empty(t, again)
	require.False(t, ack(oneway, "pump-0000"), "a refused command stays refused")
	require.Equal(t, first, row(oneway))
	require.True(t, ack(twoway, "pump-0001"), "a repeat of an accepted ACK is still accepted")
}

// The correction and the refusal are one transaction: when the write fails there is no answer.
func TestHTTPPullAckRefusalNeedsItsRecord(t *testing.T) {
	api, ctx, db, _ := historyFixture(t, true)
	cmd := enqueueFor(t, api, ctx, "one", "pump")
	require.NoError(t, db.Model(cmd).Update("delivery_mode", DeliveryModeOneway).Error)
	_, err := api.PullCommands(ctx, "pump", 1)
	require.NoError(t, err)
	_, err = api.AcknowledgeDelivery(ctx, "one", "pump")
	require.NoError(t, err)
	require.NoError(t, routeRecords(db, RouteHTTPPull).Create(&CommandRouteExclusion{
		TenantId: "acme", Route: RouteHTTPPull, State: RouteClosed, Generation: 1, ClosingAt: time.Now()}).Error)
	require.NoError(t, api.RDB.Database.Callback().Update().Before("gorm:update").Register("test:fail", func(tx *gorm.DB) {
		_ = tx.AddError(context.DeadlineExceeded)
	}))
	_, err = api.AcknowledgeDelivery(ctx, "one", "pump")
	require.ErrorIs(t, err, context.DeadlineExceeded)
}
