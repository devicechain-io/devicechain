// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const alarmCursorDoc = `query($criteria: AlarmSearchCriteria!, $after: String!) {
	alarms(criteria: $criteria, after: $after) {
		results { token } endCursor pagination { totalRecords hasMore }
	}
}`

type alarmCursorRead struct {
	Tokens    []string
	EndCursor *string
	HasMore   bool
	Total     int
}

// readAlarmCursor reads one cursor page. The shared criteria carry a wrong
// pageNumber on purpose: a continuation ignores it.
func readAlarmCursor(t *testing.T, ctx context.Context, schema *gql.Schema, criteria map[string]any, after string) alarmCursorRead {
	t.Helper()
	resp := schema.Exec(ctx, alarmCursorDoc, "", map[string]any{"criteria": criteria, "after": after})
	require.Empty(t, resp.Errors)
	var data struct {
		Alarms struct {
			Results    []struct{ Token string }
			EndCursor  *string
			Pagination struct {
				TotalRecords int
				HasMore      *bool
			}
		}
	}
	require.NoError(t, json.Unmarshal(resp.Data, &data))
	require.NotNil(t, data.Alarms.Pagination.HasMore, "cursor-mode hasMore must be a JSON boolean")
	out := alarmCursorRead{EndCursor: data.Alarms.EndCursor, HasMore: *data.Alarms.Pagination.HasMore, Total: data.Alarms.Pagination.TotalRecords}
	for _, row := range data.Alarms.Results {
		out.Tokens = append(out.Tokens, row.Token)
	}
	return out
}

func alarmCursorSetup(t *testing.T) (context.Context, *gql.Schema, *model.Api, func(string, time.Time)) {
	t.Helper()
	ctx, schema, api := dispositionWireCtx(t, auth.AlarmRead)
	setRaised := func(token string, raised time.Time) {
		t.Helper()
		require.NoError(t, api.RDB.DB(ctx).Model(&model.Alarm{}).Where("token = ?", token).Update("raised_time", raised).Error)
	}
	return ctx, schema, api, setRaised
}

var alarmCursorCriteria = map[string]any{"pageNumber": int32(99), "pageSize": int32(2)}

// Tied timestamps, an insert between pages, and a boundary alarm that is raised
// again between pages (its key moves) all leave the continuation intact.
func TestAlarmCursorSurvivesReraiseOfBoundary(t *testing.T) {
	ctx, schema, api, setRaised := alarmCursorSetup(t)
	at := time.Date(2026, 11, 2, 8, 32, 0, 250000000, time.UTC)
	setRaised("alarm-02", at) // tied with alarm-03; the ID breaks the tie
	setRaised("alarm-01", at)

	first := readAlarmCursor(t, ctx, schema, alarmCursorCriteria, "")
	require.Equal(t, []string{"alarm-03", "alarm-02"}, first.Tokens)
	require.True(t, first.HasMore)
	require.Equal(t, 3, first.Total)
	require.NotNil(t, first.EndCursor)

	setRaised("alarm-02", at.Add(time.Minute)) // the boundary alarm is raised again
	newAlarm := &model.Alarm{OriginatorType: "device", OriginatorId: 1, AlarmKey: "new", RaisedTime: at.Add(2 * time.Minute)}
	newAlarm.Token = "new"
	require.NoError(t, api.RDB.DB(ctx).Create(newAlarm).Error)

	last := readAlarmCursor(t, ctx, schema, alarmCursorCriteria, *first.EndCursor)
	require.Equal(t, []string{"alarm-01"}, last.Tokens, "the saved position, not the moved row, decides where the page starts")
	require.False(t, last.HasMore)
	require.NotNil(t, last.EndCursor, "every nonempty page names its last row; hasMore decides whether to continue")

	// A walk from the start after those changes never repeats a row.
	seen := map[string]bool{}
	after := ""
	for i := 0; i < 5; i++ {
		page := readAlarmCursor(t, ctx, schema, alarmCursorCriteria, after)
		for _, token := range page.Tokens {
			require.False(t, seen[token], "%s repeated", token)
			seen[token] = true
		}
		if !page.HasMore {
			break
		}
		after = *page.EndCursor
	}
	require.Len(t, seen, 4)
}

// An empty page has no cursor.
func TestAlarmCursorEmptyPageHasNoEndCursor(t *testing.T) {
	ctx, schema, _, _ := alarmCursorSetup(t)
	empty := readAlarmCursor(t, ctx, schema, map[string]any{"pageNumber": int32(1), "pageSize": int32(2), "severity": "MINOR"}, "")
	require.Empty(t, empty.Tokens)
	require.Nil(t, empty.EndCursor)
	require.False(t, empty.HasMore)
}

func TestAlarmCursorRefusesAnotherTenantOrFilter(t *testing.T) {
	ctx, schema, _, _ := alarmCursorSetup(t)
	first := readAlarmCursor(t, ctx, schema, alarmCursorCriteria, "")
	require.NotNil(t, first.EndCursor)

	with := func(extra map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range alarmCursorCriteria {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	for name, c := range map[string]struct {
		ctx      context.Context
		criteria map[string]any
		after    string
	}{
		"another tenant":  {core.WithTenant(ctx, "other"), alarmCursorCriteria, *first.EndCursor},
		"another filter":  {ctx, with(map[string]any{"severity": "MINOR"}), *first.EndCursor},
		"another range":   {ctx, with(map[string]any{"startTime": "2026-11-02T08:31:00Z"}), *first.EndCursor},
		"not a cursor":    {ctx, alarmCursorCriteria, "broken"},
		"oversized value": {ctx, alarmCursorCriteria, strings.Repeat("A", 4096)},
	} {
		resp := schema.Exec(c.ctx, alarmCursorDoc, "", map[string]any{"criteria": c.criteria, "after": c.after})
		require.NotEmpty(t, resp.Errors, name)
		require.Contains(t, resp.Errors[0].Message, "invalid after cursor", name)
	}
	// The same filters still continue: a refusal is about the binding, not the cursor.
	require.Equal(t, []string{"alarm-01"}, readAlarmCursor(t, ctx, schema, with(map[string]any{"pageNumber": int32(1)}), *first.EndCursor).Tokens)
}

func TestAlarmCursorUnknownFilterIsEmptyAndStillValidates(t *testing.T) {
	ctx, schema, api, _ := alarmCursorSetup(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.Device{}))
	first := readAlarmCursor(t, ctx, schema, alarmCursorCriteria, "")
	require.NotNil(t, first.EndCursor)
	for name, facet := range map[string]map[string]any{
		"originator":  {"originatorType": "device", "originatorToken": "unknown"},
		"device type": {"deviceType": "unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			criteria := maps.Clone(alarmCursorCriteria)
			maps.Copy(criteria, facet)
			variables := map[string]any{"criteria": criteria, "after": ""}
			t.Run("empty page", func(t *testing.T) {
				resp := schema.Exec(ctx, alarmCursorDoc, "", variables)
				require.Empty(t, resp.Errors)
				require.JSONEq(t, `{"alarms":{"results":[],"endCursor":null,"pagination":{"totalRecords":0,"hasMore":false}}}`, string(resp.Data))
			})
			for _, after := range []string{*first.EndCursor, strings.Repeat("A", 4096)} {
				variables["after"] = after
				resp := schema.Exec(ctx, alarmCursorDoc, "", variables)
				require.NotEmpty(t, resp.Errors)
				require.Contains(t, resp.Errors[0].Message, "invalid after cursor")
			}
		})
	}
}

func TestAlarmCursorBindsEffectiveScope(t *testing.T) {
	ctx, schema, _, _ := alarmCursorSetup(t)
	first := readAlarmCursor(t, ctx, schema, alarmCursorCriteria, "")
	require.NotNil(t, first.EndCursor)
	// An empty effective scope still differs from tenant-wide access and can be exercised
	// on SQLite without the Postgres alarm anchor-array operator.
	scoped := auth.WithClaims(ctx, &auth.Claims{Authorities: []string{string(auth.AlarmRead)}, ScopeAnchors: []string{}})
	resp := schema.Exec(scoped, alarmCursorDoc, "", map[string]any{"criteria": alarmCursorCriteria, "after": *first.EndCursor})
	require.NotEmpty(t, resp.Errors)
	require.Contains(t, resp.Errors[0].Message, "invalid after cursor")
}

func TestAlarmCursorBindsOriginatorIncarnation(t *testing.T) {
	ctx, schema, api, _ := alarmCursorSetup(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.Device{}, &model.DeviceESIM{}))
	device := &model.Device{}
	device.Token = "pump"
	require.NoError(t, db.Create(device).Error)
	require.NoError(t, db.Model(&model.Alarm{}).Where("originator_id = ?", 1).Update("originator_id", device.ID).Error)
	criteria := maps.Clone(alarmCursorCriteria)
	criteria["originatorType"], criteria["originatorToken"] = "device", device.Token
	first := readAlarmCursor(t, ctx, schema, criteria, "")
	require.NotNil(t, first.EndCursor)
	require.Equal(t, []string{"alarm-01"}, readAlarmCursor(t, ctx, schema, criteria, *first.EndCursor).Tokens)

	require.NoError(t, db.Delete(device).Error)
	recreated := &model.Device{}
	recreated.Token = device.Token
	require.NoError(t, db.Create(recreated).Error)
	require.NotEqual(t, device.ID, recreated.ID)
	resp := schema.Exec(ctx, alarmCursorDoc, "", map[string]any{"criteria": criteria, "after": *first.EndCursor})
	require.NotEmpty(t, resp.Errors)
	require.Contains(t, resp.Errors[0].Message, "invalid after cursor")
}

func TestAlarmCursorCountsOnlyWhenTotalSelected(t *testing.T) {
	ctx, schema, api, _ := alarmCursorSetup(t)
	counts := 0
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:count_alarms", func(db *gorm.DB) {
		if _, ok := db.Statement.Dest.(*int64); ok && db.Statement.Table == "alarms" {
			counts++
		}
	}))
	vars := map[string]any{"criteria": alarmCursorCriteria, "after": ""}
	doc := strings.Replace(alarmCursorDoc, "totalRecords ", "", 1)
	resp := schema.Exec(ctx, doc, "", vars)
	require.Empty(t, resp.Errors)
	require.Zero(t, counts, "a cursor page without totalRecords must skip COUNT")
	doc = strings.Replace(alarmCursorDoc, "totalRecords hasMore", "hasMore ...Totals", 1) +
		"fragment Totals on SearchResultsPagination { matching: totalRecords }"
	resp = schema.Exec(ctx, doc, "", vars)
	require.Empty(t, resp.Errors)
	require.Contains(t, string(resp.Data), `"matching":3`)
	require.Equal(t, 1, counts)
}

// Without after the read is the page-number read, unchanged: no end cursor, no hasMore.
func TestAlarmOffsetReadIsUnchangedWithoutAfter(t *testing.T) {
	ctx, schema, _, _ := alarmCursorSetup(t)
	resp := schema.Exec(ctx, `query($criteria: AlarmSearchCriteria!) {
		alarms(criteria: $criteria) { results { token } endCursor pagination { pageStart pageEnd totalRecords hasMore } }
	}`, "", map[string]any{"criteria": map[string]any{"pageNumber": int32(2), "pageSize": int32(2)}})
	require.Empty(t, resp.Errors)
	require.JSONEq(t, `{"alarms":{"results":[{"token":"alarm-01"}],"endCursor":null,
		"pagination":{"pageStart":3,"pageEnd":3,"totalRecords":3,"hasMore":null}}}`, string(resp.Data))
}
