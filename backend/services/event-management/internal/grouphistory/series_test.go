// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package grouphistory_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/graphql"
	"github.com/devicechain-io/dc-event-management/internal/grouphistory"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

const seriesQuery = `query FleetHistory($from:String!, $to:String!, $age:Int!) {
	fleetMeasurementSeries(groupToken:"room", name:"power", unit:"kW", from:$from, to:$to, intervalSeconds:60, maxAgeSeconds:$age) {
		membership calculatedAt revisable emptyGroup
		points { expected count stale missing partial statistics { sum average min max } }
	}
}`

func TestFleetMeasurementSeries(t *testing.T) {
	const roster = `{"groupId":"1","epoch":"0001-01-01T00:00:00Z","version":2,"members":[{"token":"a","id":"1"},{"token":"b","id":"2"},{"token":"c","id":"3"}]}`
	var calls atomic.Int32
	var next atomic.Value
	next.Store(roster)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer pretend" {
			t.Error("missing caller")
		}
		body := roster
		if calls.Add(1) == 2 {
			body = next.Load().(string)
		}
		fmt.Fprintf(w, `{"data":{"fleetMeasurementRoster":%s}}`, body)
	}))
	defer peer.Close()
	u, err := url.Parse(peer.URL)
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	reader, err := grouphistory.NewReader(config.DeviceManagementConfiguration{Hostname: u.Hostname(), Port: uint32(port)})
	require.NoError(t, err)

	end := time.Now().UTC().Truncate(time.Minute).Add(-time.Minute)
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}, &model.EntityDeletionWatermark{}, &model.DeviceTokenHolder{}))
	require.NoError(t, db.Exec(`CREATE TABLE measurement_events (tenant_id text, device_token text, event_id blob,
		payload_id blob, occurred_time datetime, name text, unit text, data_type text, value real, text_value text)`).Error)
	for i, token := range []string{"a", "b"} {
		require.NoError(t, db.Exec("INSERT INTO measurement_events VALUES ('sample', ?, ?, ?, ?, 'power', 'kW', 'DOUBLE', ?, NULL)",
			token, []byte{byte(i)}, []byte{byte(i)}, end, 2+i*4).Error)
	}
	service := &grouphistory.Service{Reader: reader, Database: &rdb.RdbManager{Database: db}, Tenants: []string{"sample"}}
	root := &graphql.SchemaResolver{}
	schema := gqlcore.MustParseSchema(graphql.SchemaContent, root)
	claims := &auth.Claims{Tenant: "sample", Username: "viewer", TokenType: auth.TokenTypeAccess, SessionID: "sample-session",
		Authorities: []string{string(auth.EventRead), string(auth.DeviceRead)}}
	claims.Subject = claims.Username
	ctx := auth.WithBearer(auth.WithClaims(core.WithTenant(t.Context(), "sample"), claims), "pretend")
	vars := map[string]any{"from": end.Add(-time.Minute).Format(time.RFC3339), "to": end.Format(time.RFC3339), "age": 60}
	refused := func() {
		t.Helper()
		resp := schema.Exec(ctx, seriesQuery, "", vars)
		require.NotEmpty(t, resp.Errors)
		require.JSONEq(t, `{"fleetMeasurementSeries":null}`, string(resp.Data))
	}

	t.Run("before any read", func(t *testing.T) {
		refused()
		root.History = service
		service.Tenants = nil
		refused()
		service.Tenants = []string{"sample"}
		claims.ScopeAnchors = []string{"customer:sample"}
		refused()
		claims.ScopeAnchors = nil
		claims.TokenType = auth.TokenTypeService
		refused()
		claims.TokenType = auth.TokenTypeAccess
		for _, age := range []int{0, 901} {
			vars["age"] = age
			refused()
		}
		vars["age"] = 60
		for _, minutes := range []int{121, 1441} {
			vars["from"] = end.Add(-time.Duration(minutes) * time.Minute).Format(time.RFC3339)
			refused()
		}
		vars["from"] = end.Add(-time.Minute).Format(time.RFC3339)
		require.Zero(t, calls.Load())
	})
	// The Console uses this exact wire message to offer the widget.
	t.Run("Console availability probe", func(t *testing.T) {
		const probe = `{ fleetMeasurementSeries(groupToken:"", name:"", unit:"",
			from:"1970-01-01T00:00:00.000Z", to:"1970-01-01T00:00:00.000Z",
			intervalSeconds:60, maxAgeSeconds:60) { calculatedAt } }`
		resp := schema.Exec(ctx, probe, "", nil)
		require.Len(t, resp.Errors, 1)
		require.Equal(t, "invalid roster size, measurement name or unit", resp.Errors[0].Message)
		require.JSONEq(t, `{"fleetMeasurementSeries":null}`, string(resp.Data))
		require.Zero(t, calls.Load())
	})
	claims.ActingAsSuperuser = true
	reply := schema.Exec(ctx, seriesQuery, "", vars)
	require.Empty(t, reply.Errors)
	require.Contains(t, string(reply.Data), "members as of today")
	require.Contains(t, string(reply.Data), `"points":[{"expected":3,"count":2,"stale":0,"missing":1,"partial":true,"statistics":{"sum":8,"average":4,"min":2,"max":6}}]`)
	require.Equal(t, int32(2), calls.Load())
	for change, replacement := range map[string]string{
		`"groupId":"1"`: `"groupId":"2"`, `"version":2`: `"version":3`, `"id":"1"`: `"id":"4"`,
		`"token":"a"`: `"token":"d"`, `"epoch":"0001`: `"epoch":"2026`,
	} {
		calls.Store(0)
		next.Store(strings.Replace(roster, change, replacement, 1))
		refused()
		require.Equal(t, int32(2), calls.Load())
	}
}
