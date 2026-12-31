// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/userclient"
)

// A campus tenant made before the water boards keeps its devices and gains what is new when the
// newer simulator starts on it. Nothing it already has is created twice.
func TestCampuspulseAddsWhatIsNewToAnOlderTenant(t *testing.T) {
	devices := map[string]bool{}
	manifest := NewCampuspulse(1, Load{}).Manifest()
	for _, d := range manifest.Expand(manifest.Seed) {
		devices[d.Token] = d.Token != campusWaterMain
	}
	boards := map[string]string{CampusDashboardToken: "the board as it was", SitepulseDashboardToken: "old quarry"}
	dashboards := append(manifest.Dashboards, NewSitepulse(1, Load{}).Manifest().Dashboards...)
	var published, created []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string
			Variables struct {
				Token   string
				Tokens  []string
				Request struct{ Token, Definition, DeviceToken string }
			}
		}
		decodeJSON(t, r, &req)
		v := req.Variables
		found := []map[string]any{}
		var data map[string]any
		switch {
		case strings.Contains(req.Query, "login("):
			data = map[string]any{"login": map[string]any{"identityToken": "id"}}
		case strings.Contains(req.Query, "selectTenant("):
			data = map[string]any{"selectTenant": map[string]any{"accessToken": "t"}}
		case strings.Contains(req.Query, "devicesByToken("):
			if devices[v.Tokens[0]] {
				found = append(found, map[string]any{"token": v.Tokens[0]})
			}
			data = map[string]any{"devicesByToken": found}
		case strings.Contains(req.Query, "createDevice("):
			devices[v.Request.Token] = true
			created = append(created, v.Request.Token)
			data = map[string]any{"createDevice": map[string]any{"token": v.Request.Token}}
		case strings.Contains(req.Query, "createDeviceCredential("):
			data = map[string]any{"createDeviceCredential": map[string]any{"token": v.Request.Token}}
		case strings.Contains(req.Query, "createDashboard("):
			boards[v.Request.Token] = v.Request.Definition
			created = append(created, v.Request.Token)
			data = map[string]any{"createDashboard": map[string]any{"token": v.Request.Token}}
		case strings.Contains(req.Query, "updateDashboard("):
			boards[v.Token] = v.Request.Definition
			data = map[string]any{"updateDashboard": map[string]any{"token": v.Token}}
		case strings.Contains(req.Query, "publishDashboard("):
			published = append(published, v.Token)
			data = map[string]any{"publishDashboard": map[string]any{"version": map[string]any{"version": 2}, "dashboard": map[string]any{"publishedVersion": 2}}}
		case strings.Contains(req.Query, "dashboard("):
			data = map[string]any{"dashboard": nil}
			if _, ok := boards[v.Token]; ok {
				data = map[string]any{"dashboard": map[string]any{"token": v.Token}}
			}
		default: // the credentials the older devices already have
			data = map[string]any{"deviceCredentialsByToken": []map[string]any{{"token": "kept"}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(server.Close)
	rt := &Runtime{Session: userclient.NewTenantSession(server.Client(), server.URL, "sim@example.invalid", "pw", "acme"), Endpoints: Endpoints{DeviceMgmtGraphQL: server.URL, DashboardMgmtGraphQL: server.URL}}

	want := []string{campusWaterMain, CampusWaterBoardToken, CampusNightDeskToken, SitepulseTruckBoardToken}
	for start := range 2 {
		// The second run starts with both dashboards present but predating the new widgets.
		if start == 1 {
			boards[CampusWaterBoardToken] = "old water board"
			boards[SitepulseDashboardToken] = "old quarry"
		}
		published = nil
		for _, d := range manifest.Expand(manifest.Seed) {
			if err := ensureDevice(context.Background(), rt, d); err != nil {
				t.Fatal(err)
			}
		}
		for _, board := range dashboards {
			if err := ensureDashboard(context.Background(), rt, board); err != nil {
				t.Fatal(err)
			}
			if boards[board.Token] != board.Definition || !slices.Contains(published, board.Token) {
				t.Errorf("%s was not brought up to date and published", board.Token)
			}
		}
		if !slices.Equal(created, want) {
			t.Fatalf("created %v, want %v", created, want)
		}
	}
}

// The diagram needs tick amounts even on a campus that previously reported rates alone.
func TestCampuspulsePublishesBuildingAmountsOnUpgrade(t *testing.T) {
	m := NewCampuspulse(1, Load{}).Manifest()
	current := profileByToken(t, m, campusMeterType+"-profile")
	current.Token = fakeProfileToken // the fake engine checks the profile token on every rule-health read
	old := current
	old.Metrics = slices.DeleteFunc(slices.Clone(current.Metrics), func(metric MetricSpec) bool {
		return metric.Key == campusWaterUsedKey
	})
	f, rt := newFakeProfileServer(t)
	for _, profile := range []ProfileSpec{old, current, current} {
		if err := ensureProfile(context.Background(), rt, profile); err != nil {
			t.Fatal(err)
		}
	}
	if f.versionCount() != 2 {
		t.Fatalf("want the original meters and one upgrade, got %d versions", f.versionCount())
	}
}
