// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/fleetseries"
	"github.com/devicechain-io/dc-event-management/test"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/comparison"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

type comparisonFixture struct {
	*SchemaResolver
	claims *auth.Claims
	db     *rdb.RdbManager
	req    comparison.WindowsRequest
}

func comparisonRead(t *testing.T, size int) *comparisonFixture {
	claims := &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.DeviceRead)}}
	claims.Subject = "update-management"
	f := &comparisonFixture{&SchemaResolver{ComparisonDays: new(int)}, claims, test.MemoryHistory(t), comparison.WindowsRequest{
		Window: comparison.Window{Start: time.Now().UTC().Truncate(comparison.IntervalLength).Add(-12 * time.Hour)},
		Metric: comparison.Metric{Name: "power", Unit: "kW", LoadMetric: "flow", LoadUnit: "L"},
	}}
	for i := 1; i <= size; i++ {
		f.req.Devices = append(f.req.Devices, comparison.WindowDevice{
			Product: "sample", Shift: "day",
			Pin: comparison.Pin{
				Tenant: comparison.Tenant{ID: "sample", Known: true}, Token: fmt.Sprintf("meter-%d", i),
				DeviceID: uint64(i), Incarnation: uint64(i), GenerationKnown: true,
			},
		})
	}
	return f
}

func (f *comparisonFixture) run(t *testing.T) ([]comparison.Observation, string) {
	t.Helper()
	ctx := auth.WithClaims(core.WithTenant(t.Context(), "sample"), f.claims)
	ctx = context.WithValue(ctx, gqlcore.ContextRdbKey, f.db)
	schema := gqlcore.MustParseSchema(SchemaContent, f.SchemaResolver)
	raw, err := json.Marshal(f.req)
	require.NoError(t, err)
	res := schema.Exec(ctx, `query($r: String!) { comparisonWindows(request: $r) }`, "", map[string]any{"r": string(raw)})
	if len(res.Errors) > 0 {
		require.JSONEq(t, "null", string(res.Data))
		e := res.Errors[0]
		if strings.Contains(e.Message, "busy") || strings.Contains(e.Message, "not sealed") {
			require.Contains(t, []any{"COMPARISON_BUSY", "COMPARISON_NOT_SEALED"}, e.Extensions["code"])
			require.Positive(t, e.Extensions["retryAfterSeconds"])
		}
		return nil, e.Message
	}
	var reply struct{ ComparisonWindows string }
	require.NoError(t, json.Unmarshal(res.Data, &reply))
	var observations []comparison.Observation
	require.NoError(t, json.Unmarshal([]byte(reply.ComparisonWindows), &observations))
	return observations, ""
}

func TestComparisonPersonRefused(t *testing.T) {
	f := comparisonRead(t, 1)
	// Even a person with the service's name and both read rights.
	f.claims.TokenType = auth.TokenTypeAccess
	f.claims.Tenant, f.claims.Username, f.claims.SessionID = "sample", f.claims.Subject, "fixture"
	f.claims.Authorities = append(f.claims.Authorities, string(auth.EventRead))
	_, refusal := f.run(t)
	require.Equal(t, auth.ErrForbidden.Error(), refusal)
}

func TestComparisonCaller(t *testing.T) {
	f := comparisonRead(t, 1)
	for _, mutate := range []func(*auth.Claims){
		func(c *auth.Claims) { c.Subject = "automation" },
		func(c *auth.Claims) { c.Authorities = nil },
		func(c *auth.Claims) { c.Tenant = "other" },
		func(c *auth.Claims) { c.ScopeAnchors = []string{"customer:sample"} },
	} {
		claims := *f.claims
		mutate(f.claims)
		_, refusal := f.run(t)
		require.NotEmpty(t, refusal)
		*f.claims = claims
	}
	f.ComparisonDays = nil
	_, refusal := f.run(t)
	require.Equal(t, auth.ErrForbidden.Error(), refusal)
}

func TestComparisonForeignRoster(t *testing.T) {
	f := comparisonRead(t, 2)
	for i := range f.req.Devices {
		f.req.Devices[i].Tenant.ID = "other"
		_, refusal := f.run(t)
		require.Equal(t, errWindow.Error(), refusal)
	}
}

func TestComparisonBudgets(t *testing.T) {
	f := comparisonRead(t, comparison.MaxDevices+1)
	_, refusal := f.run(t)
	require.Contains(t, refusal, "comparison devices")
	f.req.Devices = f.req.Devices[:comparison.MaxDevices]
	got, refusal := f.run(t)
	require.Empty(t, refusal)
	require.Len(t, got, 120)
	for i, observation := range got {
		require.Equal(t, f.req.Devices[i].Pin, observation.Pin)
		require.True(t, observation.Silent)
		require.Equal(t, got[0].SealedAt, observation.SealedAt)
	}
	f.req.Devices[0].Product = strings.Repeat("x", maxWindowRequest)
	_, refusal = f.run(t)
	require.Contains(t, refusal, "request bytes")
}

func TestComparisonBusy(t *testing.T) {
	f := comparisonRead(t, 1)
	f.comparisonReads.Store("sample", true)
	_, refusal := f.run(t)
	require.Contains(t, refusal, "busy")
	f.comparisonReads.Delete("sample")
	f.comparisonReads.Store("other", true)
	_, refusal = f.run(t)
	require.Empty(t, refusal)
}

func TestComparisonSealAndRetention(t *testing.T) {
	f := comparisonRead(t, 1)
	original := f.req.Window.Start
	f.req.Window.Start = original.Add(12 * time.Hour)
	_, refusal := f.run(t)
	require.Contains(t, refusal, f.req.Window.SealAfter().Format(time.RFC3339))
	f.req.Window.Start = original.Add(-24 * time.Hour)
	for _, days := range []int{1, -1, 2} {
		*f.ComparisonDays = days
		_, refusal := f.run(t)
		if days == 2 {
			require.Empty(t, refusal)
		} else {
			require.Equal(t, errWindow.Error(), refusal)
		}
	}
}

func TestComparisonReducesEveryDevice(t *testing.T) {
	f := comparisonRead(t, 3)
	db := f.db.Database.WithContext(core.WithSystemContext(t.Context()))
	for i := 0; i < 96; i++ {
		at := f.req.Window.Start.Add(time.Duration(i) * comparison.IntervalLength)
		require.NoError(t, db.Exec(`INSERT INTO measurement_events (tenant_id, device_token, event_id, payload_id,
			occurred_time, event_type, name, unit, data_type, value) VALUES
			('sample', 'meter-1', ?, ?, ?, 1, 'power', 'kW', 'INT', 5),
			('sample', 'meter-1', ?, ?, ?, 1, 'flow', 'L', 'INT', 2),
			('sample', 'meter-2', ?, ?, ?, 1, 'flow', 'L', 'INT', 2)`,
			[]byte{1}, []byte{1}, at, []byte{2}, []byte{2}, at, []byte{3}, []byte{3}, at).Error)
	}
	got, refusal := f.run(t)
	require.Empty(t, refusal)
	require.Len(t, got, 3)
	require.True(t, got[0].Verified)
	require.EqualValues(t, 5, got[0].Value)
	require.EqualValues(t, 2, got[0].Load)
	require.True(t, got[1].Incomplete)
	require.True(t, got[2].Silent)
}

func TestComparisonPartialScanRefused(t *testing.T) {
	f := comparisonRead(t, 2)
	db := f.db.Database.WithContext(core.WithSystemContext(t.Context()))
	// The reader sees real evidence before candidate 250,001. Neither a
	// reduced prefix nor a silent answer for the next device is safe.
	require.NoError(t, db.Exec(`WITH RECURSIVE n(i) AS (VALUES (1) UNION ALL SELECT i+1 FROM n WHERE i < ?)
		INSERT INTO measurement_events (tenant_id, device_token, event_id, payload_id, occurred_time,
			event_type, name, unit, data_type, value)
		SELECT 'sample', 'meter-1', CAST(i AS blob), CAST(i AS blob), ?, 1, 'power', 'kW', 'INT', 1 FROM n`,
		fleetseries.MaxReadings+1, f.req.Window.Start).Error)
	got, refusal := f.run(t)
	require.Contains(t, refusal, "candidate")
	require.Nil(t, got)
}
