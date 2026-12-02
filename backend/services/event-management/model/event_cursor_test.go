// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	emgraphql "github.com/devicechain-io/dc-event-management/graphql"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type cursorPage struct {
	Results    []struct{ ID string }
	EndCursor  *string
	Pagination struct {
		TotalRecords       *int32
		HasMore            bool
		PageStart, PageEnd int32
	}
}

func cursorFixture(t *testing.T) (*model.Api, *gql.Schema, map[string]interface{}) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.Event{}, &model.EntityDeletionWatermark{}))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	// Equal times straddle the first page boundary. Both tenants deliberately have
	// identical keys, so a boundary lookup alone cannot replace tenant validation.
	for _, tenant := range []string{"A", "B"} {
		for _, row := range []struct{ id, minute int }{{60, 6}, {50, 5}, {40, 5}, {30, 5}, {20, 4}, {10, 3}} {
			insertCursorEvent(t, api, tenant, byte(row.id), time.Date(2026, 1, 1, 0, row.minute, 0, 123000, time.UTC))
		}
	}
	return api, gql.MustParseSchema(emgraphql.SchemaContent, &emgraphql.SchemaResolver{}), map[string]interface{}{
		"pageNumber": int32(1), "pageSize": int32(2), "deviceToken": "device",
		"endTime": "2026-01-01T00:10:00Z",
	}
}

func cursorContext(api *model.Api, tenant string) context.Context {
	ctx := core.WithTenant(context.Background(), tenant)
	ctx = auth.WithClaims(ctx, &auth.Claims{
		Tenant: tenant, Username: "cursor-test", TokenType: auth.TokenTypeAccess,
		Authorities: []string{string(auth.EventRead)},
	})
	return context.WithValue(ctx, gqlcore.ContextApiKey, api)
}

func insertCursorEvent(t *testing.T, api *model.Api, tenant string, id byte, at time.Time) {
	t.Helper()
	require.NoError(t, api.RDB.DB(core.WithTenant(context.Background(), tenant)).Create(&model.Event{
		EventId: []byte{id}, DeviceToken: "device", OccurredTime: at, Source: "cursor-test",
	}).Error)
}

func readCursorPage(t *testing.T, schema *gql.Schema, ctx context.Context, criteria map[string]interface{}, after *string) cursorPage {
	t.Helper()
	var continuation interface{}
	if after != nil {
		continuation = *after
	}
	resp := schema.Exec(ctx, `query($criteria: EventSearchCriteria!, $after: String) {
		events(criteria: $criteria, after: $after) {
			endCursor results { id } pagination { totalRecords hasMore pageStart pageEnd }
		}
	}`, "", map[string]interface{}{"criteria": criteria, "after": continuation})
	require.Empty(t, resp.Errors)
	var data struct{ Events cursorPage }
	require.NoError(t, json.Unmarshal(resp.Data, &data))
	return data.Events
}

func pageIDs(p cursorPage) []string {
	ids := make([]string, 0, len(p.Results))
	for _, r := range p.Results {
		ids = append(ids, r.ID)
	}
	return ids
}

func TestEventsCursorDelayedInsert(t *testing.T) {
	for _, includeTotal := range []bool{true, false} {
		t.Run(map[bool]string{true: "counted", false: "count-free"}[includeTotal], func(t *testing.T) {
			api, schema, criteria := cursorFixture(t)
			criteria["includeTotal"] = includeTotal
			ctx := cursorContext(api, "A")
			first := readCursorPage(t, schema, ctx, criteria, nil)
			require.Equal(t, []string{"3c", "32"}, pageIDs(first))
			require.NotNil(t, first.EndCursor)
			insertCursorEvent(t, api, "A", 55, time.Date(2026, 1, 1, 0, 5, 30, 0, time.UTC))
			// A cursor continues by key even if the legacy page number is supplied.
			criteria["pageNumber"] = int32(99)
			seen := pageIDs(first)
			after := first.EndCursor
			require.True(t, first.Pagination.HasMore)
			require.EqualValues(t, 1, first.Pagination.PageStart)
			require.EqualValues(t, 2, first.Pagination.PageEnd)
			wantPages := [][]string{{"28", "1e"}, {"14", "0a"}}
			for i := 0; i < 4; i++ {
				page := readCursorPage(t, schema, ctx, criteria, after)
				// Each page is exactly one page size: the lookahead row must not leak.
				require.Equal(t, wantPages[i], pageIDs(page), "page %d", i+1)
				require.Equal(t, i == 0, page.Pagination.HasMore, "page %d hasMore", i+1)
				require.EqualValues(t, 1, page.Pagination.PageStart)
				require.EqualValues(t, 2, page.Pagination.PageEnd)
				for _, id := range pageIDs(page) {
					require.NotContains(t, seen, id, "cursor continuation repeated an ID")
					seen = append(seen, id)
				}
				if includeTotal {
					require.NotNil(t, page.Pagination.TotalRecords)
					require.EqualValues(t, 7, *page.Pagination.TotalRecords)
				} else {
					require.Nil(t, page.Pagination.TotalRecords)
				}
				require.NotNil(t, page.EndCursor)
				after = page.EndCursor
				if !page.Pagination.HasMore {
					break
				}
			}
			require.Equal(t, []string{"3c", "32", "28", "1e", "14", "0a"}, seen, "every original remaining row must be reachable")
			empty := readCursorPage(t, schema, ctx, criteria, after)
			require.Empty(t, empty.Results)
			require.Nil(t, empty.EndCursor)
			require.False(t, empty.Pagination.HasMore)
		})
	}
}

func TestEventsOffsetDelayedInsertStillRepeats(t *testing.T) {
	api, schema, criteria := cursorFixture(t)
	ctx := cursorContext(api, "A")
	doc := `query($criteria: EventSearchCriteria!) { events(criteria: $criteria) { results { id } } }`
	read := func() cursorPage {
		resp := schema.Exec(ctx, doc, "", map[string]interface{}{"criteria": criteria})
		require.Empty(t, resp.Errors)
		var data struct{ Events cursorPage }
		require.NoError(t, json.Unmarshal(resp.Data, &data))
		return data.Events
	}
	first := read()
	require.Equal(t, []string{"3c", "32"}, pageIDs(first))
	insertCursorEvent(t, api, "A", 55, time.Date(2026, 1, 1, 0, 5, 30, 0, time.UTC))
	criteria["pageNumber"] = int32(2)
	second := read()
	require.Equal(t, []string{"32", "28"}, pageIDs(second))
	require.Equal(t, first.Results[1].ID, second.Results[0].ID)
}

func TestEventsCursorRefusesOtherTenantAndMalformed(t *testing.T) {
	api, schema, criteria := cursorFixture(t)
	ctxA := cursorContext(api, "A")
	first := readCursorPage(t, schema, ctxA, criteria, nil)
	require.NotNil(t, first.EndCursor)
	doc := `query($criteria: EventSearchCriteria!, $after: String) {
		events(criteria: $criteria, after: $after) { results { id } }
	}`
	// Keep the outer encoding well formed while forging a nonexistent boundary.
	encoded, err := base64.RawURLEncoding.DecodeString(*first.EndCursor)
	require.NoError(t, err)
	forged := bytes.Replace(encoded, []byte(`"eventId":"Mg=="`), []byte(`"eventId":"Zm9yZ2Vk"`), 1)
	require.NotEqual(t, encoded, forged)
	for _, tc := range []struct{ name, tenant, cursor string }{
		{"tenant", "B", *first.EndCursor},
		{"malformed", "A", "not-a-cursor"},
		{"empty", "A", ""},
		{"truncated", "A", (*first.EndCursor)[:len(*first.EndCursor)/2]},
		{"nonexistent boundary", "A", base64.RawURLEncoding.EncodeToString(forged)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := schema.Exec(cursorContext(api, tc.tenant), doc, "", map[string]interface{}{
				"criteria": criteria, "after": tc.cursor,
			})
			require.NotEmpty(t, resp.Errors)
			require.Contains(t, resp.Errors[0].Message, "invalid after cursor")
		})
	}
	criteria["deviceToken"] = "another-device"
	resp := schema.Exec(ctxA, doc, "", map[string]interface{}{"criteria": criteria, "after": *first.EndCursor})
	require.NotEmpty(t, resp.Errors)
	require.Contains(t, resp.Errors[0].Message, "invalid after cursor")
}
