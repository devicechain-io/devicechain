// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// ---- fakes for the three peers ---------------------------------------------------------

type fakeIssuers struct {
	grants map[string]string // tenant/principal -> grant; absent = does not qualify
	err    error
	calls  int
}

func (f *fakeIssuers) IssuerStanding(_ context.Context, tenant, principal string) (sharelink.IssuerStanding, error) {
	f.calls++
	if f.err != nil {
		return sharelink.IssuerStanding{}, f.err
	}
	grant, ok := f.grants[tenant+"/"+principal]
	return sharelink.IssuerStanding{Qualifies: ok, Grant: grant}, nil
}

type ownedDevice struct {
	id    int64
	since time.Time
}

type fakeOwners struct {
	customers map[string]int64                  // tenant/customer -> id
	devices   map[string]map[string]ownedDevice // tenant/customer -> device token -> device
	asked     []sharelink.EligibilityInput
	tenants   []string
	// ignorePin answers for the customer token whatever incarnation was pinned, as a peer that
	// did not honour the pin would.
	ignorePin        bool
	afterEligibility func()
}

func (f *fakeOwners) Eligibility(_ context.Context, tenant string, in sharelink.EligibilityInput) (sharelink.EligibilityResult, error) {
	if f.afterEligibility != nil {
		defer f.afterEligibility()
	}
	f.asked = append(f.asked, in)
	f.tenants = append(f.tenants, tenant)
	out := sharelink.EligibilityResult{Devices: []sharelink.DeviceEligibility{}}
	id := f.customers[tenant+"/"+in.Customer.Token]
	if id == 0 || (!f.ignorePin && in.Customer.ID != 0 && in.Customer.ID != id) {
		return out, nil
	}
	out.CustomerID = id
	for _, d := range in.Devices {
		owned, ok := f.devices[tenant+"/"+in.Customer.Token][d.Token]
		if !ok || (d.ID != 0 && d.ID != owned.id) {
			continue
		}
		out.Devices = append(out.Devices, sharelink.DeviceEligibility{ID: owned.id, Token: d.Token, ReadableFrom: owned.since})
	}
	return out, nil
}

type fakeReadings struct {
	asked   []sharelink.ReadingsInput
	tenants []string
	value   float64
}

func (f *fakeReadings) Readings(_ context.Context, tenant string, in sharelink.ReadingsInput) ([][]sharelink.Point, error) {
	f.asked = append(f.asked, in)
	f.tenants = append(f.tenants, tenant)
	out := make([][]sharelink.Point, len(in.Series))
	for i := range in.Series {
		out[i] = []sharelink.Point{{Time: time.Unix(1_800_000_000, 0).UTC(), Value: f.value}}
	}
	return out, nil
}

// ---- environment -------------------------------------------------------------------------

type shareEnv struct {
	api      *Api
	db       *gorm.DB
	issuers  *fakeIssuers
	owners   *fakeOwners
	readings *fakeReadings
	handler  http.Handler
	now      time.Time
}

const shareDefinition = `{
  "schemaVersion": 3, "title": "Plant",
  "canvas": {"grid": {"columns": 12, "gutter": 8}, "breakpoints": {"base": 0}, "background": {"imageUrl": "https://x.invalid/a.png"}},
  "slots": {"main": {"type": "device", "label": "Main", "defaultBinding": {"kind": "device", "deviceToken": "pump-1"}}},
  "widgets": [
    {"id": "w-label", "type": "label", "layout": {"base": {"mode": "grid", "col": 0, "row": 0, "cols": 12, "rows": 1}},
     "options": {"text": "Plant floor"}},
    {"id": "w-temp", "type": "latest-card", "layout": {"base": {"mode": "grid", "col": 0, "row": 1, "cols": 3, "rows": 2}},
     "datasource": {"kind": "slot", "slot": "main", "measurements": ["temp"]},
     "options": {"measurement": "temp", "unit": "C", "precision": 1, "secretQuery": "{ devices { token } }"}},
    {"id": "w-chart", "type": "timeseries-chart", "layout": {"base": {"mode": "grid", "col": 3, "row": 1, "cols": 9, "rows": 4}},
     "datasource": {"kind": "device", "deviceToken": "valve-1", "measurements": ["pressure", "flow"]},
     "options": {"title": "Valve", "markAlarms": true}}
  ]
}`

func TestCompileSharePayloadDepth(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{name: "absent"},
		{name: "solid", raw: `"solid"`, want: "solid"},
		{name: "glass", raw: `"glass"`, want: "glass"},
		{name: "flat", raw: `"flat"`},
		{name: "null", raw: `null`},
		{name: "invalid type", raw: `{"value":"glass"}`},
		{name: "unknown", raw: `"future-look"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			def := shareDefinition
			if tc.raw != "" {
				def = strings.Replace(def, `"canvas": {`, `"canvas": {"depth":`+tc.raw+`,`, 1)
			}
			body, _, err := compileSharePayload([]byte(def))
			require.NoError(t, err)
			var fields map[string]any
			require.NoError(t, json.Unmarshal(body, &fields))
			require.Equal(t, float64(1), fields["schemaVersion"])
			if tc.want == "" {
				require.NotContains(t, fields, "depth")
			} else {
				require.Equal(t, tc.want, fields["depth"])
			}
		})
	}
}

func newShareEnv(t *testing.T) *shareEnv {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTokenGrammar(db))
	require.NoError(t, db.AutoMigrate(&Dashboard{}, &DashboardVersion{}, &DashboardShare{},
		&DashboardShareLink{}, &DashboardShareLinkAudit{}, &DashboardNote{}, &DashboardShareBudget{}))
	return shareEnvOn(t, db)
}

func shareEnvOn(t *testing.T, db *gorm.DB) *shareEnv {
	t.Helper()
	key, err := credential.DeriveShareLinkKey(bytes.Repeat([]byte{3}, 32), "1")
	require.NoError(t, err)
	e := &shareEnv{
		db:       db,
		issuers:  &fakeIssuers{grants: map[string]string{"tenant-a/pat@a.invalid": "grant-a", "tenant-b/sam@b.invalid": "grant-b"}},
		owners:   &fakeOwners{customers: map[string]int64{}, devices: map[string]map[string]ownedDevice{}},
		readings: &fakeReadings{value: 21.5},
		now:      time.Now().UTC(),
	}
	e.api = NewApi(&rdb.RdbManager{Database: db})
	e.api.ShareTargets = allSharesExist{}
	e.api.ShareLinks = &ShareLinkPolicy{
		Tenants: map[string]bool{"tenant-a": true, "tenant-b": true}, Key: key,
		Issuers: e.issuers, Owners: e.owners, Readings: e.readings,
		Now: func() time.Time { return e.now },
	}
	e.handler = e.api.PublicShareHandler(nil)
	// Identical tokens in both tenants: a customer "acme" owning "pump-1" and "valve-1".
	for i, tenant := range []string{"tenant-a", "tenant-b"} {
		base := int64(100 * (i + 1))
		e.owners.customers[tenant+"/acme"] = base
		e.owners.devices[tenant+"/acme"] = map[string]ownedDevice{
			"pump-1": {id: base + 1, since: e.now.Add(-48 * time.Hour)}, "valve-1": {id: base + 2, since: e.now.Add(-48 * time.Hour)},
		}
		e.owners.customers[tenant+"/globex"] = base + 50
		e.publish(t, tenant, "plant", shareDefinition, "acme")
	}
	return e
}

func serviceClaims() *auth.Claims {
	c := &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{"*"}}
	c.Subject = "dashboard-management"
	return c
}

type allSharesExist struct{}

func (allSharesExist) Missing(context.Context, string, string, []string) ([]string, error) {
	return nil, nil
}

type duringShareCheck func()

func (f duringShareCheck) Missing(context.Context, string, string, []string) ([]string, error) {
	f()
	return nil, nil
}

func TestShareDashboardDoesNotFollowReusedTokenDuringValidation(t *testing.T) {
	e := newShareEnv(t)
	ctx := e.admin("tenant-a")
	original, _, err := e.api.PublishedDashboard(ctx, "plant")
	require.NoError(t, err)

	// A second caller replaces the dashboard while the first awaits device-management.
	caller := NewApi(e.api.RDB)
	var link *DashboardShareLink
	caller.ShareTargets = duringShareCheck(func() {
		deleted, err := e.api.DeleteDashboard(ctx, "plant")
		require.NoError(t, err)
		require.True(t, deleted)
		e.publish(t, "tenant-a", "plant", shareDefinition, "acme")
		link, _ = e.issue(t, "tenant-a")
	})
	dash, err := caller.ShareDashboard(ctx, "plant", []string{"customer:globex"})
	require.NotNil(t, link)
	require.NotEqual(t, original.ID, link.DashboardID)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	if dash != nil {
		t.Errorf("stale request returned dashboard %d", dash.ID)
	}

	shares, err := e.api.SharesOf(ctx, link.DashboardID)
	require.NoError(t, err)
	assert.Equal(t, []string{"customer:acme"}, shares[link.DashboardID])
	var stored DashboardShareLink
	require.NoError(t, e.api.RDB.DB(ctx).Where("id = ?", link.ID).Take(&stored).Error)
	assert.Nil(t, stored.RevokedAt)
}

func adminCtx(tenant, email string, authorities ...string) context.Context {
	if len(authorities) == 0 {
		authorities = []string{string(auth.DashboardWrite), string(auth.MemberWrite), string(auth.DashboardRead)}
	}
	ctx := core.WithTenant(context.Background(), tenant)
	return auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: tenant, Email: email, Authorities: authorities})
}

func (e *shareEnv) admin(tenant string) context.Context {
	if tenant == "tenant-a" {
		return adminCtx(tenant, "pat@a.invalid")
	}
	return adminCtx(tenant, "sam@b.invalid")
}

func (e *shareEnv) publish(t *testing.T, tenant, token, definition string, customers ...string) {
	t.Helper()
	ctx := e.admin(tenant)
	_, err := e.api.CreateDashboard(ctx, &DashboardCreateRequest{Token: token, Definition: definition})
	require.NoError(t, err)
	_, _, err = e.api.PublishDashboard(ctx, token, nil, nil, "author", nil)
	require.NoError(t, err)
	anchors := []string{}
	for _, c := range customers {
		anchors = append(anchors, "customer:"+c)
	}
	_, err = e.api.ShareDashboard(ctx, token, anchors)
	require.NoError(t, err)
}

func (e *shareEnv) issue(t *testing.T, tenant string) (*DashboardShareLink, string) {
	t.Helper()
	link, cred, err := e.api.CreateDashboardShareLink(e.admin(tenant), "plant", "acme", 1, nil)
	require.NoError(t, err)
	return link, cred
}

type publicAnswer struct {
	status int
	body   map[string]json.RawMessage
	header http.Header
}

func (e *shareEnv) call(t *testing.T, credential, body string) publicAnswer {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, sharelink.PublicPath, strings.NewReader(body))
	r.RemoteAddr = "198.51.100.7:4000"
	if credential != "" {
		r.Header.Set("Authorization", "Bearer "+credential)
	}
	w := httptest.NewRecorder()
	e.handler.ServeHTTP(w, r)
	var out map[string]json.RawMessage
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return publicAnswer{status: w.Code, body: out, header: w.Header()}
}

func dashboardBody() string {
	b, _ := json.Marshal(map[string]any{"query": SharedDashboardDocument})
	return string(b)
}

func latestBody(ids ...string) string {
	b, _ := json.Marshal(map[string]any{"query": SharedLatestDocument, "variables": map[string]any{"seriesIds": ids}})
	return string(b)
}

func historyBody(preset string, ids ...string) string {
	b, _ := json.Marshal(map[string]any{"query": SharedHistoryDocument, "variables": map[string]any{"seriesIds": ids, "preset": preset}})
	return string(b)
}

func (e *shareEnv) board(t *testing.T, credential string) publicBoard {
	t.Helper()
	a := e.call(t, credential, dashboardBody())
	require.Equal(t, http.StatusOK, a.status, "%s", a.body)
	var data struct {
		SharedDashboard publicBoard `json:"sharedDashboard"`
	}
	require.NoError(t, json.Unmarshal(a.body["data"], &data))
	return data.SharedDashboard
}

func (e *shareEnv) unavailable(t *testing.T, credential, why string) {
	t.Helper()
	a := e.call(t, credential, dashboardBody())
	require.Equal(t, http.StatusNotFound, a.status, "%s: the link still opened", why)
	require.JSONEq(t, `[{"message":"this link is not available"}]`, string(a.body["errors"]), why)
}

// ---- issuing -----------------------------------------------------------------------------

func TestShareLinkIssuingIsForAnUnscopedPersonHoldingBothAuthorities(t *testing.T) {
	e := newShareEnv(t)
	refused := map[string]context.Context{
		"no member:write":    adminCtx("tenant-a", "pat@a.invalid", string(auth.DashboardWrite)),
		"no dashboard:write": adminCtx("tenant-a", "pat@a.invalid", string(auth.MemberWrite)),
		"scoped member": auth.WithClaims(core.WithTenant(context.Background(), "tenant-a"), &auth.Claims{
			TokenType: auth.TokenTypeAccess, Tenant: "tenant-a", Email: "pat@a.invalid", ScopeAnchors: []string{"customer:acme"},
			Authorities: []string{string(auth.DashboardWrite), string(auth.MemberWrite)}}),
		"agent token": auth.WithClaims(core.WithTenant(context.Background(), "tenant-a"), &auth.Claims{
			TokenType: auth.TokenTypeAccess, Tenant: "tenant-a", Email: "pat@a.invalid", ClientId: "mcp-client",
			Authorities: []string{string(auth.DashboardWrite), string(auth.MemberWrite)}}),
		"service token": auth.WithClaims(core.WithTenant(context.Background(), "tenant-a"), serviceClaims()),
		"another tenant's token": auth.WithClaims(core.WithTenant(context.Background(), "tenant-a"), &auth.Claims{
			TokenType: auth.TokenTypeAccess, Tenant: "tenant-b", Email: "pat@a.invalid",
			Authorities: []string{string(auth.DashboardWrite), string(auth.MemberWrite)}}),
		// The operator acting in the tenant is not one of its members, even under the sign-in name of
		// one whom user-management would answer for.
		"superuser acting in the tenant": auth.WithClaims(core.WithTenant(context.Background(), "tenant-a"), &auth.Claims{
			TokenType: auth.TokenTypeAccess, Tenant: "tenant-a", Email: "pat@a.invalid", ActingAsSuperuser: true,
			Authorities: []string{"*"}}),
		"user-management does not answer for them": adminCtx("tenant-a", "lee@a.invalid"),
	}
	for name, ctx := range refused {
		_, _, err := e.api.CreateDashboardShareLink(ctx, "plant", "acme", 1, nil)
		require.Error(t, err, name)
	}
	e.api.ShareLinks.Tenants = map[string]bool{"tenant-b": true}
	_, _, err := e.api.CreateDashboardShareLink(e.admin("tenant-a"), "plant", "acme", 1, nil)
	require.ErrorIs(t, err, ErrShareLinksDisabled)
	var count int64
	require.NoError(t, e.db.WithContext(core.WithSystemContext(context.Background())).Model(&DashboardShareLink{}).Count(&count).Error)
	require.Zero(t, count, "a refused caller wrote a link")
}

func TestShareLinkIssuingPinsTheVersionTheShareAndTheCustomersDevices(t *testing.T) {
	e := newShareEnv(t)
	ctx := e.admin("tenant-a")
	_, _, err := e.api.CreateDashboardShareLink(ctx, "plant", "globex", 1, nil)
	require.ErrorContains(t, err, "share the dashboard with the customer", "a customer the dashboard is not shared with")
	_, _, err = e.api.CreateDashboardShareLink(ctx, "plant", "acme", 2, nil)
	require.Error(t, err, "a version that is not the one served")
	week := 8 * 24 * time.Hour
	_, _, err = e.api.CreateDashboardShareLink(ctx, "plant", "acme", 1, &week)
	require.ErrorContains(t, err, "at most 7 days")

	delete(e.owners.devices["tenant-a/acme"], "valve-1")
	_, _, err = e.api.CreateDashboardShareLink(ctx, "plant", "acme", 1, nil)
	require.ErrorContains(t, err, `"valve-1" is not one of the customer's devices`)
	e.owners.devices["tenant-a/acme"]["valve-1"] = ownedDevice{id: 102, since: e.now.Add(-time.Hour)}

	link, cred, err := e.api.CreateDashboardShareLink(ctx, "plant", "acme", 1, nil)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(cred, "dcsl1_"))
	require.Equal(t, e.now.Add(ShareLinkDefaultTTL), link.ExpiresAt)
	var stored DashboardShareLink
	require.NoError(t, e.db.WithContext(core.WithTenant(context.Background(), "tenant-a")).Where("id = ?", link.ID).Take(&stored).Error)
	require.NotContains(t, string(stored.Digest), cred[6:], "the credential is stored")
	require.Equal(t, int64(100), stored.CustomerID)
	require.Equal(t, "grant-a", stored.IssuerGrant)
	var manifest []shareSeries
	require.NoError(t, json.Unmarshal(stored.Manifest, &manifest))
	require.Len(t, manifest, 3)
	pinned := map[string]int64{}
	for _, s := range manifest {
		pinned[s.DeviceToken+"/"+s.Measurement] = s.DeviceID
	}
	require.Equal(t, map[string]int64{"pump-1/temp": 101, "valve-1/pressure": 102, "valve-1/flow": 102}, pinned)
	// The payload carries the allowed presentation only: no device token, no dropped option, no image URL.
	payload := string(stored.Payload)
	for _, leaked := range []string{"pump-1", "valve-1", "secretQuery", "markAlarms", "imageUrl", "x.invalid"} {
		require.NotContains(t, payload, leaked)
	}
	var audits []DashboardShareLinkAudit
	require.NoError(t, e.db.WithContext(core.WithTenant(context.Background(), "tenant-a")).Find(&audits).Error)
	require.Len(t, audits, 1)
	require.Equal(t, "pat@a.invalid", audits[0].Actor)
}

func TestShareLinkIssuingRefusesWhatThePublicFormCannotCarry(t *testing.T) {
	e := newShareEnv(t)
	for name, def := range map[string]string{
		"alarm widget":         `{"title":"x","canvas":{"grid":{"columns":12}},"widgets":[{"id":"a","type":"alarm-table","layout":{"base":{"mode":"grid","col":0,"row":0,"cols":1,"rows":1}},"datasource":{"kind":"device","deviceToken":"pump-1","measurements":[]}}]}`,
		"anchor selector":      `{"title":"x","canvas":{"grid":{"columns":12}},"widgets":[{"id":"a","type":"gauge","layout":{"base":{"mode":"grid","col":0,"row":0,"cols":1,"rows":1}},"datasource":{"kind":"anchor","anchorType":"customer","anchorToken":"acme","measurements":["temp"]}}]}`,
		"fleet total":          `{"title":"x","canvas":{"grid":{"columns":12}},"widgets":[{"id":"a","type":"fleet-total","layout":{"base":{"mode":"grid","col":0,"row":0,"cols":1,"rows":1}},"datasource":{"kind":"fleet","target":{"kind":"group","token":"tanks"},"measurements":["fuel"]},"options":{"stat":"sum"}}]}`,
		"slot with no default": `{"title":"x","canvas":{"grid":{"columns":12}},"slots":{"s":{"type":"device"}},"widgets":[{"id":"a","type":"gauge","layout":{"base":{"mode":"grid","col":0,"row":0,"cols":1,"rows":1}},"datasource":{"kind":"slot","slot":"s","measurements":["temp"]}}]}`,
		"location series":      `{"title":"x","canvas":{"grid":{"columns":12}},"widgets":[{"id":"a","type":"gauge","layout":{"base":{"mode":"grid","col":0,"row":0,"cols":1,"rows":1}},"datasource":{"kind":"device","deviceToken":"pump-1","measurements":["temp"],"location":{"series":"latest"}}}]}`,
		"free placement":       `{"title":"x","canvas":{"grid":{"columns":12}},"widgets":[{"id":"a","type":"gauge","layout":{"base":{"mode":"relative","col":0,"row":0,"cols":1,"rows":1}},"datasource":{"kind":"device","deviceToken":"pump-1","measurements":["temp"]}}]}`,
		"no readings":          `{"title":"x","canvas":{"grid":{"columns":12}},"widgets":[{"id":"a","type":"label","layout":{"base":{"mode":"grid","col":0,"row":0,"cols":1,"rows":1}},"options":{"text":"hi"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			e.publish(t, "tenant-a", "b-"+strings.ReplaceAll(name, " ", "-"), def, "acme")
			_, _, err := e.api.CreateDashboardShareLink(e.admin("tenant-a"), "b-"+strings.ReplaceAll(name, " ", "-"), "acme", 1, nil)
			require.ErrorContains(t, err, "cannot be published as a public link")
		})
	}
}

func TestShareLinkIssuingChecksPublicChartOptions(t *testing.T) {
	e := newShareEnv(t)
	for _, tc := range []struct {
		name, options, reason string
	}{
		{"line-average", `"seriesType":"line","groupBy":"measurement","bucketStatistic":"avg"`, ""},
		{"comparison-sum", `"seriesType":"bar","compareTo":"previousPeriod","bucketStatistic":"sum"`, "chart type"},
		{"bar", `"seriesType":"bar"`, "chart type"},
		{"area", `"seriesType":"area"`, "chart type"},
		{"comparison", `"compareTo":"dayAgo"`, "period comparison"},
		{"device-grouping", `"groupBy":"device"`, "device grouping"},
		{"sum", `"bucketStatistic":"sum"`, "bucket statistic"},
		{"resolution", `"bucketResolution":"300"`, "bucket width"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			def := strings.Replace(shareDefinition, `"title": "Valve"`, `"title":"Total energy",`+tc.options, 1)
			e.publish(t, "tenant-a", tc.name, def, "acme")
			link, credential, err := e.api.CreateDashboardShareLink(e.admin("tenant-a"), tc.name, "acme", 1, nil)
			if tc.reason == "" {
				require.NoError(t, err)
				require.NotNil(t, link)
				require.NotEmpty(t, credential)
				return
			}
			require.ErrorContains(t, err, `widget "w-chart"`)
			require.ErrorContains(t, err, `"Total energy"`)
			require.ErrorContains(t, err, tc.reason)
			require.Nil(t, link)
			require.Empty(t, credential)
		})
	}
}

// A fleet total is the viewer's total over the devices the viewer may see; a public link has no
// viewer, so a board holding one cannot become a link -- and the whole link is refused, with the
// reason, rather than the card quietly left out or shown as someone's total. The fleet-total widget is
// not one a public link carries, and says why in its own words; the same refusal must hold for a widget
// that is carried (a gauge holding a fleet datasource, as a hand-edited board can), and the stat card,
// which never takes a fleet, keeps the general one.
func TestShareLinkIssuingRefusesAFleetTotalAndSaysWhy(t *testing.T) {
	e := newShareEnv(t)
	box := `"layout":{"base":{"mode":"grid","col":0,"row":0,"cols":1,"rows":1}}`
	fleet := `"datasource":{"kind":"fleet","target":{"kind":"customer","token":"acme"},"measurements":["fuel"]}`
	device := `{"id":"ok","type":"gauge",` + box + `,"datasource":{"kind":"device","deviceToken":"pump-1","measurements":["temp"]}}`
	for name, tc := range map[string]struct{ widget, reason string }{
		"fleet total":   {`{"id":"total","type":"fleet-total",` + box + `,` + fleet + `,"options":{"stat":"sum"}}`, `widget "total" is a fleet total, which totals what a signed-in viewer may see`},
		"stat card":     {`{"id":"total","type":"stat-card",` + box + `,"datasource":{"kind":"device","deviceToken":"pump-1","measurements":["fuel"]},"options":{"stat":"sum"}}`, `widget "total" is a "stat-card", which a public link cannot show`},
		"heat map":      {`{"id":"total","type":"devicechain/fleet-heatmap",` + box + `,` + fleet + `,"options":{"measurement":"fuel"}}`, `widget "total" is a "devicechain/fleet-heatmap", which a public link cannot show`},
		"carried gauge": {`{"id":"total","type":"gauge",` + box + `,` + fleet + `}`, `widget "total" totals a group of devices, which a public link cannot show`},
	} {
		t.Run(name, func(t *testing.T) {
			def := `{"title":"x","canvas":{"grid":{"columns":12}},"widgets":[` + device + `,` + tc.widget + `]}`
			token := "b-fleet-" + strings.ReplaceAll(name, " ", "-")
			e.publish(t, "tenant-a", token, def, "acme")
			_, _, err := e.api.CreateDashboardShareLink(e.admin("tenant-a"), token, "acme", 1, nil)
			require.ErrorContains(t, err, "cannot be published as a public link")
			require.ErrorContains(t, err, tc.reason)
		})
	}
}

func TestFleetHistoryRefusesPublicLink(t *testing.T) {
	e := newShareEnv(t)
	const layout = `"layout":{"base":{"mode":"grid","col":0,"row":0,"cols":6,"rows":4}}`
	const source = `"datasource":{"kind":"device","deviceToken":"pump-1","measurements":["temp"]}`
	const gauge = `{"id":"ok","type":"gauge",` + layout + `,` + source + `}`
	const chart = `{"id":"trend","type":"devicechain/fleet-history",` + layout + `,
		"options":{"groupToken":"room","measurement":"temp","unit":"C","stat":"avg","interval":"60","maxAgeSeconds":60}`
	// A hand-edited definition can also attach an otherwise publishable device binding.
	for name, extra := range map[string]string{"normal": "", "edited": "," + source} {
		def := `{"title":"room","canvas":{"grid":{"columns":12}},"widgets":[` + gauge + "," + chart + extra + `}]}`
		e.publish(t, "tenant-a", name, def, "acme")
		link, credential, err := e.api.CreateDashboardShareLink(e.admin("tenant-a"), name, "acme", 1, nil)
		require.ErrorContains(t, err, `widget "trend" is a "devicechain/fleet-history", which a public link cannot show`)
		require.Nil(t, link)
		require.Empty(t, credential)
	}
}

func TestPublicLinkRefusesFleetHistoryRead(t *testing.T) {
	e := newShareEnv(t)
	_, cred := e.issue(t, "tenant-a")
	e.board(t, cred)
	const query = `{ fleetMeasurementSeries(groupToken:"room", name:"temp", unit:"C",
		from:"2026-01-01T00:00:00Z", to:"2026-01-01T00:01:00Z",
		intervalSeconds:60, maxAgeSeconds:60) { points { count } } }`
	body, err := json.Marshal(map[string]string{"query": query})
	require.NoError(t, err)
	for _, request := range []string{string(body), `{"id":"fleetMeasurementSeries"}`} {
		require.Equal(t, http.StatusBadRequest, e.call(t, cred, request).status)
	}
	require.Empty(t, e.readings.asked)
}

// ---- reading -------------------------------------------------------------------------------

func TestPublicShareServesEachTenantOnlyItsOwnLink(t *testing.T) {
	e := newShareEnv(t)
	_, credA := e.issue(t, "tenant-a")
	_, credB := e.issue(t, "tenant-b")
	boardA := e.board(t, credA)
	boardB := e.board(t, credB)
	require.Len(t, boardA.Series, 3)
	for _, s := range boardA.Series {
		require.True(t, s.Available)
	}
	require.Equal(t, []string{"tenant-a", "tenant-b"}, e.owners.tenants[len(e.owners.tenants)-2:],
		"each board's ownership was asked under its own link's tenant")

	idsA := []string{boardA.Series[0].ID, boardA.Series[1].ID}
	a := e.call(t, credA, latestBody(idsA...))
	require.Equal(t, http.StatusOK, a.status, "%s", a.body)
	last := e.readings.asked[len(e.readings.asked)-1]
	require.Equal(t, "tenant-a", e.readings.tenants[len(e.readings.tenants)-1])
	require.Equal(t, sharelink.Latest, last.Preset)
	for _, s := range last.Series {
		require.Contains(t, []string{"pump-1", "valve-1"}, s.DeviceToken)
		require.Equal(t, e.now.Add(-48*time.Hour), s.ReadableFrom, "the lower bound is device-management's, not the request's")
	}
	// tenant-b's series ids mean nothing to tenant-a's link, and the reverse.
	require.Equal(t, http.StatusNotFound, e.call(t, credA, latestBody(boardB.Series[0].ID)).status)
	require.Equal(t, http.StatusNotFound, e.call(t, credB, latestBody(boardA.Series[0].ID)).status)

	h := e.call(t, credB, historyBody("DAY", boardB.Series[2].ID))
	require.Equal(t, http.StatusOK, h.status, "%s", h.body)
	require.Equal(t, "tenant-b", e.readings.tenants[len(e.readings.tenants)-1])
	require.Equal(t, sharelink.Day, e.readings.asked[len(e.readings.asked)-1].Preset)
}

func TestPublicShareShowsNothingOfADeviceTheCustomerNoLongerOwns(t *testing.T) {
	e := newShareEnv(t)
	_, cred := e.issue(t, "tenant-a")
	board := e.board(t, cred)
	delete(e.owners.devices["tenant-a/acme"], "valve-1")
	board = e.board(t, cred)
	available := 0
	for _, s := range board.Series {
		if s.Available {
			available++
		}
	}
	require.Equal(t, 1, available, "the moved device's series are still offered")
	asked := len(e.readings.asked)
	var ids []string
	for _, s := range board.Series {
		ids = append(ids, s.ID)
	}
	a := e.call(t, cred, latestBody(ids...))
	require.Equal(t, http.StatusOK, a.status)
	require.Len(t, e.readings.asked, asked+1)
	for _, s := range e.readings.asked[asked].Series {
		require.Equal(t, "pump-1", s.DeviceToken, "a device the customer no longer owns was read")
	}
	// A device re-created under the same token is another row: the pinned id no longer answers.
	e.owners.devices["tenant-a/acme"]["valve-1"] = ownedDevice{id: 999, since: e.now}
	for _, s := range e.board(t, cred).Series[1:] {
		require.False(t, s.Available, "a re-created device answered for the pinned one")
	}
}

func TestPublicShareStopsOnEveryRevocationAndNothingRevivesIt(t *testing.T) {
	type step func(t *testing.T, e *shareEnv, link *DashboardShareLink)
	for name, c := range map[string]struct{ stop, restore step }{
		"revoked": {stop: func(t *testing.T, e *shareEnv, link *DashboardShareLink) {
			_, err := e.api.RevokeDashboardShareLink(e.admin("tenant-a"), link.ID)
			require.NoError(t, err)
		}},
		"all of the dashboard's links revoked": {stop: func(t *testing.T, e *shareEnv, _ *DashboardShareLink) {
			n, err := e.api.RevokeDashboardShareLinks(e.admin("tenant-a"), "plant")
			require.NoError(t, err)
			require.Equal(t, int64(1), n)
		}},
		"customer unshared, then shared again": {stop: func(t *testing.T, e *shareEnv, _ *DashboardShareLink) {
			_, err := e.api.ShareDashboard(e.admin("tenant-a"), "plant", []string{"customer:globex"})
			require.NoError(t, err)
		}, restore: func(t *testing.T, e *shareEnv, _ *DashboardShareLink) {
			_, err := e.api.ShareDashboard(e.admin("tenant-a"), "plant", []string{"customer:acme"})
			require.NoError(t, err)
		}},
		"share row removed by the customer-deletion reconciler": {stop: func(t *testing.T, e *shareEnv, _ *DashboardShareLink) {
			_, err := e.api.DeleteSharesOfEntity(core.WithTenant(context.Background(), "tenant-a"), "CUSTOMER", "acme", e.now.Add(time.Hour))
			require.NoError(t, err)
		}},
		"dashboard deleted and created again": {stop: func(t *testing.T, e *shareEnv, _ *DashboardShareLink) {
			_, err := e.api.DeleteDashboard(e.admin("tenant-a"), "plant")
			require.NoError(t, err)
		}, restore: func(t *testing.T, e *shareEnv, _ *DashboardShareLink) {
			e.publish(t, "tenant-a", "plant", shareDefinition, "acme")
		}},
		"dashboard deleted by a pod that does not revoke links": {stop: func(t *testing.T, e *shareEnv, link *DashboardShareLink) {
			// A previous-release pod deletes the rows and writes nothing to the link table.
			db := e.db.WithContext(core.WithTenant(context.Background(), "tenant-a")).Unscoped()
			require.NoError(t, db.Where("dashboard_id = ?", link.DashboardID).Delete(&DashboardVersion{}).Error)
			require.NoError(t, e.db.WithContext(core.WithTenant(context.Background(), "tenant-a")).
				Where("dashboard_id = ?", link.DashboardID).Delete(&DashboardShare{}).Error)
			require.NoError(t, db.Where("id = ?", link.DashboardID).Delete(&Dashboard{}).Error)
		}, restore: func(t *testing.T, e *shareEnv, _ *DashboardShareLink) {
			e.publish(t, "tenant-a", "plant", shareDefinition, "acme")
		}},
		"version row gone while the dashboard stays": {stop: func(t *testing.T, e *shareEnv, link *DashboardShareLink) {
			require.NoError(t, e.db.WithContext(core.WithTenant(context.Background(), "tenant-a")).Unscoped().
				Where("id = ?", link.VersionID).Delete(&DashboardVersion{}).Error)
		}},
		"device-management answers for another customer incarnation": {stop: func(t *testing.T, e *shareEnv, _ *DashboardShareLink) {
			e.owners.customers["tenant-a/acme"] = 778
			e.owners.ignorePin = true
		}},
		"share replaced by a pod that does not revoke links": {stop: func(t *testing.T, e *shareEnv, link *DashboardShareLink) {
			// A previous-release pod re-saves the audience by deleting and re-inserting every row.
			db := e.db.WithContext(core.WithTenant(context.Background(), "tenant-a"))
			require.NoError(t, db.Where("dashboard_id = ?", link.DashboardID).Delete(&DashboardShare{}).Error)
			require.NoError(t, db.Create(&DashboardShare{DashboardID: link.DashboardID, AnchorKind: "customer",
				AnchorToken: "acme", CreatedAt: link.ShareSince.Add(time.Minute)}).Error)
		}},
		"customer re-created under the same token": {stop: func(t *testing.T, e *shareEnv, _ *DashboardShareLink) {
			e.owners.customers["tenant-a/acme"] = 777
		}},
		"issuer lost the standing, then got it back": {stop: func(t *testing.T, e *shareEnv, _ *DashboardShareLink) {
			delete(e.issuers.grants, "tenant-a/pat@a.invalid")
		}, restore: func(t *testing.T, e *shareEnv, _ *DashboardShareLink) {
			e.issuers.grants["tenant-a/pat@a.invalid"] = "grant-a-restored"
		}},
		"expired": {stop: func(t *testing.T, e *shareEnv, _ *DashboardShareLink) {
			e.now = e.now.Add(ShareLinkDefaultTTL + time.Second)
		}},
		"tenant no longer enabled": {stop: func(t *testing.T, e *shareEnv, _ *DashboardShareLink) {
			e.api.ShareLinks.Tenants = map[string]bool{"tenant-b": true}
		}},
		"tenant deleted": {stop: func(t *testing.T, e *shareEnv, _ *DashboardShareLink) {
			e.api.TenantDeleted = func(tenant string) bool { return tenant == "tenant-a" }
		}},
		"key epoch moved": {stop: func(t *testing.T, e *shareEnv, _ *DashboardShareLink) {
			key, err := credential.DeriveShareLinkKey(bytes.Repeat([]byte{3}, 32), "2")
			require.NoError(t, err)
			e.api.ShareLinks.Key = key
		}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newShareEnv(t)
			link, cred := e.issue(t, "tenant-a")
			_, credB := e.issue(t, "tenant-b")
			e.board(t, cred)
			c.stop(t, e, link)
			e.unavailable(t, cred, name)
			if c.restore != nil {
				c.restore(t, e, link)
				e.unavailable(t, cred, name+" (restored)")
			}
			if name != "expired" && name != "key epoch moved" {
				e.board(t, credB) // the other tenant's link is untouched
			}
		})
	}
}

func TestPublicShareKeepsTheVersionItWasIssuedFor(t *testing.T) {
	e := newShareEnv(t)
	_, cred := e.issue(t, "tenant-a")
	before := e.board(t, cred)
	ctx := e.admin("tenant-a")
	next := strings.Replace(shareDefinition, "Plant floor", "New floor plan", 1)
	_, err := e.api.UpdateDashboard(ctx, "plant", &DashboardUpdateRequest{
		Definition: dcgraphql.OptionalString{Set: true, Value: &next},
	}, nil)
	require.NoError(t, err)
	_, _, err = e.api.PublishDashboard(ctx, "plant", nil, nil, "author", nil)
	require.NoError(t, err)
	after := e.board(t, cred)
	require.JSONEq(t, string(before.Payload), string(after.Payload), "publishing moved the link off its version")
	require.Equal(t, before.Series, after.Series)
	// Re-saving the same audience keeps the share row, and with it the link.
	_, err = e.api.ShareDashboard(ctx, "plant", []string{"customer:acme", "customer:globex"})
	require.NoError(t, err)
	e.board(t, cred)
}

func TestShareLinkTTLIsOneDayByDefaultAndAtMostOneWeek(t *testing.T) {
	e := newShareEnv(t)
	link, _ := e.issue(t, "tenant-a")
	require.Equal(t, e.now.Add(24*time.Hour), link.ExpiresAt)

	week := 7 * 24 * time.Hour
	link, _, err := e.api.CreateDashboardShareLink(e.admin("tenant-a"), "plant", "acme", 1, &week)
	require.NoError(t, err)
	require.Equal(t, e.now.Add(week), link.ExpiresAt)
	tooLong := week + time.Second
	_, _, err = e.api.CreateDashboardShareLink(e.admin("tenant-a"), "plant", "acme", 1, &tooLong)
	require.ErrorContains(t, err, "at most 7 days")
}

// The ownership answer describes the snapshot read before the peer call.
func TestCreateShareLinkRechecksStateAfterEligibility(t *testing.T) {
	for _, change := range []string{"replace", "publish", "unshare"} {
		t.Run(change, func(t *testing.T) {
			e := newShareEnv(t)
			ctx := e.admin("tenant-a")
			original, _, err := e.api.PublishedDashboard(ctx, "plant")
			require.NoError(t, err)
			changed := false
			e.owners.afterEligibility = func() {
				changed = true
				switch change {
				case "replace":
					ok, err := e.api.DeleteDashboard(ctx, "plant")
					require.NoError(t, err)
					require.True(t, ok)
					e.publish(t, "tenant-a", "plant", defB, "acme")
				case "publish":
					_, _, err := e.api.PublishDashboard(ctx, "plant", nil, nil, "author", nil)
					require.NoError(t, err)
				case "unshare":
					_, err := e.api.ShareDashboard(ctx, "plant", nil)
					require.NoError(t, err)
				}
			}

			link, credential, err := e.api.CreateDashboardShareLink(ctx, "plant", "acme", 1, nil)
			require.True(t, changed)
			require.Error(t, err)
			require.Nil(t, link)
			require.Empty(t, credential)
			for _, row := range []any{&DashboardShareLink{}, &DashboardShareLinkAudit{}, &DashboardNote{}} {
				var n int64
				require.NoError(t, e.api.RDB.DB(ctx).Model(row).Count(&n).Error)
				require.Zero(t, n)
			}
			current, snapshot, err := e.api.PublishedDashboard(ctx, "plant")
			require.NoError(t, err)
			if change == "replace" {
				require.NotEqual(t, original.ID, current.ID)
				require.JSONEq(t, defB, string(snapshot.Definition))
			} else {
				require.Equal(t, original.ID, current.ID)
			}
			if change == "publish" {
				require.EqualValues(t, 2, snapshot.Version)
			} else {
				require.EqualValues(t, 1, snapshot.Version)
			}
			shares, err := e.api.SharesOf(ctx, current.ID)
			require.NoError(t, err)
			if change == "unshare" {
				require.Empty(t, shares[current.ID])
			} else {
				require.Equal(t, []string{"customer:acme"}, shares[current.ID])
			}
		})
	}
}

func TestSingleRevokeWinsBeforeBulkUpdate(t *testing.T) {
	checkSingleAndBulkRevoke(t, newShareEnv(t))
}

func checkSingleAndBulkRevoke(t *testing.T, e *shareEnv) {
	t.Helper()
	ctx, cancel := context.WithTimeout(e.admin("tenant-a"), 10*time.Second)
	defer cancel()
	first, one := e.issue(t, "tenant-a")
	second, two := e.issue(t, "tenant-a")
	// Interleave immediately before the bulk UPDATE, after any candidate
	// selection. PostgreSQL uses another session. SQLite models the same
	// visible change with a savepoint on its single in-memory connection.
	fired := false
	require.NoError(t, e.db.Callback().Update().Before("gorm:update").Register("test:single_revoke", func(tx *gorm.DB) {
		if fired || tx.Statement.Schema == nil || tx.Statement.Schema.Name != "DashboardShareLink" {
			return
		}
		fired = true
		single := e.api
		if tx.Dialector.Name() == "sqlite" {
			single = NewApi(&rdb.RdbManager{Database: tx.Session(&gorm.Session{NewDB: true, Initialized: true})})
			single.ShareLinks = e.api.ShareLinks
		}
		_, err := single.RevokeDashboardShareLink(ctx, first.ID)
		require.NoError(t, err)
	}))
	n, err := e.api.RevokeDashboardShareLinks(ctx, "plant")
	require.NoError(t, err)
	require.True(t, fired)
	assert.EqualValues(t, 1, n)
	var audits []DashboardShareLinkAudit
	require.NoError(t, e.api.RDB.DB(ctx).Where("action = ?", "revoked").Find(&audits).Error)
	var ids []string
	for _, audit := range audits {
		ids = append(ids, audit.LinkID)
	}
	assert.ElementsMatch(t, []string{first.ID, second.ID}, ids)
	for _, credential := range []string{one, two} {
		_, err := e.api.OpenShareLink(t.Context(), credential)
		require.ErrorIs(t, err, ErrShareLinkUnavailable)
	}
}

func TestShareRemovalRollsBackWithLinkRevocation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		remove func(*shareEnv, context.Context) error
	}{
		{"unshare customer", func(e *shareEnv, ctx context.Context) error {
			_, err := e.api.ShareDashboard(ctx, "plant", nil)
			return err
		}},
		{"delete dashboard", func(e *shareEnv, ctx context.Context) error {
			_, err := e.api.DeleteDashboard(ctx, "plant")
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newShareEnv(t)
			link, cred := e.issue(t, "tenant-a")
			e.board(t, cred)
			auditErr := errors.New("test revocation audit failed")
			require.NoError(t, e.db.Callback().Create().Before("gorm:create").Register("test:refuse_share_audit", func(tx *gorm.DB) {
				if tx.Statement.Table == "dashboard_share_link_audits" {
					_ = tx.AddError(auditErr)
				}
			}))

			require.ErrorIs(t, tc.remove(e, e.admin("tenant-a")), auditErr)
			e.board(t, cred)
			opened, err := e.api.OpenShareLink(context.Background(), cred)
			require.NoError(t, err)
			require.Equal(t, link.ShareSince, opened.ShareSince)
			require.Nil(t, opened.RevokedAt)
		})
	}
}

func TestPublicShareAnswersUnknownAndMalformedCredentialsAlike(t *testing.T) {
	e := newShareEnv(t)
	_, cred := e.issue(t, "tenant-a")
	other, _, err := e.api.ShareLinks.Key.NewShareLinkCredential()
	require.NoError(t, err)
	for name, presented := range map[string]string{
		"none": "", "garbage": "abc", "well-formed but unknown": other, "truncated": cred[:len(cred)-2],
		"another key's": "dcsl1_" + strings.Repeat("A", 43),
	} {
		e.unavailable(t, presented, name)
	}
	require.Zero(t, e.readings.asked, "an unopened link reached a reader")
}

func TestPublicShareRequestsAreOnlyTheThreeDocuments(t *testing.T) {
	e := newShareEnv(t)
	_, cred := e.issue(t, "tenant-a")
	ids := []string{}
	for _, s := range e.board(t, cred).Series {
		ids = append(ids, s.ID)
	}
	introspect, _ := json.Marshal(map[string]any{"query": "{ __schema { types { name } } }"})
	alias, _ := json.Marshal(map[string]any{"query": strings.Replace(SharedDashboardDocument, "sharedDashboard {", "a: sharedDashboard {", 1)})
	extra, _ := json.Marshal(map[string]any{"query": SharedLatestDocument, "variables": map[string]any{"seriesIds": ids[:1], "tenant": "tenant-b"}})
	both, _ := json.Marshal(map[string]any{"id": "sharedDashboard", "query": SharedDashboardDocument})
	dup, _ := json.Marshal(map[string]any{"query": SharedLatestDocument, "variables": map[string]any{"seriesIds": []string{ids[0], ids[0]}}})
	for name, body := range map[string]string{
		"introspection": string(introspect), "alias": string(alias), "unknown variable": string(extra),
		"id and query": string(both), "repeated series": string(dup), "latest preset as history": historyBody("", ids[0]),
		"unknown preset": historyBody("WEEK", ids[0]), "two bodies": dashboardBody() + dashboardBody(),
		"not a uuid": latestBody("pump-1"),
	} {
		require.Equal(t, http.StatusBadRequest, e.call(t, cred, body).status, name)
	}
	r := httptest.NewRequest(http.MethodGet, sharelink.PublicPath, nil)
	w := httptest.NewRecorder()
	e.handler.ServeHTTP(w, r)
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)
	persisted, _ := json.Marshal(map[string]any{"id": "sharedLatest", "variables": map[string]any{"seriesIds": ids[:1]}})
	require.Equal(t, http.StatusOK, e.call(t, cred, string(persisted)).status, "a persisted id")
	a := e.call(t, cred, dashboardBody())
	for header, want := range map[string]string{"Cache-Control": "no-store", "Referrer-Policy": "no-referrer",
		"X-Content-Type-Options": "nosniff"} {
		require.Equal(t, want, a.header.Get(header), header)
	}
	require.Contains(t, a.header.Get("Content-Security-Policy"), "frame-ancestors 'none'")
}

func TestPublicShareCredentialCannotRequestDashboardMutation(t *testing.T) {
	e := newShareEnv(t)
	_, cred := e.issue(t, "tenant-a")
	const body = `{"query":"mutation { revokeDashboardShareLinks(token: \"plant\") }"}`
	require.Equal(t, http.StatusBadRequest, e.call(t, cred, body).status)
	e.board(t, cred)
}

func TestPublicShareRejectsBodiesOverFourKiB(t *testing.T) {
	e := newShareEnv(t)
	_, cred := e.issue(t, "tenant-a")
	body := dashboardBody()
	atLimit := body + strings.Repeat(" ", 4096-len(body))
	require.Equal(t, http.StatusOK, e.call(t, cred, atLimit).status)
	require.Equal(t, http.StatusBadRequest, e.call(t, cred, atLimit+" ").status)
}

type publicBodyReadProbe struct {
	read bool
}

func (p *publicBodyReadProbe) Read([]byte) (int, error) {
	p.read = true
	return 0, io.EOF
}

func TestPublicShareRationsBySourceBeforeReadingAnything(t *testing.T) {
	e := newShareEnv(t)
	issuerCalls := e.issuers.calls
	refused := 0
	for i := 0; i < publicSourceLimits.Burst+5; i++ {
		if e.call(t, "", "not json").status == http.StatusTooManyRequests {
			refused++
		}
	}
	require.Equal(t, 5, refused, "the source limit did not hold one address to its burst")
	require.Equal(t, issuerCalls, e.issuers.calls)

	probe := &publicBodyReadProbe{}
	limited := httptest.NewRequest(http.MethodPost, sharelink.PublicPath, probe)
	limited.RemoteAddr = "198.51.100.7:4000"
	blocked := httptest.NewRecorder()
	e.handler.ServeHTTP(blocked, limited)
	require.Equal(t, http.StatusTooManyRequests, blocked.Code)
	require.False(t, probe.read, "a throttled request body was read")

	// Another address is not affected: there is no global bucket to drain.
	r := httptest.NewRequest(http.MethodPost, sharelink.PublicPath, strings.NewReader("not json"))
	r.RemoteAddr = "203.0.113.9:4000"
	w := httptest.NewRecorder()
	e.handler.ServeHTTP(w, r)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestPublicShareHoldsALinkToItsBudget(t *testing.T) {
	e := newShareEnv(t)
	link, cred := e.issue(t, "tenant-a")
	ctx := core.WithTenant(context.Background(), "tenant-a")
	require.NoError(t, e.api.chargeShareBudget(ctx, "link:"+link.ID, shareLinkBudget-1, shareLinkBudget, e.now))
	require.Equal(t, http.StatusOK, e.call(t, cred, dashboardBody()).status)
	a := e.call(t, cred, dashboardBody())
	require.Equal(t, http.StatusTooManyRequests, a.status)
	require.NotEmpty(t, a.header.Get("Retry-After"))
	e.now = e.now.Add(time.Minute)
	require.Equal(t, http.StatusOK, e.call(t, cred, dashboardBody()).status, "a new window starts the spend over")
}

func (e *shareEnv) spendPublicLinkBudget(t *testing.T, cred string) {
	t.Helper()
	board := e.board(t, cred)
	body := historyBody("DAY", board.Series[0].ID)
	cost := publicCost(sharedHistoryOp, 1)
	spent := 1
	for ; spent+cost <= shareLinkBudget; spent += cost {
		require.Equal(t, http.StatusOK, e.call(t, cred, body).status)
	}
	for ; spent < shareLinkBudget; spent++ {
		require.Equal(t, http.StatusOK, e.call(t, cred, dashboardBody()).status)
	}
}

func TestPublicShareLinkRefusalLeavesTenantBudgetForOtherLinks(t *testing.T) {
	e := newShareEnv(t)
	_, spent := e.issue(t, "tenant-a")
	_, other := e.issue(t, "tenant-a")
	// Leave room for the first link's whole allowance and one request to the other link.
	require.NoError(t, e.api.chargeShareBudget(t.Context(), "tenant:tenant-a", shareTenantBudget-shareLinkBudget-1, shareTenantBudget, e.now))
	e.spendPublicLinkBudget(t, spent)
	// A second replica has a fresh in-memory limiter and shares the same store.
	e.handler = e.api.PublicShareHandler(nil)
	require.Equal(t, http.StatusTooManyRequests, e.call(t, spent, dashboardBody()).status)
	require.Equal(t, http.StatusOK, e.call(t, other, dashboardBody()).status)
}

func TestPublicShareSpentLocalBudgetSkipsGrantLookup(t *testing.T) {
	e := newShareEnv(t)
	link, cred := e.issue(t, "tenant-a")
	_, other := e.issue(t, "tenant-a")
	e.spendPublicLinkBudget(t, cred)
	lookups := 0
	require.NoError(t, e.db.Callback().Query().Before("gorm:query").Register("test:count_share_lookups", func(tx *gorm.DB) {
		if tx.Statement.Table == "dashboard_share_links" && core.IsSystemContext(tx.Statement.Context) {
			lookups++
		}
	}))
	issuerCalls := e.issuers.calls
	require.Equal(t, http.StatusTooManyRequests, e.call(t, cred, dashboardBody()).status)
	require.Zero(t, lookups, "a throttled request ran the grant lookup")
	require.Equal(t, issuerCalls, e.issuers.calls, "a throttled request reached the issuer peer")
	require.Equal(t, http.StatusOK, e.call(t, other, dashboardBody()).status)

	_, err := e.api.RevokeDashboardShareLink(e.admin("tenant-a"), link.ID)
	require.NoError(t, err)
	lookups = 0
	e.now = e.now.Add(time.Minute)
	e.unavailable(t, cred, "revoked behind the limiter")
	require.Equal(t, 1, lookups, "the new window must check the live row")
}

func TestShareOpenBudgetOlderClockCannotReopenSpentWindow(t *testing.T) {
	budget := newShareOpenBudget(1)
	now := time.Unix(1_800_000_000, 0)
	budget.spend("live", shareLinkBudget, now)

	require.False(t, budget.allow("live", 1, now.Add(-time.Minute)))
	require.Equal(t, shareOpenWindow{digest: "live", minute: now.Unix() / 60, spent: shareLinkBudget},
		*budget.byDigest["live"].Value.(*shareOpenWindow))
	require.False(t, budget.allow("live", 1, now))
	require.True(t, budget.allow("live", 1, now.Add(time.Minute)))
}

func TestShareOpenBudgetEvictsLeastRecentlyUsedDigest(t *testing.T) {
	budget := newShareOpenBudget(3)
	now := time.Unix(1_800_000_000, 0)
	budget.spend("active", shareLinkBudget, now)
	budget.spend("idle", shareLinkBudget, now)
	budget.spend("third", 1, now)
	require.False(t, budget.allow("active", 1, now), "a spent link was admitted")
	require.True(t, budget.allow("active", 1, now.Add(time.Minute)), "a new window starts the spend over")

	budget.spend("active", 1, now) // touches "active", leaving "idle" the least recently used
	budget.spend("new", 1, now)
	require.Len(t, budget.byDigest, 3)
	require.NotContains(t, budget.byDigest, "idle", "the least recently used digest was retained")
	require.True(t, budget.allow("idle", 1, now), "an evicted digest starts over")
	require.False(t, budget.allow("active", 1, now), "the active digest lost its existing counter")
}

func TestShareOpenBudgetAllowChangesNothing(t *testing.T) {
	budget := newShareOpenBudget(1)
	now := time.Unix(1_800_000_000, 0)
	budget.spend("live", shareLinkBudget, now)
	for i := range 3 {
		require.True(t, budget.allow("unknown-"+strconv.Itoa(i), 1, now))
	}
	require.Len(t, budget.byDigest, 1)
	require.False(t, budget.allow("live", 1, now), "asking about unknown digests evicted a tracked link")
}

// A stranger presenting fresh well-formed credentials that name no link must not grow the
// in-memory budget or push a spent link out of it, which would hand that link a new window here.
func TestPublicShareUnknownCredentialsDoNotEvictASpentLink(t *testing.T) {
	e := newShareEnv(t)
	_, cred := e.issue(t, "tenant-a")
	budget := newShareOpenBudget(1)
	e.handler = e.api.publicShareHandler(nil, budget)
	e.spendPublicLinkBudget(t, cred)
	require.Len(t, budget.byDigest, 1)
	for range 3 {
		unknown, _, err := e.api.ShareLinks.Key.NewShareLinkCredential()
		require.NoError(t, err)
		e.unavailable(t, unknown, "an unknown credential")
	}
	require.Len(t, budget.byDigest, 1, "an unknown credential was tracked")
	issuerCalls := e.issuers.calls
	require.Equal(t, http.StatusTooManyRequests, e.call(t, cred, dashboardBody()).status)
	require.Equal(t, issuerCalls, e.issuers.calls, "the spent link reached the grant check")
}

func TestPublicShareSharesTenantBudgetAcrossLinksAndReplicas(t *testing.T) {
	e := newShareEnv(t)
	_, first := e.issue(t, "tenant-a")
	_, second := e.issue(t, "tenant-a")
	_, otherTenant := e.issue(t, "tenant-b")
	board := e.board(t, first)
	ctx := core.WithTenant(context.Background(), "tenant-a")
	// The board cost one unit. Leave exactly two units for a latest read of one series.
	require.NoError(t, e.api.chargeShareBudget(ctx, "tenant:tenant-a", shareTenantBudget-3, shareTenantBudget, e.now))
	require.Equal(t, http.StatusOK, e.call(t, first, latestBody(board.Series[0].ID)).status)
	require.Len(t, e.readings.asked, 1)

	replica := NewApi(e.api.RDB)
	replica.ShareLinks = e.api.ShareLinks
	e.handler = replica.PublicShareHandler(nil)
	ownerCalls := len(e.owners.asked)
	require.Equal(t, http.StatusTooManyRequests, e.call(t, second, dashboardBody()).status)
	require.Len(t, e.owners.asked, ownerCalls, "a throttled request reached the ownership reader")
	e.board(t, otherTenant)
}

func TestShareBudgetOlderClockCannotResetTheCurrentWindow(t *testing.T) {
	e := newShareEnv(t)
	ctx := context.Background()
	bucket := "link:clock-skew"
	older := e.now.Add(-time.Minute)
	require.NoError(t, e.api.chargeShareBudget(ctx, bucket, 1, 2, e.now))
	require.NoError(t, e.api.chargeShareBudget(ctx, bucket, 1, 2, older))
	require.ErrorIs(t, e.api.chargeShareBudget(ctx, bucket, 1, 2, e.now), errShareThrottled)

	var stored DashboardShareBudget
	require.NoError(t, e.db.Where("bucket = ?", bucket).Take(&stored).Error)
	require.Equal(t, e.now.Unix()/60, stored.WindowMinute)
	require.EqualValues(t, 2, stored.Spent)
	require.EqualValues(t, 2, stored.Admitted)
	require.EqualValues(t, 1, stored.Throttled)
}

func TestPublicShareReadsOnlyTheSelectedManifestBindings(t *testing.T) {
	e := newShareEnv(t)
	link, cred := e.issue(t, "tenant-a")
	_, other := e.issue(t, "tenant-a")
	otherBoard := e.board(t, other)
	require.Equal(t, http.StatusNotFound, e.call(t, cred, latestBody(otherBoard.Series[0].ID)).status)
	require.Empty(t, e.readings.asked)

	var manifest []shareSeries
	require.NoError(t, json.Unmarshal(link.Manifest, &manifest))
	require.Len(t, manifest, 3)
	flow, temp := manifest[2], manifest[0]
	e.owners.devices["tenant-a/acme"]["valve-1"] = ownedDevice{id: 102, since: e.now.Add(-time.Hour)}
	a := e.call(t, cred, historyBody("DAY", flow.ID, temp.ID))
	require.Equal(t, http.StatusOK, a.status, "%s", a.body)
	require.Equal(t, []sharelink.ReadingsInput{{Preset: sharelink.Day, Series: []sharelink.SeriesRead{
		{DeviceToken: "valve-1", Measurement: "flow", ReadableFrom: e.now.Add(-time.Hour)},
		{DeviceToken: "pump-1", Measurement: "temp", ReadableFrom: e.now.Add(-48 * time.Hour)},
	}}}, e.readings.asked)
	var data struct {
		SharedHistory []publicHistory `json:"sharedHistory"`
	}
	require.NoError(t, json.Unmarshal(a.body["data"], &data))
	require.Len(t, data.SharedHistory, 2)
	require.Equal(t, flow.ID, data.SharedHistory[0].SeriesID)
	require.Equal(t, temp.ID, data.SharedHistory[1].SeriesID)
}

func TestShareLinkListAndRevokeStayInTheirTenant(t *testing.T) {
	e := newShareEnv(t)
	linkA, _ := e.issue(t, "tenant-a")
	_, credB := e.issue(t, "tenant-b")
	_, err := e.api.RevokeDashboardShareLink(e.admin("tenant-b"), linkA.ID)
	require.True(t, errors.Is(err, gorm.ErrRecordNotFound), "tenant-b revoked tenant-a's link: %v", err)
	e.board(t, credB)
	listed, err := e.api.DashboardShareLinks(e.admin("tenant-b"), "plant", 0)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.NotEqual(t, linkA.ID, listed[0].ID)
	require.Empty(t, listed[0].Digest)
	require.Empty(t, listed[0].IssuerGrant)
	require.Empty(t, listed[0].Payload)
}

func TestPublicShareBelievesForwardingOnlyFromTrustedProxies(t *testing.T) {
	e := newShareEnv(t)
	e.handler = e.api.PublicShareHandler([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")})
	status := func(peer, forwarded string) int {
		r := httptest.NewRequest(http.MethodPost, sharelink.PublicPath, strings.NewReader("not json"))
		r.RemoteAddr = peer + ":4000"
		if forwarded != "" {
			r.Header.Set("X-Forwarded-For", forwarded)
		}
		w := httptest.NewRecorder()
		e.handler.ServeHTTP(w, r)
		return w.Code
	}
	// Through the trusted proxy, one client spends its own allowance...
	for i := 0; i < publicSourceLimits.Burst; i++ {
		require.Equal(t, http.StatusBadRequest, status("10.1.2.3", "198.51.100.7"))
	}
	require.Equal(t, http.StatusTooManyRequests, status("10.1.2.3", "198.51.100.7"))
	// ...and the next client through the same proxy still has its own.
	require.Equal(t, http.StatusBadRequest, status("10.1.2.3", "198.51.100.8"))
	// An untrusted peer's forwarding header is ignored: it cannot claim a fresh address.
	for i := 0; i < publicSourceLimits.Burst; i++ {
		require.Equal(t, http.StatusBadRequest, status("203.0.113.5", "198.51.100.200"))
	}
	require.Equal(t, http.StatusTooManyRequests, status("203.0.113.5", "198.51.100.201"))
}

func TestShareBudgetsArePrunedWhenIdle(t *testing.T) {
	e := newShareEnv(t)
	ctx := context.Background()
	require.NoError(t, e.api.chargeShareBudget(ctx, "link:old", 1, 10, time.Now().Add(-8*24*time.Hour)))
	require.NoError(t, e.api.chargeShareBudget(ctx, "link:new", 1, 10, time.Now()))
	require.NoError(t, e.api.PruneShareBudgets(ctx))
	var left []DashboardShareBudget
	require.NoError(t, e.db.Find(&left).Error)
	require.Len(t, left, 1)
	require.Equal(t, "link:new", left[0].Bucket)
}

// The link is charged before its tenant, and a link charge is a debit that stands: when the
// tenant's allowance refuses the request, the link's own spend is not handed back. Otherwise a
// holder could hammer a link whose tenant is spent without the link ever running out, and the
// moment the tenant's window turned over the link would start with a full allowance it had
// already used.
func TestPublicShareKeepsTheLinkDebitWhenTheTenantRefuses(t *testing.T) {
	e := newShareEnv(t)
	link, cred := e.issue(t, "tenant-a")
	ownerCalls, readingCalls := len(e.owners.asked), len(e.readings.asked)
	ctx := core.WithTenant(context.Background(), "tenant-a")
	require.NoError(t, e.api.chargeShareBudget(ctx, "tenant:tenant-a", shareTenantBudget, shareTenantBudget, e.now))

	a := e.call(t, cred, dashboardBody())
	require.Equal(t, http.StatusTooManyRequests, a.status, "%s", a.body)
	require.NotEmpty(t, a.header.Get("Retry-After"))
	require.Len(t, e.owners.asked, ownerCalls, "a request the tenant refused reached the ownership reader")
	require.Len(t, e.readings.asked, readingCalls, "a request the tenant refused reached the readings reader")

	budgets := map[string]DashboardShareBudget{}
	var rows []DashboardShareBudget
	require.NoError(t, e.db.Find(&rows).Error)
	for _, r := range rows {
		budgets[r.Bucket] = r
	}
	linkBudget, ok := budgets["link:"+link.ID]
	require.True(t, ok, "the link's charge was not kept")
	require.Equal(t, publicCost(sharedDashboardOp, 0), linkBudget.Spent, "the link's debit was refunded")
	require.EqualValues(t, 1, linkBudget.Admitted)
	require.EqualValues(t, 0, linkBudget.Throttled)
	require.Equal(t, shareTenantBudget, budgets["tenant:tenant-a"].Spent)
	require.EqualValues(t, 1, budgets["tenant:tenant-a"].Throttled)

	// A second refused request debits the link again: its spend climbs while the tenant is spent.
	require.Equal(t, http.StatusTooManyRequests, e.call(t, cred, dashboardBody()).status)
	var again DashboardShareBudget
	require.NoError(t, e.db.Where("bucket = ?", "link:"+link.ID).Take(&again).Error)
	require.Equal(t, 2*publicCost(sharedDashboardOp, 0), again.Spent)
}

// A link opens on the narrowest public window that covers the board's own range, and on the widest
// one when the range is wider than any.
func TestCompileSharePayloadOpensOnTheBoardsRange(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want sharelink.Preset
	}{
		{"", ""},
		{`null`, ""},
		{`{}`, ""},
		{`{"defaultSeconds":0}`, ""},
		{`{"defaultSeconds":"86400"}`, ""},
		{`{"defaultSeconds":1440}`, sharelink.Hour},
		{`{"defaultSeconds":3600}`, sharelink.Hour},
		{`{"defaultSeconds":3601}`, sharelink.SixHours},
		{`{"defaultSeconds":21600}`, sharelink.SixHours},
		{`{"defaultSeconds":86400}`, sharelink.Day},
		{`{"defaultSeconds":604800}`, sharelink.Day},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			def := shareDefinition
			if tc.raw != "" {
				def = strings.Replace(def, `"canvas": {`, `"timeRange": `+tc.raw+`, "canvas": {`, 1)
			}
			body, _, err := compileSharePayload([]byte(def))
			require.NoError(t, err)
			var payload struct{ Preset sharelink.Preset }
			require.NoError(t, json.Unmarshal(body, &payload))
			require.Equal(t, tc.want, payload.Preset)
		})
	}
}
