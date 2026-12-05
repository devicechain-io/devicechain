// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type publicTestReader struct {
	eligibility sharelink.Eligibility
	eligible    bool
	err         error
	tenant      string
	bounded     bool
	input       sharelink.Read
	reads       int
	points      [][]sharelink.Point
}

func (f *publicTestReader) Eligible(ctx context.Context, tenant string, input sharelink.Eligibility) (bool, error) {
	f.tenant, f.eligibility = tenant, input
	_, f.bounded = ctx.Deadline()
	return f.eligible, f.err
}

func (f *publicTestReader) Measurements(_ context.Context, _ string, input sharelink.Read) ([][]sharelink.Point, error) {
	f.input = input
	f.reads++
	return f.points, nil
}

func shareBudgetFixture(t *testing.T, api *Api) {
	t.Helper()
	require.NoError(t, api.RDB.Database.Exec(`CREATE TABLE dashboard_share_budgets (
		bucket text PRIMARY KEY, window_minute bigint NOT NULL, spent bigint NOT NULL,
		admitted bigint NOT NULL, throttled bigint NOT NULL, allowed boolean NOT NULL)`).Error)
}

func postPublic(t *testing.T, handler http.Handler, credential, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, sharelink.PublicPath, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+credential)
	// An anonymous browser's headers cannot choose the tenant.
	req.Header.Set(auth.ServiceTenantHeader, "another")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	return res
}

func TestPublicShareWireUsesPinnedGrantAcrossReplicas(t *testing.T) {
	api, _ := newShareLinkTestAPI(t)
	shareBudgetFixture(t, api)
	admin := shareLinkAdminContext("acme")
	plantSharedBoard(t, api, admin)
	link, url, err := api.CreateDashboardShareLink(admin, "board", "works", 1, nil)
	require.NoError(t, err)
	secret := strings.TrimPrefix(url, "/dash#share=")
	var manifest []shareSeries
	require.NoError(t, json.Unmarshal(link.Manifest, &manifest))
	require.Len(t, manifest, 1)
	id := manifest[0].ID
	f := &publicTestReader{eligible: true, points: [][]sharelink.Point{{{
		Time: time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC), Value: 23,
	}}}}
	handler := api.PublicShareHandler(f, nil)
	replica := NewApi(api.RDB)
	replica.ShareLinkPolicy = api.ShareLinkPolicy
	other := replica.PublicShareHandler(f, nil)
	board := `{"id":"sharedDashboard"}`
	latest := `{"id":"sharedLatest","variables":{"seriesIds":["` + id + `"]}}`
	history := `{"id":"sharedHistory","variables":{"seriesIds":["` + id + `"],"preset":"DAY"}}`
	doc, err := json.Marshal(map[string]string{"query": sharedDashboardDocument})
	require.NoError(t, err)

	_, _, err = api.PublishDashboard(admin, "board", nil, nil, "owner", nil)
	require.NoError(t, err)
	res := postPublic(t, other, secret, string(doc))
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Equal(t, "no-store", res.Header().Get("Cache-Control"))
	require.Equal(t, "no-referrer", res.Header().Get("Referrer-Policy"))
	require.Contains(t, res.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'")
	require.NotContains(t, res.Body.String(), "pump")
	require.NotContains(t, res.Body.String(), "works")
	require.NotContains(t, res.Body.String(), "flow")
	require.NotContains(t, res.Body.String(), secret)
	require.Contains(t, res.Body.String(), id)
	require.Equal(t, "acme", f.tenant)
	require.True(t, f.bounded)
	require.Equal(t, sharelink.Identity{ID: 11, Token: "works"}, f.eligibility.Customer)
	require.Equal(t, []sharelink.Identity{{ID: 21, Token: "pump"}}, f.eligibility.Devices)

	res = postPublic(t, handler, secret, latest)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Contains(t, res.Body.String(), `"value":23`)
	require.Equal(t, sharelink.Read{Customer: sharelink.Identity{ID: 11, Token: "works"},
		Series: []sharelink.Series{{Device: sharelink.Identity{ID: 21, Token: "pump"}, Measurement: "flow"}}}, f.input)
	res = postPublic(t, other, secret, history)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Equal(t, sharelink.Day, f.input.Preset)
	require.Equal(t, 2, f.reads)

	restricted := postPublic(t, other, secret, strings.ReplaceAll(latest, id, uuid.NewString()))
	require.Equal(t, http.StatusNotFound, restricted.Code)
	require.Equal(t, 2, f.reads)
	f.eligible = false
	for _, body := range []string{board, latest, history} {
		res = postPublic(t, other, secret, body)
		require.Equal(t, http.StatusNotFound, res.Code)
		require.Equal(t, restricted.Body.String(), res.Body.String())
	}
	f.eligible = true
	f.err = errors.New("device-management down")
	require.Equal(t, http.StatusNotFound, postPublic(t, handler, secret, board).Code)
	f.err = nil
	require.Equal(t, 2, f.reads)

	// Both ordinary GraphQL planes and the token endpoints authenticate through
	// the instance validator, even while this grant works on the public plane.
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	validator := auth.NewValidator(&key.PublicKey)
	gate := core.NewReadinessGate()
	require.True(t, gate.MarkReady(validator))
	for path, ordinary := range map[string]http.Handler{
		"/graphql":       gqlcore.NewHttpHandler(nil, nil, gate),
		"/admin/graphql": gqlcore.NewAdminHttpHandler(nil, nil, gate),
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"query":"{__typename}"}`))
		req.Header.Set("Authorization", "Bearer "+secret)
		rec := httptest.NewRecorder()
		ordinary.ServeHTTP(rec, req)
		require.Equal(t, http.StatusUnauthorized, rec.Code)
	}
	_, err = validator.Parse(secret)
	require.Error(t, err)
	_, err = validator.ValidateRefresh(secret)
	require.Error(t, err)

	unknown := postPublic(t, handler, strings.Repeat("A", 43), board)
	require.Equal(t, http.StatusNotFound, unknown.Code)
	_, err = api.RevokeDashboardShareLink(admin, link.ID)
	require.NoError(t, err)
	for _, body := range []string{board, latest, history} {
		res = postPublic(t, other, secret, body)
		require.Equal(t, unknown.Code, res.Code)
		require.Equal(t, unknown.Body.String(), res.Body.String())
	}
	require.Equal(t, 2, f.reads)
}

func TestPublicOnlyAcceptsRegisteredOperationsAndBoundedVariables(t *testing.T) {
	id := uuid.NewString()
	var tooMany []string
	for range sharelink.MaxSeries + 1 {
		tooMany = append(tooMany, uuid.NewString())
	}
	lots, err := json.Marshal(tooMany)
	require.NoError(t, err)
	for _, body := range []string{
		`{"operationName":"sharedDashboard","query":"query sharedDashboard { __schema { types { name } } }"}`,
		`{"id":"sharedDashboard","query":"mutation { createDashboard }"}`,
		`{"query":"` + sharedDashboardDocument + ` query Another { __typename }"}`,
		`{"id":"sharedDashboard","variables":{"tenant":"other"}}`,
		`{"id":"sharedLatest","variables":{"seriesIds":["` + id + `"],"deviceToken":"secret"}}`,
		`{"id":"sharedLatest","variables":{"seriesIds":["` + id + `"],"preset":""}}`,
		`{"id":"sharedHistory","variables":{"seriesIds":["` + id + `"],"preset":"WEEK"}}`,
		`{"id":"sharedHistory","variables":{"seriesIds":["` + id + `"]}}`,
		`{"id":"sharedLatest","variables":{"seriesIds":["` + id + `","` + id + `"]}}`,
		`{"id":"sharedLatest","variables":{"seriesIds":` + string(lots) + `}}`,
		`[{"id":"sharedDashboard"}]`,
		`{"id":"sharedDashboard"} {"id":"sharedLatest"}`,
	} {
		req := httptest.NewRequest(http.MethodPost, sharelink.PublicPath, strings.NewReader(body))
		_, _, ok := parsePublicShare(req)
		require.False(t, ok, body)
	}
}

func TestPublicShareProjectionBoundsAndUniformRefusal(t *testing.T) {
	api, _ := newShareLinkTestAPI(t)
	shareBudgetFixture(t, api)
	admin := shareLinkAdminContext("acme")
	plantSharedBoard(t, api, admin)
	link, url, err := api.CreateDashboardShareLink(admin, "board", "works", 1, nil)
	require.NoError(t, err)
	secret := strings.TrimPrefix(url, "/dash#share=")
	f := &publicTestReader{eligible: true}
	handler := api.PublicShareHandler(f, nil)
	get := httptest.NewRecorder()
	handler.ServeHTTP(get, httptest.NewRequest(http.MethodGet, sharelink.PublicPath, nil))
	require.Equal(t, http.StatusMethodNotAllowed, get.Code)

	board := `{"id":"sharedDashboard"}`
	unknown := postPublic(t, handler, strings.Repeat("A", 43), board)
	require.Equal(t, http.StatusNotFound, unknown.Code)
	refused := func(body string) {
		t.Helper()
		res := postPublic(t, handler, secret, body)
		require.Equal(t, unknown.Code, res.Code)
		require.Equal(t, unknown.Body.String(), res.Body.String())
	}
	var manifest []shareSeries
	require.NoError(t, json.Unmarshal(link.Manifest, &manifest))
	id := manifest[0].ID
	f.points = [][]sharelink.Point{make([]sharelink.Point, sharelink.MaxBuckets+1)}
	refused(`{"id":"sharedHistory","variables":{"seriesIds":["` + id + `"],"preset":"DAY"}}`)
	refused(`{"id":"sharedLatest","variables":{"seriesIds":["` + id + `"]}}`)

	db := api.RDB.DB(admin).Model(&DashboardShareLink{}).Where("id = ?", link.ID)
	oversize := `{"text":"` + strings.Repeat("x", sharelink.MaxResponseBytes) + `"}`
	require.NoError(t, db.Update("payload", oversize).Error)
	refused(board)
	require.NoError(t, db.Update("payload", string(link.Payload)).Error)
	delete(api.ShareLinkPolicy.AllowedTenants, "acme")
	refused(board)
}

func TestPublicBudgetsAreSharedAndHistoryCostsMore(t *testing.T) {
	api, _ := newShareLinkTestAPI(t)
	shareBudgetFixture(t, api)
	replica := NewApi(api.RDB)
	ctx := context.Background()
	require.Greater(t, shareRequestCost(sharedHistory, 2), shareRequestCost(sharedLatest, 2))
	require.NoError(t, api.chargeShareBudget(ctx, "link:one", 4, 5))
	// Keep the fixture stable even if the test crosses a real minute boundary.
	require.NoError(t, api.RDB.Database.Exec("UPDATE dashboard_share_budgets SET window_minute = window_minute + 1").Error)
	require.ErrorIs(t, replica.chargeShareBudget(ctx, "link:one", 2, 5), errShareThrottled)
	require.NoError(t, replica.chargeShareBudget(ctx, "link:one", 1, 5))
	require.ErrorIs(t, api.chargeShareBudget(ctx, "link:one", 1, 5), errShareThrottled)
	require.NoError(t, api.chargeShareBudget(ctx, "link:two", 5, 5))
	var count struct{ Admitted, Throttled int }
	require.NoError(t, api.RDB.Database.Raw("SELECT admitted, throttled FROM dashboard_share_budgets WHERE bucket = 'link:one'").Scan(&count).Error)
	require.Equal(t, 2, count.Admitted)
	require.Equal(t, 2, count.Throttled)

	require.NoError(t, api.chargeShareBudget(ctx, "ingress", 600, 600))
	require.NoError(t, api.RDB.Database.Exec("UPDATE dashboard_share_budgets SET window_minute = window_minute + 1 WHERE bucket = 'ingress'").Error)
	res := postPublic(t, replica.PublicShareHandler(nil, nil), "", "invalid body")
	require.Equal(t, http.StatusTooManyRequests, res.Code)
	require.NotEmpty(t, res.Header().Get("Retry-After"))
}

func TestPublicUsesIPTenantAndLinkBudgets(t *testing.T) {
	api, _ := newShareLinkTestAPI(t)
	shareBudgetFixture(t, api)
	admin := shareLinkAdminContext("acme")
	plantSharedBoard(t, api, admin)
	link, url, err := api.CreateDashboardShareLink(admin, "board", "works", 1, nil)
	require.NoError(t, err)
	_, otherURL, err := api.CreateDashboardShareLink(admin, "board", "works", 1, nil)
	require.NoError(t, err)
	secret := strings.TrimPrefix(url, "/dash#share=")
	other := strings.TrimPrefix(otherURL, "/dash#share=")
	handler := api.PublicShareHandler(&publicTestReader{eligible: true}, nil)
	body := `{"id":"sharedDashboard"}`
	fill := func(bucket string, ceiling int) {
		t.Helper()
		require.NoError(t, api.RDB.Database.Exec("DELETE FROM dashboard_share_budgets WHERE bucket = ?", bucket).Error)
		require.NoError(t, api.chargeShareBudget(context.Background(), bucket, ceiling, ceiling))
		require.NoError(t, api.RDB.Database.Exec("UPDATE dashboard_share_budgets SET window_minute = window_minute + 1 WHERE bucket = ?", bucket).Error)
	}
	fill("link:"+link.ID, 300)
	require.Equal(t, http.StatusTooManyRequests, postPublic(t, handler, secret, body).Code)
	require.Equal(t, http.StatusOK, postPublic(t, handler, other, body).Code)
	fill("tenant:acme", 1200)
	require.Equal(t, http.StatusTooManyRequests, postPublic(t, handler, other, body).Code)
	req := httptest.NewRequest(http.MethodPost, sharelink.PublicPath, strings.NewReader("invalid body"))
	fill(shareIPBucket(gqlcore.TrustedSourceAddr(req, nil)), 120)
	require.NoError(t, api.RDB.Database.Exec("DELETE FROM dashboard_share_budgets WHERE bucket = 'ingress'").Error)
	req.Header.Set("X-Forwarded-For", "203.0.113.1")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	var globalCharges int64
	require.NoError(t, api.RDB.Database.Raw("SELECT count(*) FROM dashboard_share_budgets WHERE bucket = 'ingress'").Scan(&globalCharges).Error)
	require.Zero(t, globalCharges, "a refused client must not spend the global budget")
}

type pausedShareBody struct {
	started chan<- struct{}
	release <-chan struct{}
}

type shareDeadlineRecorder struct {
	*httptest.ResponseRecorder
	readDeadline time.Time
}

func (w *shareDeadlineRecorder) SetReadDeadline(deadline time.Time) error {
	w.readDeadline = deadline
	return nil
}

func TestPublicBodyReadHasShortDeadline(t *testing.T) {
	api, _ := newShareLinkTestAPI(t)
	shareBudgetFixture(t, api)
	w := &shareDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	handler := api.PublicShareHandler(nil, nil)
	var remaining time.Duration
	req := httptest.NewRequest(http.MethodPost, sharelink.PublicPath, nil)
	req.Body = shareBodyReadFunc{
		ReadCloser: io.NopCloser(strings.NewReader("invalid")),
		firstRead:  func() { remaining = time.Until(w.readDeadline) },
	}
	handler.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Greater(t, remaining, time.Duration(0))
	require.Less(t, remaining, sharelink.RequestTimeout/2)
}

type shareBodyReadFunc struct {
	io.ReadCloser
	firstRead func()
}

func (b shareBodyReadFunc) Read(p []byte) (int, error) {
	b.firstRead()
	return b.ReadCloser.Read(p)
}

func (b pausedShareBody) Read([]byte) (int, error) {
	b.started <- struct{}{}
	<-b.release
	return 0, io.EOF
}

func TestPublicReadsBodyBeforeTakingWorkSlot(t *testing.T) {
	api, _ := newShareLinkTestAPI(t)
	shareBudgetFixture(t, api)
	admin := shareLinkAdminContext("acme")
	plantSharedBoard(t, api, admin)
	_, url, err := api.CreateDashboardShareLink(admin, "board", "works", 1, nil)
	require.NoError(t, err)
	handler := api.PublicShareHandler(&publicTestReader{eligible: true}, nil)
	started, release := make(chan struct{}, 8), make(chan struct{})
	var work sync.WaitGroup
	defer func() {
		close(release)
		work.Wait()
	}()
	for range 8 {
		req := httptest.NewRequest(http.MethodPost, sharelink.PublicPath, pausedShareBody{started, release})
		work.Go(func() { handler.ServeHTTP(httptest.NewRecorder(), req) })
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("request did not start reading its body")
		}
	}
	res := postPublic(t, handler, strings.TrimPrefix(url, "/dash#share="), `{"id":"sharedDashboard"}`)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
}

type blockingShareReader struct {
	publicTestReader
	started chan struct{}
	release chan struct{}
}

func (f *blockingShareReader) Eligible(ctx context.Context, _ string, _ sharelink.Eligibility) (bool, error) {
	f.started <- struct{}{}
	select {
	case <-f.release:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func TestPublicShareConcurrencyIsBounded(t *testing.T) {
	api, _ := newShareLinkTestAPI(t)
	db, err := api.RDB.Database.DB()
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	shareBudgetFixture(t, api)
	admin := shareLinkAdminContext("acme")
	plantSharedBoard(t, api, admin)
	_, url, err := api.CreateDashboardShareLink(admin, "board", "works", 1, nil)
	require.NoError(t, err)
	f := &blockingShareReader{started: make(chan struct{}, 9), release: make(chan struct{})}
	var work sync.WaitGroup
	t.Cleanup(func() {
		close(f.release)
		work.Wait()
	})
	handler := api.PublicShareHandler(f, nil)
	secret := strings.TrimPrefix(url, "/dash#share=")
	responses := make(chan int, 9)
	start := func() {
		work.Add(1)
		go func() {
			defer work.Done()
			responses <- postPublic(t, handler, secret, `{"id":"sharedDashboard"}`).Code
		}()
	}
	for range 8 {
		start()
		select {
		case <-f.started:
		case status := <-responses:
			t.Fatalf("work finished before the concurrency boundary was occupied: %d", status)
		case <-time.After(2 * time.Second):
			t.Fatal("request did not reach the reader")
		}
	}
	start()
	select {
	case status := <-responses:
		require.Equal(t, http.StatusTooManyRequests, status)
	case <-f.started:
		t.Fatal("the ninth request reached the reader")
	case <-time.After(2 * time.Second):
		t.Fatal("the excess request was not rejected promptly")
	}
}
