// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/util/version"
)

// priorCatalog is the functional-area catalog an earlier release shipped, frozen as literal
// data. Adoption planning resolves an Instance against the release it RECORDS, and an
// Instance worth adopting is usually on the release before the provider's own; the build's
// compiled catalog cannot stand in for it, because a later release may add an area, a
// profile member or a dependency that the earlier one never had.
//
// Each table is copied from the release's tag and never edited afterwards: a change made
// here would silently re-plan Instances the release has already declared.
type priorCatalog struct {
	profiles map[string][]string
	// deps maps every area the release knows to the areas it hard-requires. An area
	// that is not a key is unknown to the release.
	deps map[string][]string
}

// priorCatalogs holds the catalogs of released versions the stock provider plans for besides
// its own build. The tables come from backend/k8s/functionalarea at the named tag.
var priorCatalogs = map[string]priorCatalog{
	"v1.14.0": {
		profiles: map[string][]string{
			"default": {"user-management", "device-management", "event-sources", "event-management", "device-state",
				"dashboard-management", "command-delivery", "notification-management", "event-processing", "update-management"},
			"full": {"user-management", "device-management", "event-sources", "event-management", "device-state",
				"dashboard-management", "command-delivery", "notification-management", "event-processing", "update-management",
				"ai-inference", "outbound-connectors", "mcp", "sparkplug-ingest", "lwm2m-ingest", "automation"},
			"telemetry": {"user-management", "device-management", "event-sources", "event-management", "device-state",
				"dashboard-management"},
			"ingest-only": {"user-management", "device-management", "event-sources"},
		},
		deps: map[string][]string{
			"user-management":         nil,
			"device-management":       nil,
			"event-sources":           {"device-management"},
			"event-management":        {"device-management"},
			"device-state":            {"device-management"},
			"dashboard-management":    {"device-management"},
			"command-delivery":        {"device-management"},
			"notification-management": {"device-management"},
			"event-processing":        {"device-management"},
			"update-management":       {"device-management"},
			"ai-inference":            nil,
			"outbound-connectors":     {"event-processing"},
			"mcp":                     {"device-management"},
			"sparkplug-ingest":        {"device-management"},
			"lwm2m-ingest":            {"device-management"},
			"automation":              {"device-management"},
		},
	},
}

// resolve mirrors functionalarea.ResolveProfileAreas over the frozen tables: an empty profile
// is the default one, extras are trimmed and appended after the profile's areas without
// duplicates, and the result must name only known areas and satisfy every hard dependency.
// (Every profile of a release holds its core areas and extras only add, so the core-area
// rule functionalarea.Validate also applies cannot fail here and is not repeated.)
func (c priorCatalog) resolve(profile string, extra []string) ([]string, error) {
	if strings.TrimSpace(profile) == "" {
		profile = "default"
	}
	base, ok := c.profiles[profile]
	if !ok {
		return nil, fmt.Errorf("unknown profile %q", profile)
	}
	enabled := make([]string, 0, len(base)+len(extra))
	add := func(area string) {
		if area != "" && !slices.Contains(enabled, area) {
			enabled = append(enabled, area)
		}
	}
	for _, area := range base {
		add(area)
	}
	for _, area := range extra {
		add(strings.TrimSpace(area))
	}
	for _, area := range enabled {
		if _, known := c.deps[area]; !known {
			return nil, fmt.Errorf("unknown functional area %q", area)
		}
	}
	for _, area := range enabled {
		for _, dep := range c.deps[area] {
			if !slices.Contains(enabled, dep) {
				return nil, fmt.Errorf("functional area %q requires %q, which is not enabled", area, dep)
			}
		}
	}
	return enabled, nil
}

// StockCatalog is the catalog the stock fleet-provider command serves: the build's own
// release from its compiled catalog, and each frozen prior release from its table. Any
// other release is ErrUnknownRelease.
//
// The build's release is configuration, so it is checked against what the build carries:
// it must be a plain release version newer than every frozen catalog. That refuses labelling
// the compiled catalog as an older release, which would plan that release's Instances
// against areas and profiles it never had, and refuses shadowing a frozen catalog.
func StockCatalog(buildRelease string) (ResolveAreas, error) {
	if err := checkBuildRelease(buildRelease); err != nil {
		return nil, err
	}
	return releaseResolver(buildRelease), nil
}

var errCandidateMismatch = fmt.Errorf("candidate catalog does not match the recorded release: %w", ErrUnknownRelease)

// A candidate's compiled table describes only that exact candidate. In
// particular it cannot vouch for the eventual final or a sibling candidate.
func releaseResolver(buildRelease string) ResolveAreas {
	base, _, _ := strings.Cut(buildRelease, "-")
	build := BuildCatalog(buildRelease)
	current := version.MustParseSemantic(buildRelease)
	return func(release, profile string, extra []string) ([]string, error) {
		if release == buildRelease {
			return build(release, profile, extra)
		}
		// The v1.15.0 through v1.18.0 and v2.0.0 tags ship exactly v1.14.0's profiles and
		// hard dependencies. Reuse that snapshot only for exact earlier releases.
		// A release joins this list only once its tag exists and its tables have
		// been compared against the snapshot.
		switch release {
		case "v1.15.0", "v1.16.0", "v1.17.0", "v1.18.0", "v2.0.0":
			if current.GreaterThan(version.MustParseSemantic(release)) {
				release = "v1.14.0"
			}
		}
		if prior, ok := priorCatalogs[release]; ok {
			return prior.resolve(profile, extra)
		}
		recordedBase, _, _ := strings.Cut(release, "-")
		if current.PreRelease() != "" && recordedBase == base {
			return nil, errCandidateMismatch
		}
		return nil, ErrUnknownRelease
	}
}

func checkBuildRelease(release string) error {
	build, err := version.ParseSemantic(release)
	if err != nil || !strings.HasPrefix(release, "v") || build.PreRelease() != "" || build.BuildMetadata() != "" {
		return fmt.Errorf("provider release %q must be a release version such as v1.15.0", release)
	}
	for prior := range priorCatalogs {
		if !build.GreaterThan(version.MustParseSemantic(prior)) {
			return fmt.Errorf("provider release %s must be newer than %s, whose catalog this build carries frozen", release, prior)
		}
	}
	return nil
}
