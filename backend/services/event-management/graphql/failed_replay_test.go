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
		require.Equal(t, "Failed-event replay is not available in this release; it is planned for a later release.", result.Errors[0].Message)
	}
}
