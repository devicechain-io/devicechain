// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
)

func TestStockCatalogMatchesTheReleasedTables(t *testing.T) {
	for release, build := range map[string]string{"v1.18.0": "v2.0.0", "v2.0.0": "v2.1.0"} {
		t.Run(release, func(t *testing.T) { matchesTheReleasedTables(t, release, build) })
	}
}

func matchesTheReleasedTables(t *testing.T, release, build string) {
	// The fixture records the tables from git show
	// <release>:backend/k8s/functionalarea/functionalarea.go so CI needs no tags.
	raw, err := os.ReadFile("testdata/catalog-" + release + ".json")
	require.NoError(t, err)
	var snapshot struct {
		Profiles         map[string][]string
		HardDependencies map[string][]string
	}
	require.NoError(t, json.Unmarshal(raw, &snapshot))
	released := priorCatalog{profiles: snapshot.Profiles, deps: snapshot.HardDependencies}
	require.Equal(t, released, priorCatalogs["v1.14.0"])

	additions := []string{"event-processing", "outbound-connectors"}
	now := time.Now().UTC().Truncate(time.Microsecond)
	record := observedInstance(now)
	record.Spec.ImageVersion = release
	record.Spec.Profile = "telemetry"
	record.Spec.ExtraFunctionalAreas = additions
	current := mustStock(t, build)

	t.Run("new plan", func(t *testing.T) {
		h, err := NewHandler(oneInstanceStore{record}, previewActor, current, time.Minute)
		require.NoError(t, err)
		body := previewRequest(t, h, http.MethodPost, "/instance-plans",
			planRequest{Action: "adopt", Binding: record.Binding}, http.StatusOK)
		var plan adoptionPlan
		require.NoError(t, json.Unmarshal(body, &plan))
		require.Equal(t, release, plan.Release)
		require.Equal(t, append(slices.Clone(released.profiles["telemetry"]), additions...), plan.ResolvedAreas)
	})

	t.Run("outstanding plan", func(t *testing.T) {
		// Issue against the earlier build's catalog so the issuing side stays at
		// that release even when the current build's catalog changes.
		actor, err := previewActor(t.Context(), "test")
		require.NoError(t, err)
		plan, err := buildPlan(record, actor, now.Add(planLifetime), func(_, profile string, extra []string) ([]string, error) {
			return released.resolve(profile, extra)
		})
		require.NoError(t, err)
		receipt := issuedPlan{
			Digest: plan.Digest, ProjectID: record.Project, ClusterID: record.Binding.ClusterID,
			InstanceID: record.ID, ActorIncarnation: actor.Incarnation, ExpiresAt: plan.ExpiresAt,
		}
		require.NoError(t, receipt.check(record.Project, actor, record, now, current, time.Minute))
	})
}

func TestStockCatalogRollingUpgradePreservesPreviousRelease(t *testing.T) {
	for _, pair := range []struct{ previous, current string }{
		{"v1.15.0", "v1.16.0"},
		{"v1.16.0", "v1.17.0"},
		{"v1.17.0", "v1.18.0"},
		{"v1.17.0", "v2.0.0"},
		{"v2.0.0", "v2.1.0"},
	} {
		t.Run(pair.current, func(t *testing.T) {
			record := observedInstance(time.Now())
			record.Spec.ImageVersion = pair.previous
			record.Spec.Profile = "telemetry"
			record.Spec.ExtraFunctionalAreas = []string{" lwm2m-ingest ", "user-management"}
			store := oneInstanceStore{record}
			plan := func(build string) adoptionPlan {
				t.Helper()
				h, err := NewHandler(store, previewActor, mustStock(t, build), time.Minute)
				require.NoError(t, err)
				raw := previewRequest(t, h, http.MethodPost, "/instance-plans",
					planRequest{Action: "adopt", Binding: record.Binding}, http.StatusOK)
				var result adoptionPlan
				require.NoError(t, json.Unmarshal(raw, &result))
				return result
			}
			before := plan(pair.previous)
			require.Equal(t, pair.previous, before.Release)
			require.Contains(t, before.ResolvedAreas, "lwm2m-ingest")
			after := plan(pair.current)
			require.Equal(t, before.Release, after.Release)
			require.Equal(t, before.ResolvedAreas, after.ResolvedAreas)
			require.Equal(t, before.ExpectedGeneration, after.ExpectedGeneration)
			require.Equal(t, before.Binding, after.Binding)
		})
	}
}

func TestReleasedProviderServesObservation(t *testing.T) {
	const issuer = "https://fleet.example/um"
	validate := func(string) (*auth.Claims, error) {
		return identityClaims(issuer, "pat", "epoch-1"), nil
	}
	record := observedInstance(time.Now())
	for _, tc := range []struct {
		release string
		catalog int
		plan    int
	}{
		{"v2.0.0", http.StatusOK, http.StatusOK},
		{"v2.0.0-rc.1", http.StatusOK, http.StatusOK},
	} {
		t.Run(tc.release, func(t *testing.T) {
			h, err := NewReleaseHandler(oneInstanceStore{record}, validate, issuer, tc.release, time.Minute)
			require.NoError(t, err)
			previewRequest(t, h, http.MethodGet, "/instances", nil, http.StatusOK)
			previewRequest(t, h, http.MethodGet, "/releases/"+tc.release+"/profiles", nil, tc.catalog)
			previewRequest(t, h, http.MethodPost, "/instance-plans", planRequest{Action: "adopt", Binding: record.Binding}, tc.plan)
			body := previewRequest(t, h, http.MethodGet, "/instances/instance-1/capabilities", nil, http.StatusOK)
			require.JSONEq(t, `{"mode":"discovered","executableActions":[],"reason":"NotExecutableInThisBuild"}`, string(body))
			for _, path := range []string{"/instances", "/instances/instance-1/operations"} {
				body := previewRequest(t, h, http.MethodPost, path, nil, http.StatusNotImplemented)
				require.JSONEq(t, `{"code":"NotExecutableInThisBuild"}`, string(body))
			}
		})
	}
	for _, invalid := range []string{"", "latest", "v2.0.0-", "2.0.0-rc.1", "v1.14.0-rc.1", "v2.0.0-rc.1+build"} {
		_, err := NewReleaseHandler(oneInstanceStore{record}, validate, issuer, invalid, time.Minute)
		require.Error(t, err, "invalid tag %q", invalid)
	}
	_, err := NewReleaseHandler(oneInstanceStore{record}, nil, issuer, "v2.0.0-rc.1", time.Minute)
	require.Error(t, err)
	_, err = NewReleaseHandler(oneInstanceStore{record}, validate, "", "v2.0.0-rc.1", time.Minute)
	require.Error(t, err)
}

func TestCandidateCatalogIsExact(t *testing.T) {
	const candidate = "v2.0.0-rc.1"
	for _, release := range []string{"v1.17.0", "v1.18.0", candidate, "v2.0.0", "v2.0.0-rc.2", "v1.18.1", "v1.19.0"} {
		t.Run(release, func(t *testing.T) {
			record := observedInstance(time.Now())
			record.Spec.ImageVersion = release
			h, err := NewReleaseHandler(oneInstanceStore{record}, func(string) (*auth.Claims, error) {
				return identityClaims("iss", "user", "epoch"), nil
			}, "iss", candidate, time.Minute)
			require.NoError(t, err)
			request := planRequest{Action: "adopt", Binding: record.Binding}
			if release == candidate || release == "v1.17.0" || release == "v1.18.0" {
				var plan adoptionPlan
				require.NoError(t, json.Unmarshal(previewRequest(t, h, http.MethodPost, "/instance-plans", request, http.StatusOK), &plan))
				require.Equal(t, release, plan.Release)
				require.Equal(t, "observeOnly", plan.Mode)
				require.Contains(t, plan.ResolvedAreas, "update-management")
				return
			}
			var refusal releaseCatalogRefusal
			require.NoError(t, json.Unmarshal(previewRequest(t, h, http.MethodPost, "/instance-plans", request, http.StatusUnprocessableEntity), &refusal))
			require.Equal(t, "ReleaseCatalogUnavailable", refusal.Code)
			require.Equal(t, release, refusal.Release)
			if release == "v1.18.1" || release == "v1.19.0" {
				require.Empty(t, refusal.Reason)
			} else {
				require.Equal(t, "PrereleaseCatalogMismatch", refusal.Reason)
			}
		})
	}
}

// A build cannot use a shared snapshot to plan a future release.
func TestStockCatalogRefusesNewerReleaseWithSameAreas(t *testing.T) {
	_, err := mustStock(t, "v1.15.0")("v1.16.0", "default", nil)
	require.ErrorIs(t, err, ErrUnknownRelease)
}

// Plan against the earliest frozen catalog.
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
			h, err := NewHandler(oneInstanceStore{record}, previewActor, mustStock(t, "v1.15.0"), time.Minute)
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
	full, err := mustStock(t, "v1.15.0")("v1.14.0", "full", nil)
	wantFull := []string{"user-management", "device-management", "event-sources", "event-management", "device-state",
		"dashboard-management", "command-delivery", "notification-management", "event-processing", "update-management",
		"ai-inference", "outbound-connectors", "mcp", "sparkplug-ingest", "lwm2m-ingest", "automation"}
	if err != nil || !slices.Equal(full, wantFull) {
		t.Fatalf("v1.14.0 full = %q, %v, want %q", full, err, wantFull)
	}
	empty, err := mustStock(t, "v1.15.0")("v1.14.0", "", nil)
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
			h, err := NewHandler(oneInstanceStore{record}, previewActor, mustStock(t, "v1.15.0"), time.Minute)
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
	areas, err := mustStock(t, "v9.9.9")("v9.9.9", "ingest-only", nil)
	if err != nil || !slices.Equal(areas, []string{"user-management", "device-management", "event-sources"}) {
		t.Fatalf("build release = %q, %v", areas, err)
	}
	if _, err := mustStock(t, "v9.9.9")("v9.9.8", "default", nil); err != ErrUnknownRelease {
		t.Fatalf("another release = %v, want ErrUnknownRelease", err)
	}
}

func mustStock(t *testing.T, release string) ResolveAreas {
	t.Helper()
	areas, err := StockCatalog(release)
	if err != nil {
		t.Fatal(err)
	}
	return areas
}

// A prior release resolves through its frozen table, not the compiled catalog: a sentinel
// table that differs from the build's is what the planner answers with.
func TestStockCatalogResolvesAPriorReleaseFromItsFrozenTable(t *testing.T) {
	saved := priorCatalogs["v1.14.0"]
	t.Cleanup(func() { priorCatalogs["v1.14.0"] = saved })
	priorCatalogs["v1.14.0"] = priorCatalog{
		profiles: map[string][]string{"default": {"user-management", "device-management", "sentinel-area"}},
		deps:     map[string][]string{"user-management": nil, "device-management": nil, "sentinel-area": {"device-management"}},
	}
	areas, err := mustStock(t, "v1.15.0")("v1.14.0", "default", nil)
	if err != nil || !slices.Equal(areas, []string{"user-management", "device-management", "sentinel-area"}) {
		t.Fatalf("v1.14.0 default = %q, %v, want the frozen table's", areas, err)
	}
	if _, err := mustStock(t, "v1.15.0")("v1.14.0", "telemetry", nil); err == nil {
		t.Fatal("a profile the frozen table lacks resolved, so the compiled catalog answered")
	}
}

// The build's release is configuration; it cannot relabel the compiled catalog as an older
// release, shadow a frozen one, or be anything but a release version.
func TestStockCatalogRefusesAReleaseTheBuildCannotBe(t *testing.T) {
	for _, release := range []string{"", "1.15.0", "v1.15", "v1.15.0-rc.1", "v1.15.0+build", "v1.14.0", "v1.1.0", "v1.13.9"} {
		if _, err := StockCatalog(release); err == nil {
			t.Errorf("StockCatalog(%q) accepted", release)
		}
		if _, err := NewStockHandler(oneInstanceStore{}, func(string) (*auth.Claims, error) { return nil, nil }, "iss", release, time.Minute); err == nil {
			t.Errorf("NewStockHandler(%q) accepted", release)
		}
	}
	for _, release := range []string{"v1.15.0", "v1.14.1", "v2.0.0"} {
		if _, err := StockCatalog(release); err != nil {
			t.Errorf("StockCatalog(%q) = %v", release, err)
		}
	}
}
