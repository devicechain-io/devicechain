// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-event-management/processor"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

func TestReplayDryRunDescribesDurableAllowance(t *testing.T) {
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{}, gql.UseStringDescriptions())
	result := schema.Exec(t.Context(), `{ __type(name: "ReplayFailedEventsInput") {
		inputFields { name description }
	} }`, "", nil)
	require.Empty(t, result.Errors)
	fields := strings.Split(string(result.Data), `"name":"dryRun","description":"`)
	require.Len(t, fields, 2)
	description, _, _ := strings.Cut(fields[1], `"`)
	require.Contains(t, description, "consumes a durable")
}

func TestFailedReplayBoundsAndClaims(t *testing.T) {
	api := failedEventsApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.ReplayBudget{}, &model.ReplayQuotaAccount{}))
	ctx := scopedCtx(api, "acme", nil, string(auth.DeviceWrite))
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.Subject = "actor"
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{Replay: &processor.FailedReplay{API: api}})
	for i := range 101 {
		seedFailed(t, api, "acme", int64(i+1), time.Now().UTC(), 3, "target")
	}
	mutation := `mutation { replayFailedEvents(input: {dryRun: true, deviceToken: "target"}) {
		truncated complete items { status detailCode }
	} }`
	result := schema.Exec(ctx, mutation, "", nil)
	require.Empty(t, result.Errors)
	require.Contains(t, string(result.Data), `"truncated":true`)
	require.Equal(t, 100, strings.Count(string(result.Data), `"status":"NOT_REPLAYABLE"`))

	for _, bad := range []context.Context{
		scopedCtx(api, "acme", []string{"customer:catalogue"}, string(auth.DeviceWrite)),
		scopedCtx(api, "acme", nil, string(auth.DeviceRead)),
	} {
		badClaims, _ := auth.ClaimsFromContext(bad)
		badClaims.Subject = "restricted-actor"
		require.NotEmpty(t, schema.Exec(bad, mutation, "", nil).Errors)
	}

	ids := make([]gql.ID, 101)
	for i := range ids {
		ids[i] = "same"
	}
	_, _, err := normalizeReplay(ReplayFailedEventsInput{IDs: &ids, DryRun: true, Limit: 100}, time.Now())
	require.ErrorContains(t, err, "at most 100 IDs")
}

func TestFailedReplayAliasesShareCandidateBudget(t *testing.T) {
	api := failedEventsApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.ReplayBudget{}, &model.ReplayQuotaAccount{}))
	ctx := scopedCtx(api, "acme", nil, string(auth.DeviceWrite))
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.Subject = "actor"
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{Replay: &processor.FailedReplay{API: api}})
	for i := range 100 {
		seedFailed(t, api, "acme", int64(i+1), time.Now().UTC(), 3, "target")
	}
	result := schema.Exec(ctx, `mutation {
		a: replayFailedEvents(input: {dryRun: true, deviceToken: "target", limit: 60}) { items { status } }
		b: replayFailedEvents(input: {dryRun: true, deviceToken: "target", limit: 60}) { items { status } }
	}`, "", nil)
	require.Len(t, result.Errors, 1)
	require.ErrorContains(t, result.Errors[0], "a GraphQL request may inspect at most 100 failed-event candidates")
}

func TestFailedReplayRequestIDAndStatusUseTenantScope(t *testing.T) {
	api := failedEventsApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.ReplayJob{}, &model.ReplayItem{}, &model.ReplayBudget{}, &model.ReplayQuotaAccount{}))
	acme := core.WithTenant(context.Background(), "acme")
	foreign := scopedCtx(api, "foreign", nil, string(auth.DeviceWrite))
	claims, _ := auth.ClaimsFromContext(foreign)
	claims.Subject = "other-actor"
	job := model.ReplayJob{RequestID: "same", Actor: "actor", Selectors: "ids"}
	id, err := api.SubmitReplay(acme, job, nil)
	require.NoError(t, err)
	retry, err := api.SubmitReplay(acme, job, []model.ReplayItem{{Status: model.ReplayPending}})
	require.NoError(t, err)
	require.Equal(t, id, retry)
	job.Selectors = "other"
	_, err = api.SubmitReplay(acme, job, nil)
	require.ErrorIs(t, err, model.ErrReplayRequestConflict)

	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	query := `query($id: ID!) { failedEventReplay(id: $id) { id } }`
	result := schema.Exec(foreign, query, "", map[string]any{"id": id})
	require.Empty(t, result.Errors)
	require.JSONEq(t, `{"failedEventReplay":null}`, string(result.Data))
}

func TestFailedReplayMutationReportsReleaseLock(t *testing.T) {
	api := failedEventsApi(t)
	ctx := scopedCtx(api, "acme", nil, string(auth.DeviceWrite))
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.Subject = "actor"
	worker := &processor.FailedReplay{Unavailable: errors.New("replay worker was reached")}
	schema := gqlcore.MustParseSchema(SchemaContent, NewSchemaResolver(worker, false))
	query := `mutation($dryRun: Boolean!) {
		replayFailedEvents(input: {dryRun: $dryRun, deviceToken: "target", requestId: "release-lock"}) { id }
	}`
	for _, dryRun := range []bool{true, false} {
		result := schema.Exec(ctx, query, "", map[string]any{"dryRun": dryRun})
		require.Len(t, result.Errors, 1)
		require.Equal(t, config.FailedEventReplayUnavailableMessage, result.Errors[0].Message)
	}
}

func TestFailedEventReplayAvailable(t *testing.T) {
	api := failedEventsApi(t)
	ctx := scopedCtx(api, "acme", nil, string(auth.DeviceWrite))
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.Subject = "actor"
	for _, tc := range []struct {
		name   string
		replay *processor.FailedReplay
		on     bool
		want   string
	}{
		{"off", &processor.FailedReplay{}, false, "false"},
		{"not started", nil, true, "false"},
		{"unavailable", &processor.FailedReplay{Unavailable: errors.New("short lease")}, true, "false"},
		{"on", &processor.FailedReplay{}, true, "true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema := gqlcore.MustParseSchema(SchemaContent, NewSchemaResolver(tc.replay, tc.on))
			result := schema.Exec(ctx, `{ failedEventReplayAvailable }`, "", nil)
			require.Empty(t, result.Errors)
			require.JSONEq(t, `{"failedEventReplayAvailable":`+tc.want+`}`, string(result.Data))
		})
	}
}

func TestFailedEventReplaysListsTheTenantsNewestJobs(t *testing.T) {
	api := failedEventsApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.ReplayJob{}, &model.ReplayItem{}, &model.ReplayBudget{}))
	at := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	submit := func(tenant, request string, minute int, statuses ...string) string {
		items := make([]model.ReplayItem, len(statuses))
		for i, status := range statuses {
			items[i] = model.ReplayItem{FailureID: "f", Status: status}
		}
		id, err := api.SubmitReplay(core.WithTenant(context.Background(), tenant), model.ReplayJob{
			RequestID: request, Actor: "actor", Selectors: "s", CreatedAt: at.Add(time.Duration(minute) * time.Minute),
		}, items)
		require.NoError(t, err)
		return id
	}
	submit("acme", "oldest", 0, model.ReplayReplayed)
	done := submit("acme", "done", 1, model.ReplayDuplicate, model.ReplayReplayed, model.ReplayReplayed)
	open := submit("acme", "open", 2, model.ReplayReplayed, model.ReplayPending)
	submit("foreign", "newest", 3, model.ReplayPending)

	// Replay is off: earlier jobs stay readable.
	schema := gqlcore.MustParseSchema(SchemaContent, NewSchemaResolver(nil, false))
	query := `query($limit: Int!) { failedEventReplays(limit: $limit) { id createdAt requestedBy complete counts { status count } } }`
	ctx := scopedCtx(api, "acme", nil, string(auth.DeviceWrite))
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.Subject = "actor"
	result := schema.Exec(ctx, query, "", map[string]any{"limit": 2})
	require.Empty(t, result.Errors)
	require.JSONEq(t, `{"failedEventReplays":[
		{"id":"`+open+`","createdAt":"2026-12-25T12:02:00Z","requestedBy":"actor","complete":false,
			"counts":[{"status":"REPLAYED","count":1},{"status":"PENDING","count":1}]},
		{"id":"`+done+`","createdAt":"2026-12-25T12:01:00Z","requestedBy":"actor","complete":true,
			"counts":[{"status":"REPLAYED","count":2},{"status":"DUPLICATE","count":1}]}]}`, string(result.Data))

	require.NotEmpty(t, schema.Exec(ctx, query, "", map[string]any{"limit": 51}).Errors)
	reader := scopedCtx(api, "acme", nil, string(auth.DeviceRead))
	require.NotEmpty(t, schema.Exec(reader, query, "", map[string]any{"limit": 2}).Errors)
	require.NotEmpty(t, schema.Exec(reader, `{ failedEventReplayAvailable }`, "", nil).Errors)
}
