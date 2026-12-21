// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestStateChangeCursorSurvivesInsertBeforeTiedBoundary(t *testing.T) {
	api, schema, criteria := cursorFixture(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.StateChangeEvent{}))
	criteria["includeTotal"] = false
	criteria["pageNumber"] = int32(99)
	at := time.Date(2026, 1, 1, 0, 5, 0, 123000, time.UTC)
	insert := func(tenant string, at time.Time, id byte, state string, session uint64, reason string) {
		t.Helper()
		db := api.RDB.DB(core.WithTenant(t.Context(), tenant))
		require.NoError(t, db.Create(&model.StateChangeEvent{
			EventId: []byte{id}, DeviceToken: "device", OccurredTime: at,
			State: state, SessionId: session, Reason: reason,
		}).Error)
	}
	for _, tenant := range []string{"A", "B"} {
		insert(tenant, at, 3, "CONNECTED", 3, "upper ID")
		insert(tenant, at, 2, "DISCONNECTED", 2, "boundary")
		insert(tenant, at, 2, "DISCONNECTED", 1, "earlier session")
		insert(tenant, at, 2, "CONNECTED", 2, "earlier state")
		insert(tenant, at, 1, "CONNECTED", 1, "lower ID")
	}
	const doc = `query($criteria: EventSearchCriteria!, $after: String!) {
		stateChangeEvents(criteria: $criteria, after: $after) {
			results { reason } endCursor pagination { totalRecords hasMore }
		}
	}`
	ctx := cursorContext(api, "A")
	read := func(after string, more bool) ([]string, *string) {
		resp := schema.Exec(ctx, doc, "", map[string]any{"criteria": criteria, "after": after})
		require.Empty(t, resp.Errors)
		var data struct {
			StateChangeEvents struct {
				Results    []struct{ Reason string }
				EndCursor  *string
				Pagination struct {
					TotalRecords *int
					HasMore      bool
				}
			}
		}
		require.NoError(t, json.Unmarshal(resp.Data, &data))
		page := data.StateChangeEvents
		require.Nil(t, page.Pagination.TotalRecords)
		require.Equal(t, more, page.Pagination.HasMore)
		var reasons []string
		for _, row := range page.Results {
			reasons = append(reasons, row.Reason)
		}
		return reasons, page.EndCursor
	}
	first, cursor := read("", true)
	require.Equal(t, []string{"upper ID", "boundary"}, first)
	require.NotNil(t, cursor)
	insert("A", at.Add(time.Minute), 4, "CONNECTED", 4, "newer row")
	second, next := read(*cursor, true)
	require.Equal(t, []string{"earlier session", "earlier state"}, second)
	require.NotNil(t, next)
	third, end := read(*next, false)
	require.Equal(t, []string{"lower ID"}, third)
	require.NotNil(t, end, "every nonempty page names its last row; hasMore decides whether to continue")
	// The row after the last one: nothing, and no cursor on an empty page.
	empty, none := read(*end, false)
	require.Empty(t, empty)
	require.Nil(t, none)
	// Another tenant, another device or another range, and a value that is no cursor, are refused.
	refused := func(ctx context.Context, c map[string]interface{}, after string) {
		t.Helper()
		resp := schema.Exec(ctx, doc, "", map[string]interface{}{"criteria": c, "after": after})
		require.NotEmpty(t, resp.Errors)
		require.Contains(t, resp.Errors[0].Message, "invalid after cursor")
	}
	with := func(k string, v interface{}) map[string]interface{} {
		out := map[string]interface{}{}
		for key, val := range criteria {
			out[key] = val
		}
		out[k] = v
		return out
	}
	refused(cursorContext(api, "B"), criteria, *cursor)
	refused(ctx, with("deviceToken", "another-device"), *cursor)
	refused(ctx, with("endTime", "2026-01-01T00:09:00Z"), *cursor)
	refused(ctx, criteria, "broken")
}
