// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
)

const (
	esimEID        = "89049032123451234512345678901235"
	esimICCID      = "8947010000123456784"
	otherESIMEID   = "89049032000000000000000000001230"
	otherESIMICCID = "8947010000123456792"
	esimReadQuery  = `query($tokens: [String!]!) {
		devicesByToken(tokens: $tokens) { token esim { eid iccid activeProfile connectivityProvider source observedAt } }
	}`
	esimSearchQuery = `query($criteria: DeviceSearchCriteria!) {
		devices(criteria: $criteria) { results { token esim { eid iccid } } pagination { totalRecords } }
	}`
)

func setTestESIM(t *testing.T, f scopeFixture, ctx context.Context, device string) {
	t.Helper()
	recordTestESIM(t, f, ctx, device, esimEID, esimICCID+"F", "example carrier")
}

func recordTestESIM(t *testing.T, f scopeFixture, ctx context.Context, device, eid, iccid, provider string) {
	t.Helper()
	rows, err := f.api.DevicesByToken(ctx, []string{device})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	profile := "metering"
	observed := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	changed, err := f.api.RecordESIMObservation(ctx, rows[0].ID, model.ESIMInventory{
		EID: &eid, ICCID: &iccid, ActiveProfile: &profile, ConnectivityProvider: &provider,
		Source: model.ESIMDeviceReport, ObservedAt: &observed,
	})
	require.NoError(t, err)
	require.True(t, changed)
}

func TestESIMWireMasksIdentifiers(t *testing.T) {
	f := newScopeFixture(t)
	setTestESIM(t, f, f.operator(), "acme-pump")
	args := map[string]any{"tokens": []any{"acme-pump"}}
	check := func(ctx context.Context, eid, iccid string) {
		t.Helper()
		got := serve(t, ctx, esimReadQuery, args)
		require.Empty(t, got.errs)
		rows := got.data["devicesByToken"].([]any)
		require.Len(t, rows, 1)
		require.Equal(t, map[string]any{"eid": eid, "iccid": iccid, "activeProfile": "metering",
			"connectivityProvider": "example carrier", "source": "DEVICE_REPORT",
			"observedAt": "2026-12-18T08:00:00Z"}, rows[0].(map[string]any)["esim"])
	}
	check(f.caller(auth.DeviceRead), "****1235", "****6784")
	check(f.scopedCaller("customer:acme", auth.DeviceRead, auth.DeviceESIMIdentifiersRead), esimEID, esimICCID)

	got := serve(t, f.caller(auth.DeviceRead), esimReadQuery, map[string]any{"tokens": []any{"globex-pump"}})
	require.Empty(t, got.errs)
	require.Equal(t, []any{map[string]any{"token": "globex-pump", "esim": nil}}, got.data["devicesByToken"])
}

func TestESIMWireMasksIdentifiersOnNestedDevices(t *testing.T) {
	ctx := newReplacementWireCtx(t, auth.DeviceRead, auth.DeviceWrite, auth.DeviceESIMIdentifiersRead)
	seedReplacementWireDevice(t, ctx)
	got := serve(t, ctx, `mutation {
		replaceDevice(request: {deviceToken: "dozer-01"}) { device { token } }
	}`, nil)
	require.Empty(t, got.errs)
	api := (&SchemaResolver{}).GetApi(ctx)
	rows, err := api.DevicesByToken(ctx, []string{"dozer-01"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	eid, iccid, at := esimEID, esimICCID, time.Now().Add(time.Second)
	changed, err := api.RecordESIMObservation(ctx, rows[0].ID, model.ESIMInventory{
		EID: &eid, ICCID: &iccid, ObservedAt: &at, Source: model.ESIMDeviceReport,
	})
	require.NoError(t, err)
	require.True(t, changed)

	const document = `query {
		deviceReplacements(criteria: {pageNumber: 1, pageSize: 10}) { results { device { ...inventory } } }
		deviceCredentials(criteria: {pageNumber: 1, pageSize: 10}) { results { device { ...inventory } } }
		deviceCredentialsByToken(tokens: ["dozer-01-cred"]) { device { ...inventory } }
	}
	fragment inventory on Device { token esim { eid iccid } }`
	for _, tc := range []struct {
		name        string
		authorities []auth.Authority
		want        map[string]any
	}{
		{"reader and writer", []auth.Authority{auth.DeviceRead, auth.DeviceWrite}, map[string]any{"eid": "****1235", "iccid": "****6784"}},
		{"identifier holder", []auth.Authority{auth.DeviceRead, auth.DeviceWrite, auth.DeviceESIMIdentifiersRead}, map[string]any{"eid": eid, "iccid": iccid}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := serve(t, withAuthorities(ctx, tc.authorities...), document, nil)
			require.Empty(t, got.errs)
			assertRows := func(rows []any) {
				t.Helper()
				require.NotEmpty(t, rows)
				for _, row := range rows {
					require.Equal(t, map[string]any{"token": "dozer-01", "esim": tc.want}, row.(map[string]any)["device"])
				}
			}
			assertRows(got.data["deviceCredentialsByToken"].([]any))
			for _, field := range []string{"deviceReplacements", "deviceCredentials"} {
				assertRows(got.data[field].(map[string]any)["results"].([]any))
			}
		})
	}
}

func searchESIM(t *testing.T, ctx context.Context, filters map[string]any) served {
	t.Helper()
	filters["pageNumber"], filters["pageSize"] = 1, 100
	return serve(t, ctx, esimSearchQuery, map[string]any{"criteria": filters})
}

func assertESIMSearch(t *testing.T, got served, want ...string) {
	t.Helper()
	require.Empty(t, got.errs)
	page := got.data["devices"].(map[string]any)
	require.Equal(t, float64(len(want)), page["pagination"].(map[string]any)["totalRecords"])
	rows := page["results"].([]any)
	require.Len(t, rows, len(want))
	for i, token := range want {
		require.Equal(t, token, rows[i].(map[string]any)["token"])
	}
}

func TestESIMWireExactFiltersRequirePermission(t *testing.T) {
	f := newScopeFixture(t)
	setTestESIM(t, f, f.operator(), "acme-pump")
	reader := f.scopedCaller("customer:acme", auth.DeviceRead)
	holder := f.scopedCaller("customer:acme", auth.DeviceRead, auth.DeviceESIMIdentifiersRead)
	for key, value := range map[string]string{"eid": esimEID, "iccid": esimICCID} {
		for _, probe := range []string{value, "malformed"} {
			got := searchESIM(t, reader, map[string]any{key: probe})
			require.Equal(t, "FORBIDDEN", codeOf(got))
			require.NotContains(t, got.errs[0].Message, probe)
		}
		assertESIMSearch(t, searchESIM(t, holder, map[string]any{key: value}), "acme-pump")
	}
	assertESIMSearch(t, searchESIM(t, f.caller(auth.DeviceRead), map[string]any{"hasEsim": false}), "globex-pump")
}

func TestESIMWireRespectsTenantAndCustomerScope(t *testing.T) {
	f := newScopeFixture(t)
	otherTenant := f.withClaims(&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "other-tenant", Authorities: []string{"*"}})
	_, err := f.api.CreateDeviceType(otherTenant, &model.DeviceTypeCreateRequest{Token: "pump"})
	require.NoError(t, err)
	_, err = f.api.CreateDevice(otherTenant, &model.DeviceCreateRequest{Token: "other-pump", DeviceTypeToken: "pump"})
	require.NoError(t, err)
	setTestESIM(t, f, otherTenant, "other-pump")
	setTestESIM(t, f, f.operator(), "acme-pump")
	// Within one tenant the two customers' devices differ in every identifier but share the
	// provider, so a filter that escaped the customer scope would return both.
	recordTestESIM(t, f, f.operator(), "globex-pump", otherESIMEID, otherESIMICCID, "example carrier")

	scoped := f.scopedCaller("customer:acme", auth.DeviceRead, auth.DeviceESIMIdentifiersRead)
	for _, tc := range []struct {
		caller context.Context
		want   []string
	}{
		{scoped, []string{"acme-pump"}},
		{otherTenant, []string{"other-pump"}},
	} {
		args := map[string]any{"tokens": []any{"acme-pump", "globex-pump", "other-pump"}}
		got := serve(t, tc.caller, esimReadQuery, args)
		require.Empty(t, got.errs)
		rows := got.data["devicesByToken"].([]any)
		require.Len(t, rows, 1)
		require.Equal(t, tc.want[0], rows[0].(map[string]any)["token"])
		require.NotNil(t, rows[0].(map[string]any)["esim"])
		for _, filter := range []map[string]any{{"hasEsim": true}, {"esimProvider": "example carrier"},
			{"eid": esimEID}, {"iccid": esimICCID + "F"}} {
			assertESIMSearch(t, searchESIM(t, tc.caller, filter), tc.want...)
		}
	}
}

// Every row here is visible to the caller, so only the filter itself can keep one out.
func TestESIMWireFiltersSelectWithinOneScope(t *testing.T) {
	f := newScopeFixture(t)
	_, err := f.api.CreateDevice(f.operator(), &model.DeviceCreateRequest{Token: "unobserved", DeviceTypeToken: "pump"})
	require.NoError(t, err)
	setTestESIM(t, f, f.operator(), "acme-pump")
	recordTestESIM(t, f, f.operator(), "globex-pump", otherESIMEID, otherESIMICCID, "other carrier")
	holder := f.caller(auth.DeviceRead, auth.DeviceESIMIdentifiersRead)
	for _, tc := range []struct {
		filter map[string]any
		want   []string
	}{
		{map[string]any{"hasEsim": true, "esimProvider": "example carrier"}, []string{"acme-pump"}},
		{map[string]any{"hasEsim": false}, []string{"unobserved"}},
		{map[string]any{"esimProvider": "example carrier"}, []string{"acme-pump"}},
		{map[string]any{"esimProvider": "other carrier"}, []string{"globex-pump"}},
		{map[string]any{"esimProvider": "example"}, nil},
		{map[string]any{"eid": esimEID}, []string{"acme-pump"}},
		{map[string]any{"eid": otherESIMEID}, []string{"globex-pump"}},
		{map[string]any{"iccid": esimICCID}, []string{"acme-pump"}},
		{map[string]any{"iccid": otherESIMICCID + "F"}, []string{"globex-pump"}},
		{map[string]any{"iccid": "8947010000123456800"}, nil},
		{map[string]any{"eid": esimEID, "iccid": otherESIMICCID}, nil},
	} {
		assertESIMSearch(t, searchESIM(t, holder, tc.filter), tc.want...)
	}
	got := searchESIM(t, holder, map[string]any{"hasEsim": true})
	require.Empty(t, got.errs)
	require.Len(t, got.data["devices"].(map[string]any)["results"], 2)
	require.Equal(t, float64(2), got.data["devices"].(map[string]any)["pagination"].(map[string]any)["totalRecords"])
}

// A mutation returns a Device to a caller who may hold only device:write.
func TestESIMWireIsWithheldFromAWriteOnlyCaller(t *testing.T) {
	f := newScopeFixture(t)
	setTestESIM(t, f, f.operator(), "acme-pump")
	const mutation = `mutation { updateDevice(token: "acme-pump", request: {description: "spare"}) { token esim { provider: connectivityProvider } } }`
	for _, tc := range []struct {
		caller context.Context
		want   any
	}{
		{f.caller(auth.DeviceWrite), nil},
		{f.caller(auth.DeviceWrite, auth.DeviceRead), map[string]any{"provider": "example carrier"}},
	} {
		got := serve(t, tc.caller, mutation, nil)
		require.Empty(t, got.errs)
		require.Equal(t, map[string]any{"token": "acme-pump", "esim": tc.want}, got.data["updateDevice"])
	}
}

func TestESIMWireListAndMCPGrantMaskIdentifiers(t *testing.T) {
	f := newScopeFixture(t)
	setTestESIM(t, f, f.operator(), "acme-pump")
	allowance, ok := auth.ScopeAllowance(auth.ScopeReadOnly)
	require.True(t, ok)
	require.NotContains(t, allowance, string(auth.DeviceESIMIdentifiersRead))
	// Apply the MCP OAuth ceiling even when the member's role grants every tenant authority.
	agent := f.withClaims(&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: scopeTenant,
		Scope: auth.ScopeReadOnly, Authorities: auth.IntersectAuthorities([]string{"*"}, allowance)})
	page := searchESIM(t, agent, map[string]any{"hasEsim": true})
	assertESIMSearch(t, page, "acme-pump")
	rows := page.data["devices"].(map[string]any)["results"].([]any)
	require.Equal(t, map[string]any{"eid": "****1235", "iccid": "****6784"}, rows[0].(map[string]any)["esim"])

	probe := "8947 0100 0012 3456 784"
	got := searchESIM(t, f.caller(auth.DeviceRead), map[string]any{"esimProvider": probe})
	require.NotEmpty(t, got.errs)
	require.NotContains(t, got.errs[0].Message, probe)
}

func TestESIMWireReplacementClearsBothDeviceViews(t *testing.T) {
	ctx := newReplacementWireCtx(t, auth.DeviceRead, auth.DeviceWrite, auth.DeviceESIMIdentifiersRead)
	seedReplacementWireDevice(t, ctx)
	api := (&SchemaResolver{}).GetApi(ctx)
	devices, err := api.DevicesByToken(ctx, []string{"dozer-01"})
	require.NoError(t, err)
	require.Len(t, devices, 1)
	at := time.Now().Add(-time.Hour)
	eid, iccid := esimEID, esimICCID
	changed, err := api.RecordESIMObservation(ctx, devices[0].ID, model.ESIMInventory{
		EID: &eid, ICCID: &iccid, ObservedAt: &at, Source: model.ESIMDeviceReport,
	})
	require.NoError(t, err)
	require.True(t, changed)
	const mutation = `mutation {
		replaceDevice(request: {deviceToken: "dozer-01"}) {
			device { token esim { eid iccid } }
			replacement { device { token esim { eid iccid } } }
		}
	}`
	got := serve(t, ctx, mutation, nil)
	require.Empty(t, got.errs)
	replacement := got.data["replaceDevice"].(map[string]any)
	want := map[string]any{"token": "dozer-01", "esim": nil}
	require.Equal(t, want, replacement["device"])
	require.Equal(t, want, replacement["replacement"].(map[string]any)["device"])
	got = serve(t, ctx, esimReadQuery, map[string]any{"tokens": []any{"dozer-01"}})
	require.Empty(t, got.errs)
	require.Equal(t, []any{want}, got.data["devicesByToken"])
}

func TestESIMWireIsObservationOnly(t *testing.T) {
	f := newScopeFixture(t)
	payload := map[string]any{"iccid": esimICCID}
	for _, tc := range []struct {
		document string
		input    any
	}{
		{`mutation($input: DeviceCreateRequest!) { createDevice(request: $input) { token } }`,
			map[string]any{"token": "new", "deviceTypeToken": "pump", "esim": payload}},
		{`mutation($input: DeviceUpdateRequest!) { updateDevice(token: "acme-pump", request: $input) { token } }`,
			map[string]any{"esim": payload}},
		{`mutation($input: DeviceBulkCreateRequest!) { createDevices(request: $input) { token } }`,
			map[string]any{"count": 2, "tokenTemplate": "pump-{n}", "deviceTypeToken": "pump", "esim": payload}},
		{`mutation($input: [DeviceImportRow!]!) { importDevices(rows: $input, mode: NONE, dryRun: false) { rows { token } } }`,
			[]any{map[string]any{"token": "new", "deviceTypeToken": "pump", "esim": payload}}},
	} {
		got := serve(t, f.operator(), tc.document, map[string]any{"input": tc.input})
		require.NotEmpty(t, got.errs)
		require.Contains(t, got.errs[0].Message, "esim")
		require.NotContains(t, got.errs[0].Message, esimICCID)
	}
}

func TestSeedDeviceESIMScope(t *testing.T) {
	f := newScopeFixture(t)
	const doc = `mutation($req: DeviceESIMSeedRequest!) { seedDeviceEsim(request: $req) }`
	seed := func(ctx context.Context, token string) served {
		return serve(t, ctx, doc, map[string]any{"req": map[string]any{"deviceToken": token, "eid": esimEID}})
	}
	for _, ctx := range []context.Context{
		f.caller(auth.DeviceWrite), f.caller(auth.DeviceESIMIdentifiersRead),
		f.scopedCaller("customer:acme", auth.DeviceWrite, auth.DeviceESIMIdentifiersRead),
	} {
		for _, token := range []string{"acme-pump", "globex-pump", "missing"} {
			require.Equal(t, "FORBIDDEN", codeOf(seed(ctx, token)))
		}
	}
	other := f.withClaims(&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "other-tenant", Authorities: []string{"*"}})
	require.Equal(t, "NOT_FOUND", codeOf(seed(other, "acme-pump")))
	rows, err := f.api.DevicesByToken(f.operator(), []string{"acme-pump", "globex-pump"})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, row := range rows {
		require.Nil(t, row.ESIM.ObservedAt)
	}
}

func TestSeedDeviceESIMResult(t *testing.T) {
	f := newScopeFixture(t)
	ctx := f.caller(auth.DeviceWrite, auth.DeviceESIMIdentifiersRead)
	const doc = `mutation($req: DeviceESIMSeedRequest!) { seedDeviceEsim(request: $req) }`
	seed := func(token, eid string) served {
		return serve(t, ctx, doc, map[string]any{"req": map[string]any{
			"deviceToken": token, "eid": eid, "iccid": otherESIMICCID, "connectivityProvider": "example",
		}})
	}
	got := seed("acme-pump", otherESIMEID)
	require.Empty(t, got.errs)
	require.Equal(t, true, got.data["seedDeviceEsim"])
	rows, err := f.api.DevicesByToken(f.operator(), []string{"acme-pump"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, model.ESIMOperatorSeed, rows[0].ESIM.Source)
	require.Equal(t, otherESIMEID, *rows[0].ESIM.EID)
	require.Equal(t, "example", *rows[0].ESIM.ConnectivityProvider)

	got = seed("globex-pump", otherESIMEID)
	require.Equal(t, "CONFLICT", codeOf(got))
	require.NotContains(t, got.errs[0].Message, otherESIMEID)
	require.NotContains(t, got.errs[0].Message, otherESIMICCID)
	got = seed("globex-pump", otherESIMEID+"1")
	require.NotEmpty(t, got.errs)
	require.NotContains(t, got.errs[0].Message, otherESIMEID)
	setTestESIM(t, f, f.operator(), "globex-pump")
	got = seed("globex-pump", otherESIMEID)
	require.Empty(t, got.errs)
	require.Equal(t, false, got.data["seedDeviceEsim"])
	rows, err = f.api.DevicesByToken(f.operator(), []string{"globex-pump"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, model.ESIMDeviceReport, rows[0].ESIM.Source)
	require.Equal(t, esimEID, *rows[0].ESIM.EID)
}
