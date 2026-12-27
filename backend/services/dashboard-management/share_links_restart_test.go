// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-dashboard-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// restartPeers answers for both tenants: every principal qualifies, "acme" owns both devices.
type restartPeers struct{}

func (restartPeers) IssuerStanding(_ context.Context, tenant, _ string) (sharelink.IssuerStanding, error) {
	return sharelink.IssuerStanding{Qualifies: true, Grant: strings.Repeat(tenant[len(tenant)-1:], 64)}, nil
}

func (restartPeers) Eligibility(_ context.Context, tenant string, in sharelink.EligibilityInput) (sharelink.EligibilityResult, error) {
	base := map[string]int64{"tenant-a": 100, "tenant-b": 200}[tenant]
	out := sharelink.EligibilityResult{CustomerID: base, Devices: []sharelink.DeviceEligibility{}}
	for _, d := range in.Devices {
		id := base + map[string]int64{"pump-1": 1, "valve-1": 2}[d.Token]
		out.Devices = append(out.Devices, sharelink.DeviceEligibility{ID: id, Token: d.Token, ReadableFrom: time.Now().Add(-time.Hour)})
	}
	return out, nil
}

func (restartPeers) Readings(_ context.Context, _ string, in sharelink.ReadingsInput) ([][]sharelink.Point, error) {
	return make([][]sharelink.Point, len(in.Series)), nil
}

type allTargetsExist struct{}

func (allTargetsExist) Missing(context.Context, string, string, []string) ([]string, error) {
	return nil, nil
}

const restartDefinition = `{"schemaVersion": 3, "title": "Plant", "canvas": {"grid": {"columns": 12}},
  "widgets": [{"id": "w", "type": "latest-card", "layout": {"base": {"mode": "grid", "col": 0, "row": 0, "cols": 3, "rows": 2}},
    "datasource": {"kind": "device", "deviceToken": "pump-1", "measurements": ["temp"]}, "options": {"measurement": "temp"}}]}`

func restartIssuer(tenant string) context.Context {
	return auth.WithClaims(core.WithTenant(context.Background(), tenant), &auth.Claims{
		TokenType: auth.TokenTypeAccess, Tenant: tenant, Email: "owner@" + tenant + ".invalid",
		Authorities: []string{string(auth.DashboardRead), string(auth.DashboardWrite), string(auth.MemberWrite)}})
}

// startPod is one dashboard-management process starting over the shared store with the
// environment the chart rendered for it: wireShareLinks reads the tenant list exactly as main
// does. Only the three peers are replaced afterwards, since their addresses are cluster names.
func startPod(t *testing.T, mgr *rdb.RdbManager, tenants string) {
	t.Helper()
	Microservice = &core.Microservice{FunctionalArea: "dashboard-management", Readiness: core.NewReadinessGate()}
	Api = model.NewApi(mgr)
	Api.ShareTargets = allTargetsExist{}
	t.Setenv(envShareLinkTenants, tenants)
	t.Setenv(envShareLinkEpoch, "")
	require.NoError(t, wireShareLinks(shareInfra()))
	require.NotNil(t, Api.ShareLinks)
	Api.ShareLinks.Issuers, Api.ShareLinks.Owners, Api.ShareLinks.Readings = restartPeers{}, restartPeers{}, restartPeers{}
}

// openStatus asks the running pod's public endpoint for a link's board.
func openStatus(t *testing.T, cred string) int {
	t.Helper()
	body, err := json.Marshal(map[string]any{"query": model.SharedDashboardDocument})
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, sharelink.PublicPath, bytes.NewReader(body))
	r.RemoteAddr = "10.42.0.9:4000"
	r.Header.Set("X-Forwarded-For", "198.51.100.7")
	r.Header.Set("Authorization", "Bearer "+cred)
	w := httptest.NewRecorder()
	Microservice.Mux().ServeHTTP(w, r)
	return w.Code
}

// An operator removes a tenant from functionalAreas.dashboard-management.shareLinks.tenants with
// `dcctl upgrade --values`; the chart renders the shorter DC_DASHBOARD_SHARE_LINK_TENANTS
// (TestUpgradeValuesRemovingAShareLinkTenantRendersTheShorterList in backend/cli/bootstrap pins
// that "tenant-a,tenant-b" becomes "tenant-b"), and the rollout restarts the pods. A pod started
// on the shorter list refuses the removed tenant's existing link on its next read and refuses
// that tenant's share-link operations, while the tenant still listed issues and reads as before.
func TestARestartedPodRefusesATenantRemovedFromTheShareLinkList(t *testing.T) {
	prevMS, prevAPI := Microservice, Api
	t.Cleanup(func() { Microservice, Api = prevMS, prevAPI })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTokenGrammar(db))
	require.NoError(t, db.AutoMigrate(&model.Dashboard{}, &model.DashboardVersion{}, &model.DashboardShare{},
		&model.DashboardShareLink{}, &model.DashboardShareLinkAudit{}, &model.DashboardNote{}, &model.DashboardShareBudget{}))
	mgr := &rdb.RdbManager{Database: db}

	startPod(t, mgr, "tenant-a,tenant-b")
	creds := map[string]string{}
	for _, tenant := range []string{"tenant-a", "tenant-b"} {
		ctx := restartIssuer(tenant)
		_, err := Api.CreateDashboard(ctx, &model.DashboardCreateRequest{Token: "plant", Definition: restartDefinition})
		require.NoError(t, err)
		_, _, err = Api.PublishDashboard(ctx, "plant", nil, nil, "author", nil)
		require.NoError(t, err)
		_, err = Api.ShareDashboard(ctx, "plant", []string{"customer:acme"})
		require.NoError(t, err)
		_, cred, err := Api.CreateDashboardShareLink(ctx, "plant", "acme", 1, nil)
		require.NoError(t, err)
		creds[tenant] = cred
		require.Equal(t, http.StatusOK, openStatus(t, cred), "%s's link before the upgrade", tenant)
	}

	startPod(t, mgr, "tenant-b")
	require.Equal(t, http.StatusNotFound, openStatus(t, creds["tenant-a"]), "the removed tenant's link still opens")
	_, _, err = Api.CreateDashboardShareLink(restartIssuer("tenant-a"), "plant", "acme", 1, nil)
	require.ErrorIs(t, err, model.ErrShareLinksDisabled)
	_, err = Api.DashboardShareLinks(restartIssuer("tenant-a"), "plant", 0)
	require.ErrorIs(t, err, model.ErrShareLinksDisabled)

	require.Equal(t, http.StatusOK, openStatus(t, creds["tenant-b"]), "the tenant still listed lost its link")
	_, cred, err := Api.CreateDashboardShareLink(restartIssuer("tenant-b"), "plant", "acme", 1, nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, openStatus(t, cred))
}
