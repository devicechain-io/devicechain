// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"
)

// A provider built for the next release plans adoption of an Instance that records the
// previous release, resolving its declaration against that release's frozen catalog.
func TestStockCatalogPlansThePreviousRelease(t *testing.T) {
	want := map[string][]string{
		"default": {"user-management", "device-management", "event-sources", "event-management", "device-state",
			"dashboard-management", "command-delivery", "notification-management", "event-processing", "update-management"},
		"telemetry":   {"user-management", "device-management", "event-sources", "event-management", "device-state", "dashboard-management"},
		"ingest-only": {"user-management", "device-management", "event-sources"},
	}
	for profile, areas := range want {
		t.Run(profile, func(t *testing.T) {
			record := observedInstance(time.Now())
			record.Spec.ImageVersion = "v1.14.0"
			record.Spec.Profile = profile
			record.Spec.ExtraFunctionalAreas = []string{" lwm2m-ingest ", "user-management"}
			h, err := NewHandler(oneInstanceStore{record}, previewActor, StockCatalog("v1.15.0"), time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			raw := previewRequest(t, h, http.MethodPost, "/instance-plans",
				planRequest{Action: "adopt", Binding: record.Binding}, http.StatusOK)
			var plan adoptionPlan
			if err := json.Unmarshal(raw, &plan); err != nil {
				t.Fatal(err)
			}
			if plan.Release != "v1.14.0" || !slices.Equal(plan.ResolvedAreas, append(slices.Clone(areas), "lwm2m-ingest")) {
				t.Fatalf("plan = %s %q, want v1.14.0 %q + lwm2m-ingest", plan.Release, plan.ResolvedAreas, areas)
			}
		})
	}
	full, err := StockCatalog("v1.15.0")("v1.14.0", "full", nil)
	if err != nil || len(full) != 16 || !slices.Contains(full, "automation") || !slices.Contains(full, "outbound-connectors") {
		t.Fatalf("v1.14.0 full = %q, %v, want its 16 areas", full, err)
	}
	empty, err := StockCatalog("v1.15.0")("v1.14.0", "", nil)
	if err != nil || !slices.Equal(empty, want["default"]) {
		t.Fatalf("v1.14.0 with no profile = %q, %v, want the default profile", empty, err)
	}
}

// A declaration the previous release could not have resolved is refused as unresolvable,
// never planned against a later catalog; a release with no catalog stays unavailable.
func TestStockCatalogRefusesWhatThePreviousReleaseCouldNotResolve(t *testing.T) {
	for _, tc := range []struct {
		name, release, profile string
		extra                  []string
		code                   string
	}{
		{"area unknown to the release", "v1.14.0", "default", []string{"future-area"}, "DeclarationCannotBeResolved"},
		{"missing hard dependency", "v1.14.0", "telemetry", []string{"outbound-connectors"}, "DeclarationCannotBeResolved"},
		{"unknown profile", "v1.14.0", "everything", nil, "DeclarationCannotBeResolved"},
		{"release with no catalog", "v1.13.0", "default", nil, "ReleaseCatalogUnavailable"},
		{"no recorded release", "", "default", nil, "ReleaseCatalogUnavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := observedInstance(time.Now())
			record.Spec.ImageVersion, record.Spec.Profile, record.Spec.ExtraFunctionalAreas = tc.release, tc.profile, tc.extra
			h, err := NewHandler(oneInstanceStore{record}, previewActor, StockCatalog("v1.15.0"), time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			raw := previewRequest(t, h, http.MethodPost, "/instance-plans",
				planRequest{Action: "adopt", Binding: record.Binding}, http.StatusUnprocessableEntity)
			var refusal struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(raw, &refusal); err != nil || refusal.Code != tc.code {
				t.Fatalf("refusal = %s, want %s", raw, tc.code)
			}
		})
	}
}

// The build's own release still resolves through the compiled catalog.
func TestStockCatalogResolvesTheBuildRelease(t *testing.T) {
	areas, err := StockCatalog("v9.9.9")("v9.9.9", "ingest-only", nil)
	if err != nil || !slices.Equal(areas, []string{"user-management", "device-management", "event-sources"}) {
		t.Fatalf("build release = %q, %v", areas, err)
	}
	if _, err := StockCatalog("v9.9.9")("v9.9.8", "default", nil); err != ErrUnknownRelease {
		t.Fatalf("another release = %v, want ErrUnknownRelease", err)
	}
}
