// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Integration tests for the page of one device's events (seekDeviceEvents), against a real
// TimescaleDB. Run as postgres_integration_test.go describes.
package model

import (
	"context"
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// plainDevicePage returns the page statement as it is without seekDeviceEvents: the negative
// control of every check on what a device's page reads.
func plainDevicePage(t *testing.T, mgr *rdb.RdbManager, counter *rdbtest.StatementCounter, ctx context.Context,
	criteria EventSearchCriteria) string {
	t.Helper()
	counter.Reset()
	db, _ := mgr.ListPageOf(ctx, &Event{}, commonEventFilters(criteria), criteria.Pagination)
	require.NoError(t, db.Find(&[]Event{}).Error)
	return capture(t, counter, "ORDER BY")
}

// TestIntegrationQuietDevicePageReadsOnlyItsRows: a tenant with one busy device and one that
// sent five events long ago. The quiet device's page visits its five rows, planned for these
// values and planned generically (as the service's cached statement is after five runs). The
// check is on rows visited, never on time.
func TestIntegrationQuietDevicePageReadsOnlyItsRows(t *testing.T) {
	inst := freshInstance(t, "itquietpage")
	mgr := newPostgresManager(t, inst)
	sys := systemDB(mgr)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	const busyRows = 40_000
	require.NoError(t, sys.Exec(`INSERT INTO "event-management".events
		(tenant_id, event_id, device_token, event_type, occurred_time, source)
		SELECT 'acme', sha256(convert_to(d || g::text, 'UTF8')), d,
		       CASE WHEN g % 5 = 4 THEN ?::bigint ELSE ?::bigint END,
		       ?::timestamptz + g * interval '1 minute' + CASE WHEN d = 'busy' THEN interval '1 day' ELSE interval '0' END, 'mqtt'
		FROM (SELECT 'busy' AS d, g FROM generate_series(1, ?::int) g
		      UNION ALL SELECT 'quiet', g FROM generate_series(0, 4) g) s`,
		int(eventtype.Alert), int(eventtype.Measurement), start, busyRows).Error)
	require.NoError(t, sys.Exec(`ANALYZE "event-management".events`).Error)

	counter := rdbtest.NewStatementCounter(`"event-management"`)
	counter.Record(true)
	mgr.Database = mgr.Database.Session(&gorm.Session{Logger: counter})
	api := NewApi(mgr)
	ctx := core.WithTenant(context.Background(), "acme")
	conn := connectInstance(t, inst)
	quiet := "quiet"

	visited := func(sql string) (custom, generic int64) {
		removed, rows := sumRemoved(explainAnalyzeEvents(t, sys, nil, sql))
		gRemoved, gRows := sumRemoved(walkAnalyzedPlan(t, explainGeneric(t, conn, sql, quiet, "acme")))
		return removed + rows, gRemoved + gRows
	}
	var worst int64
	for name, types := range map[string][]eventtype.EventType{"any type": nil, "one type": {eventtype.Alert}} {
		criteria := EventSearchCriteria{Pagination: rdb.Pagination{PageNumber: 1, PageSize: 5}, DeviceToken: &quiet, EventTypes: types}
		counter.Reset()
		res, err := api.Events(ctx, criteria)
		require.NoError(t, err)
		require.NotEmpty(t, res.Results)
		custom, generic := visited(capture(t, counter, "ORDER BY"))
		assert.EqualValuesf(t, 5, custom, "%s: rows visited", name)
		assert.EqualValuesf(t, 5, generic, "%s: rows visited, generic plan", name)

		custom, generic = visited(plainDevicePage(t, mgr, counter, ctx, criteria))
		worst = max(worst, custom, generic)
	}
	assert.GreaterOrEqual(t, worst, int64(busyRows), "control: the plain page visits every newer event of the tenant")
}

// TestIntegrationDevicePagesKeepTheTotalOrder: seven events share every instant, so page ends
// fall inside a tie. Every page size, by offset, without a total and by cursor, for unscoped
// and scoped callers, with and without filters, must cut the same (occurred_time, event_id)
// order. A page that dropped part of the last tie would return other rows here.
func TestIntegrationDevicePagesKeepTheTotalOrder(t *testing.T) {
	mgr := newPostgresManager(t, freshInstance(t, "itpageorder"))
	sys := systemDB(mgr)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, sys.Exec(`INSERT INTO "event-management".events
		(tenant_id, event_id, device_token, event_type, occurred_time, source)
		SELECT tn, sha256(convert_to(tn || d || g::text, 'UTF8')), d,
		       CASE WHEN g % 3 = 0 THEN ?::bigint ELSE ?::bigint END, ?::timestamptz + (g / 7) * interval '20 hours', 'mqtt'
		FROM unnest(ARRAY['acme', 'globex']) tn, unnest(ARRAY['dev-a', 'dev-b']) d, generate_series(0, 139) g`,
		int(eventtype.Alert), int(eventtype.Measurement), start).Error)
	require.NoError(t, sys.Exec(`INSERT INTO "event-management".event_anchors
		(tenant_id, event_id, device_token, event_type, occurred_time, anchor_type, anchor_token)
		SELECT tenant_id, event_id, device_token, event_type, occurred_time, a.kind, a.token
		FROM "event-management".events, (VALUES ('customer', 'north', 0), ('customer', 'south', 1), ('area', 'yard', 0)) a(kind, token, bit)
		WHERE get_bit(event_id, 0) = a.bit`).Error)

	api := NewApi(mgr)
	unscoped := core.WithTenant(context.Background(), "acme")
	scoped := auth.WithClaims(unscoped, &auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeAccess, ScopeAnchors: []string{"customer:north"}})
	device, area, yard, noTotal := "dev-a", "area", "yard", false
	from, to := start.Add(48*time.Hour), start.Add(15*24*time.Hour)

	ids := func(rows []Event) []string {
		out := make([]string, 0, len(rows))
		for _, r := range rows {
			out = append(out, hex.EncodeToString(r.EventId))
		}
		return out
	}
	for name, tc := range map[string]struct {
		ctx      context.Context
		criteria EventSearchCriteria
		where    string // the same filters, for the expected list
	}{
		"device":        {unscoped, EventSearchCriteria{}, "true"},
		"type":          {unscoped, EventSearchCriteria{EventTypes: []eventtype.EventType{eventtype.Alert}}, fmt.Sprintf("event_type = %d", int(eventtype.Alert))},
		"range":         {unscoped, EventSearchCriteria{StartTime: &from, EndTime: &to}, fmt.Sprintf("occurred_time BETWEEN '%s' AND '%s'", from.Format(time.RFC3339), to.Format(time.RFC3339))},
		"anchor":        {unscoped, EventSearchCriteria{AnchorType: &area, AnchorToken: &yard}, "get_bit(event_id, 0) = 0"},
		"scoped":        {scoped, EventSearchCriteria{}, "get_bit(event_id, 0) = 0"},
		"scoped anchor": {scoped, EventSearchCriteria{AnchorType: &area, AnchorToken: &yard}, "get_bit(event_id, 0) = 0"},
	} {
		t.Run(name, func(t *testing.T) {
			var want []string
			require.NoError(t, sys.Raw(`SELECT encode(event_id, 'hex') FROM "event-management".events
				WHERE tenant_id = 'acme' AND device_token = 'dev-a' AND `+tc.where+`
				ORDER BY occurred_time DESC, event_id DESC`).Scan(&want).Error)
			require.Greater(t, len(want), 20)
			for _, size := range []int{1, 3, 10, 200} {
				criteria := tc.criteria
				criteria.DeviceToken = &device
				criteria.Pagination = rdb.Pagination{PageNumber: 1, PageSize: int32(size)}
				var byOffset, byLookahead, byCursor []string
				for page := 1; (page-1)*size <= len(want); page++ {
					criteria.Pagination.PageNumber = int32(page)
					res, err := api.Events(tc.ctx, criteria)
					require.NoError(t, err)
					assert.EqualValues(t, len(want), res.Pagination.TotalRecords)
					byOffset = append(byOffset, ids(res.Results)...)

					blind := criteria
					blind.IncludeTotal = &noTotal
					res, err = api.Events(tc.ctx, blind)
					require.NoError(t, err)
					assert.Equal(t, page*size < len(want), *res.Pagination.HasMore)
					byLookahead = append(byLookahead, ids(res.Results)...)
				}
				criteria.Pagination.PageNumber = 1
				for {
					res, err := api.Events(tc.ctx, criteria)
					require.NoError(t, err)
					byCursor = append(byCursor, ids(res.Results)...)
					if !*res.Pagination.HasMore {
						break
					}
					criteria.After = res.EndCursor
				}
				assert.Equalf(t, want, byOffset, "page size %d, by offset", size)
				assert.Equalf(t, want, byLookahead, "page size %d, without a total", size)
				assert.Equalf(t, want, byCursor, "page size %d, by cursor", size)
			}
		})
	}
}
