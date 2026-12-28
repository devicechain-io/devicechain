// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/stretchr/testify/require"
)

const dashboardLookup = `query($criteria: DashboardSearchCriteria!) {
  dashboards(criteria: $criteria) { results { id token } pagination { totalRecords } }
}`

func checkDashboardPage(t *testing.T, ctx context.Context, criteria map[string]any, total int, tokens ...string) {
	t.Helper()
	res := exec(ctx, dashboardLookup, map[string]any{"criteria": criteria})
	require.Empty(t, res.Errors)
	var out struct {
		Dashboards struct {
			Results    []struct{ ID, Token string }
			Pagination struct{ TotalRecords int }
		}
	}
	require.NoError(t, json.Unmarshal(res.Data, &out))
	require.Equal(t, total, out.Dashboards.Pagination.TotalRecords)
	var got []string
	for _, row := range out.Dashboards.Results {
		got = append(got, row.ID+"="+row.Token)
	}
	require.Equal(t, tokens, got)
}

func TestDashboardIDsSharing(t *testing.T) {
	f := newShareFixture(t)
	f.dashboard(t, "acme-tenant", "customer", true, "acme")
	f.dashboard(t, "acme-tenant", "group", true, "group:north")
	f.dashboard(t, "acme-tenant", "private", true)
	f.dashboard(t, "other", "foreign", true, "acme")
	f.dashboard(t, "acme-tenant", "omitted", true, "acme")
	criteria := map[string]any{"pageNumber": 1, "pageSize": 10, "ids": []any{"1", "2", "3", "4", "999"}}
	checkDashboardPage(t, f.member("customer:acme"), criteria, 1, "1=customer")
	checkDashboardPage(t, f.member("group:north"), criteria, 1, "2=group")
	checkDashboardPage(t, f.member("customer:north"), criteria, 0)
	checkDashboardPage(t, f.author("acme-tenant"), criteria, 3, "3=private", "2=group", "1=customer")
}

func TestDashboardIDsPublication(t *testing.T) {
	f := newShareFixture(t)
	f.dashboard(t, "acme-tenant", "draft", false, "acme")
	f.dashboard(t, "acme-tenant", "live", true, "acme")
	criteria := map[string]any{"pageNumber": 1, "pageSize": 10, "ids": []any{"1", "2"}}
	checkDashboardPage(t, f.member("customer:acme"), criteria, 1, "2=live")
	checkDashboardPage(t, f.as("acme-tenant", nil, auth.DashboardRead), criteria, 1, "2=live")
	checkDashboardPage(t, f.author("acme-tenant"), criteria, 2, "2=live", "1=draft")
	delete(criteria, "ids")
	checkDashboardPage(t, f.as("acme-tenant", nil, auth.DashboardRead), criteria, 2, "2=live", "1=draft")
}

func TestDashboardIDsEmptyAndOmitted(t *testing.T) {
	f := newShareFixture(t)
	f.dashboard(t, "acme-tenant", "one", true)
	ctx := f.author("acme-tenant")
	criteria := map[string]any{"pageNumber": 1, "pageSize": 10}
	checkDashboardPage(t, ctx, criteria, 1, "1=one")
	criteria["ids"] = []any{}
	checkDashboardPage(t, ctx, criteria, 0)
}

func TestDashboardIDsBeforePaging(t *testing.T) {
	f := newShareFixture(t)
	for _, token := range []string{"match-a", "match-b", "other", "match-c"} {
		f.dashboard(t, "acme-tenant", token, true)
	}
	criteria := map[string]any{"pageNumber": 1, "pageSize": 1, "name": "match", "ids": []any{"1", "2", "2", "3"}}
	ctx := f.author("acme-tenant")
	checkDashboardPage(t, ctx, criteria, 2, "2=match-b")
	criteria["pageNumber"] = 2
	checkDashboardPage(t, ctx, criteria, 2, "1=match-a")
}

func TestDashboardIDsValidation(t *testing.T) {
	f := newShareFixture(t)
	f.dashboard(t, "acme-tenant", "one", true)
	ctx := f.author("acme-tenant")
	ids := make([]any, 100)
	for i := range ids {
		ids[i] = "1"
	}
	criteria := map[string]any{"pageNumber": 1, "pageSize": 1, "ids": ids}
	checkDashboardPage(t, ctx, criteria, 1, "1=one")
	criteria["ids"] = append(ids, "1")
	res := exec(ctx, dashboardLookup, map[string]any{"criteria": criteria})
	require.Len(t, res.Errors, 1)
	require.Equal(t, limit.Code, res.Errors[0].Extensions["code"])
	require.Contains(t, res.Errors[0].Message, "100")

	criteria["ids"] = []any{"1", "bad"}
	res = exec(ctx, dashboardLookup, map[string]any{"criteria": criteria})
	require.Len(t, res.Errors, 1)
	require.Contains(t, res.Errors[0].Message, "id")
}
