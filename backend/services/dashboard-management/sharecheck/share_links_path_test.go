// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sharecheck_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dmgraphql "github.com/devicechain-io/dc-dashboard-management/graphql"
	"github.com/devicechain-io/dc-dashboard-management/model"
	"github.com/devicechain-io/dc-dashboard-management/sharecheck"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// These tests drive a public share link along the path it takes in production, with nothing
// faked between the anonymous request and the peers' answers:
//
//	anonymous POST -> PublicShareHandler -> OpenShareLink (store)
//	    -> SharePeers -> svcclient.Client (a service token minted and signed for the call)
//	    -> sharelink.Peer on each peer (the token verified, the tenant taken from the header)
//	    -> that peer's answer for the tenant it was asked under
//
// and a link is issued and revoked through the served, authenticated GraphQL endpoint: a
// signed tenant access token, verified by the data-plane handler. What stands in for the
// three peer services is only the answer each gives for a tenant, keyed by the tenant the
// sharelink.Peer put in its context. The store queries below those answers have tests of their
// own in device-management and event-management.

const pathSecret = "share-path-secret"

// pathDefinition binds one device by slot default and one directly, as an author would.
const pathDefinition = `{
  "schemaVersion": 3, "title": "Plant",
  "canvas": {"grid": {"columns": 12, "gutter": 8}, "breakpoints": {"base": 0}},
  "slots": {"main": {"type": "device", "label": "Main", "defaultBinding": {"kind": "device", "deviceToken": "pump-1"}}},
  "widgets": [
    {"id": "w-temp", "type": "latest-card", "layout": {"base": {"mode": "grid", "col": 0, "row": 0, "cols": 3, "rows": 2}},
     "datasource": {"kind": "slot", "slot": "main", "measurements": ["temp"]},
     "options": {"measurement": "temp", "unit": "C"}},
    {"id": "w-chart", "type": "timeseries-chart", "layout": {"base": {"mode": "grid", "col": 3, "row": 0, "cols": 9, "rows": 4}},
     "datasource": {"kind": "device", "deviceToken": "valve-1", "measurements": ["pressure"]},
     "options": {"title": "Valve"}}
  ]
}`

// tenantWorld is what one tenant's peers hold. Both tenants use the SAME customer and device
// tokens and measurement names, and differ only in their ids and values, so a read answered
// under the wrong tenant is told apart by its value and by nothing else.
type tenantWorld struct {
	customer int64
	devices  map[string]int64   // token -> id
	values   map[string]float64 // device/measurement -> value
}

type sharePathEnv struct {
	api     *model.Api
	db      *gorm.DB
	public  http.Handler
	graphql http.Handler
	issuer  *auth.Issuer
	now     time.Time

	mu      sync.Mutex
	worlds  map[string]tenantWorld
	grants  map[string]string   // tenant/principal -> grant
	tenants map[string][]string // peer path -> tenant each call was answered under
}

// pathDB opens the store the harness runs on. sqlite here; the integration build runs the same
// tests on PostgreSQL through the migration chain (share_links_path_pg_test.go).
var pathDB = func(t *testing.T) *rdb.RdbManager {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTokenGrammar(db))
	require.NoError(t, db.AutoMigrate(&model.Dashboard{}, &model.DashboardVersion{}, &model.DashboardShare{},
		&model.DashboardShareLink{}, &model.DashboardShareLinkAudit{}, &model.DashboardNote{}, &model.DashboardShareBudget{}))
	return &rdb.RdbManager{Database: db}
}

type everyShareTargetExists struct{}

func (everyShareTargetExists) Missing(context.Context, string, string, []string) ([]string, error) {
	return nil, nil
}

func newSharePathEnv(t *testing.T) *sharePathEnv {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	gate := core.NewReadinessGate()
	require.True(t, gate.MarkReady(auth.NewValidator(&key.PublicKey)))
	e := &sharePathEnv{
		issuer: auth.NewIssuer(key, "user-management", time.Hour, time.Hour),
		// A fractional second, so an instant one microsecond earlier differs in every store.
		now: time.Now().UTC().Truncate(time.Second).Add(500 * time.Millisecond),
		worlds: map[string]tenantWorld{
			"tenant-a": {customer: 100, devices: map[string]int64{"pump-1": 101, "valve-1": 102},
				values: map[string]float64{"pump-1/temp": 11, "valve-1/pressure": 12}},
			"tenant-b": {customer: 200, devices: map[string]int64{"pump-1": 201, "valve-1": 202},
				values: map[string]float64{"pump-1/temp": 21, "valve-1/pressure": 22}},
		},
		grants: map[string]string{
			"tenant-a/pat@a.invalid": strings.Repeat("a", 64),
			"tenant-b/sam@b.invalid": strings.Repeat("b", 64),
		},
		tenants: map[string][]string{},
	}
	validate := sharelink.ServiceValidator(gate)

	// user-management: the service-token mint (a real signed token for whatever subject and
	// authorities the shared secret asks for) and the issuer check.
	um := http.NewServeMux()
	um.HandleFunc(auth.ServiceTokenPath, func(w http.ResponseWriter, r *http.Request) {
		var req auth.ServiceTokenRequest
		if r.Header.Get(auth.ServiceSecretHeader) != pathSecret || json.NewDecoder(r.Body).Decode(&req) != nil {
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		issued, err := e.issuer.IssueService(req.Subject, req.Authorities, uuid.NewString())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: issued.Token, ExpiresAt: issued.ExpiresAt.Unix()})
	})
	um.Handle(sharelink.MemberVerifyPath, sharelink.Peer(validate, auth.MemberVerify, sharelink.MemberVerifyDocument,
		"issuer", sharelink.IssuerInput.Valid, func(ctx context.Context, in sharelink.IssuerInput) (sharelink.IssuerStanding, error) {
			tenant := e.answeredUnder(ctx, sharelink.MemberVerifyPath)
			e.mu.Lock()
			defer e.mu.Unlock()
			grant, ok := e.grants[tenant+"/"+in.Principal]
			return sharelink.IssuerStanding{Qualifies: ok, Grant: grant}, nil
		}))
	umSrv := httptest.NewServer(um)
	t.Cleanup(umSrv.Close)

	// device-management: which of the customer's devices it owns.
	dm := http.NewServeMux()
	dm.Handle(sharelink.EligibilityPath, sharelink.Peer(validate, auth.ShareLinkRead, sharelink.EligibilityDocument,
		"eligibility", sharelink.EligibilityInput.Valid, func(ctx context.Context, in sharelink.EligibilityInput) (sharelink.EligibilityResult, error) {
			world := e.worlds[e.answeredUnder(ctx, sharelink.EligibilityPath)]
			out := sharelink.EligibilityResult{Devices: []sharelink.DeviceEligibility{}}
			if in.Customer.Token != "acme" || world.customer == 0 || (in.Customer.ID != 0 && in.Customer.ID != world.customer) {
				return out, nil
			}
			out.CustomerID = world.customer
			for _, d := range in.Devices {
				id, ok := world.devices[d.Token]
				if ok && (d.ID == 0 || d.ID == id) {
					out.Devices = append(out.Devices, sharelink.DeviceEligibility{ID: id, Token: d.Token, ReadableFrom: e.now.Add(-48 * time.Hour)})
				}
			}
			return out, nil
		}))
	dmSrv := httptest.NewServer(dm)
	t.Cleanup(dmSrv.Close)

	// event-management: the readings of each series.
	em := http.NewServeMux()
	em.Handle(sharelink.ReadingsPath, sharelink.Peer(validate, auth.ShareLinkRead, sharelink.ReadingsDocument,
		"readings", sharelink.ReadingsInput.Valid, func(ctx context.Context, in sharelink.ReadingsInput) ([][]sharelink.Point, error) {
			world := e.worlds[e.answeredUnder(ctx, sharelink.ReadingsPath)]
			out := make([][]sharelink.Point, len(in.Series))
			for i, s := range in.Series {
				out[i] = []sharelink.Point{}
				if v, ok := world.values[s.DeviceToken+"/"+s.Measurement]; ok {
					out[i] = append(out[i], sharelink.Point{Time: e.now.Add(-time.Minute).Truncate(time.Second), Value: v})
				}
			}
			return out, nil
		}))
	emSrv := httptest.NewServer(em)
	t.Cleanup(emSrv.Close)

	host, port := splitAddr(t, umSrv)
	umCfg := config.UserManagementConfiguration{Hostname: host, Port: port, InternalPort: port}
	peers := &sharecheck.SharePeers{
		Issuer:         svcclient.New(umCfg, pathSecret, sharelink.Subject, []string{string(auth.MemberVerify)}),
		Readers:        svcclient.New(umCfg, pathSecret, sharelink.Subject, []string{string(auth.ShareLinkRead)}),
		IssuerURL:      "http://" + umCfg.InternalAddr() + sharelink.MemberVerifyPath,
		EligibilityURL: dmSrv.URL + sharelink.EligibilityPath,
		ReadingsURL:    emSrv.URL + sharelink.ReadingsPath,
	}

	mgr := pathDB(t)
	e.db = mgr.Database
	e.api = model.NewApi(mgr)
	e.api.ShareTargets = everyShareTargetExists{}
	linkKey, err := credential.DeriveShareLinkKey(bytes.Repeat([]byte{7}, 32), "1")
	require.NoError(t, err)
	e.api.ShareLinks = &model.ShareLinkPolicy{
		Tenants: map[string]bool{"tenant-a": true, "tenant-b": true}, Key: linkKey,
		Issuers: peers, Owners: peers, Readings: peers,
		Now: func() time.Time { return e.now },
	}
	e.public = e.api.PublicShareHandler(nil)
	e.graphql = gqlcore.NewHttpHandler(gqlcore.MustParseSchema(dmgraphql.SchemaContent, &dmgraphql.SchemaResolver{}),
		map[gqlcore.ContextKey]interface{}{gqlcore.ContextApiKey: e.api}, gate)

	for _, tenant := range []string{"tenant-a", "tenant-b"} {
		ctx := e.author(tenant)
		_, err := e.api.CreateDashboard(ctx, &model.DashboardCreateRequest{Token: "plant", Definition: pathDefinition})
		require.NoError(t, err)
		_, _, err = e.api.PublishDashboard(ctx, "plant", nil, nil, "author", nil)
		require.NoError(t, err)
		_, err = e.api.ShareDashboard(ctx, "plant", []string{"customer:acme"})
		require.NoError(t, err)
	}
	return e
}

func splitAddr(t *testing.T, srv *httptest.Server) (string, uint32) {
	t.Helper()
	host, raw, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(raw)
	require.NoError(t, err)
	return host, uint32(port)
}

// answeredUnder records, and returns, the tenant a peer is answering under.
func (e *sharePathEnv) answeredUnder(ctx context.Context, path string) string {
	tenant, _ := core.TenantFromContext(ctx)
	e.mu.Lock()
	e.tenants[path] = append(e.tenants[path], tenant)
	e.mu.Unlock()
	return tenant
}

func (e *sharePathEnv) answered(path string) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.tenants[path]...)
}

func principalOf(tenant string) string {
	if tenant == "tenant-a" {
		return "pat@a.invalid"
	}
	return "sam@b.invalid"
}

// author is the in-process context the fixture is set up under.
func (e *sharePathEnv) author(tenant string) context.Context {
	return auth.WithClaims(core.WithTenant(context.Background(), tenant), &auth.Claims{
		TokenType: auth.TokenTypeAccess, Tenant: tenant, Email: principalOf(tenant),
		Authorities: []string{string(auth.DashboardRead), string(auth.DashboardWrite), string(auth.MemberWrite)}})
}

// served sends one GraphQL request through the authenticated data-plane handler under a signed
// access token for the tenant's issuer, and returns its data, failing on any error.
func (e *sharePathEnv) served(t *testing.T, tenant, query string, vars map[string]any, out any) {
	t.Helper()
	issued, err := e.issuer.IssueTenantAccess(tenant, principalOf(tenant), nil,
		[]string{string(auth.DashboardRead), string(auth.DashboardWrite), string(auth.MemberWrite)}, false, uuid.NewString())
	require.NoError(t, err)
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+issued.Token)
	w := httptest.NewRecorder()
	e.graphql.ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var res struct {
		Data   json.RawMessage   `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
	require.Empty(t, res.Errors, w.Body.String())
	require.NoError(t, json.Unmarshal(res.Data, out))
}

type servedLink struct {
	ID        string `json:"id"`
	ExpiresAt string `json:"expiresAt"`
	RevokedAt *string
}

const issueMutation = `mutation($input: DashboardShareLinkInput!) {
  createDashboardShareLink(input: $input) { credential link { id expiresAt revokedAt } } }`

// issue creates a link for the tenant's "acme" through the served API.
func (e *sharePathEnv) issue(t *testing.T, tenant string, ttl time.Duration) (servedLink, string) {
	t.Helper()
	var out struct {
		CreateDashboardShareLink struct {
			Credential string     `json:"credential"`
			Link       servedLink `json:"link"`
		} `json:"createDashboardShareLink"`
	}
	e.served(t, tenant, issueMutation, map[string]any{"input": map[string]any{
		"dashboardToken": "plant", "customerToken": "acme", "version": 1, "expiresInSeconds": int(ttl / time.Second),
	}}, &out)
	require.NotEmpty(t, out.CreateDashboardShareLink.Credential)
	return out.CreateDashboardShareLink.Link, out.CreateDashboardShareLink.Credential
}

type pathAnswer struct {
	status int
	data   json.RawMessage
}

// read sends one anonymous request. extra headers are what a client may add of its own.
func (e *sharePathEnv) read(t *testing.T, cred string, body map[string]any, extra map[string]string) pathAnswer {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, sharelink.PublicPath, bytes.NewReader(raw))
	r.RemoteAddr = "198.51.100.7:4000"
	r.Header.Set("Authorization", "Bearer "+cred)
	for k, v := range extra {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.public.ServeHTTP(w, r)
	var out struct {
		Data json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return pathAnswer{status: w.Code, data: out.Data}
}

func boardRequest() map[string]any { return map[string]any{"query": model.SharedDashboardDocument} }

func latestRequest(ids []string) map[string]any {
	return map[string]any{"query": model.SharedLatestDocument, "variables": map[string]any{"seriesIds": ids}}
}

func historyRequest(ids []string) map[string]any {
	return map[string]any{"query": model.SharedHistoryDocument, "variables": map[string]any{"seriesIds": ids, "preset": "HOUR"}}
}

// seriesOf opens the board and returns its series ids, failing unless every one is available.
func (e *sharePathEnv) seriesOf(t *testing.T, cred string, extra map[string]string) []string {
	t.Helper()
	a := e.read(t, cred, boardRequest(), extra)
	require.Equal(t, http.StatusOK, a.status)
	var data struct {
		SharedDashboard struct {
			Series []struct {
				ID        string `json:"id"`
				Available bool   `json:"available"`
			} `json:"series"`
		} `json:"sharedDashboard"`
	}
	require.NoError(t, json.Unmarshal(a.data, &data))
	ids := []string{}
	for _, s := range data.SharedDashboard.Series {
		require.True(t, s.Available, "series %s is not available", s.ID)
		ids = append(ids, s.ID)
	}
	require.Len(t, ids, 2)
	return ids
}

// values reads latest and history for ids and returns every value each answer carried.
func (e *sharePathEnv) values(t *testing.T, cred string, ids []string, extra map[string]string) (latest, history []float64) {
	t.Helper()
	a := e.read(t, cred, latestRequest(ids), extra)
	require.Equal(t, http.StatusOK, a.status)
	var l struct {
		SharedLatest []struct {
			Sample *sharelink.Point `json:"sample"`
		} `json:"sharedLatest"`
	}
	require.NoError(t, json.Unmarshal(a.data, &l))
	for _, s := range l.SharedLatest {
		require.NotNil(t, s.Sample)
		latest = append(latest, s.Sample.Value)
	}
	h := e.read(t, cred, historyRequest(ids), extra)
	require.Equal(t, http.StatusOK, h.status)
	var hs struct {
		SharedHistory []struct {
			Buckets []sharelink.Point `json:"buckets"`
		} `json:"sharedHistory"`
	}
	require.NoError(t, json.Unmarshal(h.data, &hs))
	for _, s := range hs.SharedHistory {
		for _, b := range s.Buckets {
			history = append(history, b.Value)
		}
	}
	return latest, history
}

// A link of one tenant reads that tenant's devices and nothing else, along the real path,
// even when the other tenant holds the same customer and device tokens and measurement names,
// and even when the anonymous request names the other tenant in the header the peers take
// their tenant from.
func TestSharePathReadsOnlyTheLinksTenantThroughThePeers(t *testing.T) {
	e := newSharePathEnv(t)
	_, credA := e.issue(t, "tenant-a", time.Hour)
	_, credB := e.issue(t, "tenant-b", time.Hour)
	forged := map[string]string{auth.ServiceTenantHeader: "tenant-b"}

	idsA := e.seriesOf(t, credA, forged)
	idsB := e.seriesOf(t, credB, nil)
	for _, extra := range []map[string]string{nil, forged} {
		latest, history := e.values(t, credA, idsA, extra)
		require.ElementsMatch(t, []float64{11, 12}, latest, "tenant-a's link read another tenant's latest values")
		require.ElementsMatch(t, []float64{11, 12}, history, "tenant-a's link read another tenant's history")
	}
	latest, history := e.values(t, credB, idsB, map[string]string{auth.ServiceTenantHeader: "tenant-a"})
	require.ElementsMatch(t, []float64{21, 22}, latest)
	require.ElementsMatch(t, []float64{21, 22}, history)

	// The other tenant's series ids mean nothing to a link, whichever tenant the header names.
	require.Equal(t, http.StatusNotFound, e.read(t, credA, latestRequest(idsB[:1]), forged).status)
	require.Equal(t, http.StatusNotFound, e.read(t, credB, historyRequest(idsA[:1]), nil).status)

	// Every peer answered each link's reads under that link's tenant, and only under it.
	readings := e.answered(sharelink.ReadingsPath)
	require.Equal(t, []string{"tenant-a", "tenant-a", "tenant-a", "tenant-a", "tenant-b", "tenant-b"}, readings)
	for _, path := range []string{sharelink.EligibilityPath, sharelink.MemberVerifyPath} {
		seen := map[string]int{}
		for _, tenant := range e.answered(path) {
			seen[tenant]++
		}
		require.Len(t, seen, 2, path)
		require.Positive(t, seen["tenant-a"], path)
		require.Positive(t, seen["tenant-b"], path)
	}
}

// A link issued through the served API opens until the instant it expires, and not at that
// instant: the board and both reads, one microsecond before and exactly at expiresAt.
func TestSharePathExpiresExactlyAtExpiresAt(t *testing.T) {
	e := newSharePathEnv(t)
	issuedAt := e.now
	link, cred := e.issue(t, "tenant-a", time.Hour)
	expires, err := time.Parse(time.RFC3339Nano, link.ExpiresAt)
	require.NoError(t, err)
	require.True(t, expires.Equal(issuedAt.Add(time.Hour)), "served expiresAt %s, issued at %s", link.ExpiresAt, issuedAt)
	ids := e.seriesOf(t, cred, nil)

	e.now = expires.Add(-time.Microsecond)
	ids = e.seriesOf(t, cred, nil)
	latest, history := e.values(t, cred, ids, nil)
	require.ElementsMatch(t, []float64{11, 12}, latest)
	require.ElementsMatch(t, []float64{11, 12}, history)

	e.now = expires
	for name, body := range map[string]map[string]any{
		"board": boardRequest(), "latest": latestRequest(ids), "history": historyRequest(ids),
	} {
		require.Equal(t, http.StatusNotFound, e.read(t, cred, body, nil).status, "%s opened at expiresAt", name)
	}
}

const (
	revokeMutation    = `mutation($id: ID!) { revokeDashboardShareLink(id: $id) { id revokedAt } }`
	revokeAllMutation = `mutation($token: String!) { revokeDashboardShareLinks(token: $token) }`
	listQuery         = `query($token: String!) { dashboardShareLinks(token: $token) { id revokedAt } }`
)

// A link revoked through the served API is refused on the very next anonymous request, for the
// board and both reads; revoking every link of the dashboard does the same for the rest; and
// neither touches the other tenant's link of the same dashboard token.
func TestSharePathRevocationThroughTheServedAPIRefusesTheNextRead(t *testing.T) {
	e := newSharePathEnv(t)
	first, credFirst := e.issue(t, "tenant-a", time.Hour)
	_, credSecond := e.issue(t, "tenant-a", time.Hour)
	_, credB := e.issue(t, "tenant-b", time.Hour)
	idsFirst := e.seriesOf(t, credFirst, nil)
	idsSecond := e.seriesOf(t, credSecond, nil)
	e.values(t, credFirst, idsFirst, nil)

	var revoked struct {
		RevokeDashboardShareLink servedLink `json:"revokeDashboardShareLink"`
	}
	e.served(t, "tenant-a", revokeMutation, map[string]any{"id": first.ID}, &revoked)
	require.Equal(t, first.ID, revoked.RevokeDashboardShareLink.ID)
	require.NotNil(t, revoked.RevokeDashboardShareLink.RevokedAt)
	refused := func(cred string, ids []string, why string) {
		t.Helper()
		for name, body := range map[string]map[string]any{
			"board": boardRequest(), "latest": latestRequest(ids), "history": historyRequest(ids),
		} {
			require.Equal(t, http.StatusNotFound, e.read(t, cred, body, nil).status, "%s: %s still answered", why, name)
		}
	}
	refused(credFirst, idsFirst, "revoked link")
	e.values(t, credSecond, idsSecond, nil)

	var all struct {
		RevokeDashboardShareLinks int `json:"revokeDashboardShareLinks"`
	}
	e.served(t, "tenant-a", revokeAllMutation, map[string]any{"token": "plant"}, &all)
	require.Equal(t, 1, all.RevokeDashboardShareLinks, "the one live link left")
	refused(credSecond, idsSecond, "every link revoked")

	var listed struct {
		DashboardShareLinks []servedLink `json:"dashboardShareLinks"`
	}
	e.served(t, "tenant-a", listQuery, map[string]any{"token": "plant"}, &listed)
	require.Len(t, listed.DashboardShareLinks, 2)
	for _, l := range listed.DashboardShareLinks {
		require.NotNil(t, l.RevokedAt, "link %s is listed as live", l.ID)
	}
	e.seriesOf(t, credB, nil) // the other tenant's link of the same dashboard token is untouched
}
