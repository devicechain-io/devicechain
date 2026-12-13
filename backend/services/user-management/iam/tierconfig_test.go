// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"math"
	"testing"

	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/stretchr/testify/require"
)

// TestTierConfigKeysCoverEveryDimension pins that the registry is DERIVED from the
// governance dimensions rather than hand-listed. A fourth dimension must get tier
// support the day it is declared — if this registry were a restated list, it would
// silently stop covering the platform and that dimension's tier setting would be
// rejected as "unknown".
func TestTierConfigKeysCoverEveryDimension(t *testing.T) {
	dims := governance.AllDimensions()
	require.NotEmpty(t, dims)

	for _, d := range dims {
		require.NoError(t, ValidateTierConfig(map[string]any{d.RateField: float64(10)}),
			"rate key for dimension %q must be registered", d.Name)
		require.NoError(t, ValidateTierConfig(map[string]any{d.BurstField: float64(10)}),
			"burst key for dimension %q must be registered", d.Name)
	}
	// Two keys per dimension (rate + burst), plus the standalone non-dimension keys: the
	// shed priority, the HELD-command ceiling, the three geofence caps and the calculated-
	// metrics ceiling, integrations, rules, subscriptions, five fleet ceilings and the MFA floor flag. This +15 is the
	// guard that a standalone key is neither dropped nor accidentally duplicated per
	// dimension, and bumping it is meant to be a conscious act: a key that lands without it
	// fails here.
	require.Len(t, TierConfigKeys(), len(dims)*2+15)
}

// TestTierConfigKeysMatchTheKnownDimensions is the half the test above cannot do.
// That one derives its expectation from AllDimensions() and so passes by
// construction — if a dimension went missing from the registry's SOURCE, both the
// code and the assertion would lose it together and the test would still be green.
//
// This one names the platform's dimensions independently, so it fails if a declared
// dimension ever stops being enumerated (its tier keys would be rejected as
// "unknown", making the setting unconfigurable) or if a fourth lands without anyone
// deciding what it means for a tier. Update this list deliberately when the
// vocabulary changes — that is the point of it.
func TestTierConfigKeysMatchTheKnownDimensions(t *testing.T) {
	require.ElementsMatch(t, []string{
		"ingestReadingsPerSecond", "ingestBurst",
		"outboundCallsPerSecond", "outboundBurst",
		"aiInferenceRequestsPerMinute", "aiInferenceBurst",
		"provisioningRegistrationsPerSecond", "provisioningBurst",
		// The ADR-063 shed priority — a standalone key, NOT a dimension (it has no
		// burst and no rate unit), registered outside the dimension loop.
		"shedPriority",
		// The HELD-command ceiling — likewise standalone, and likewise not a dimension:
		// a backlog bound has no burst and no per-second unit. Listed here as well as
		// counted above on purpose; the redundancy is what makes adding a key deliberate
		// rather than something a +1 quietly absorbs.
		"heldCommandCeiling",
		// The three geofence caps — standalone for the same reason (a position count has
		// no burst and no per-second unit), and the first tier keys carrying a semantic
		// MAXIMUM as well as a floor. Written as literals here even though the code
		// derives them from core/governance's field constants: this test's whole job is to
		// name the vocabulary independently, so borrowing the constants would make it pass
		// by construction like the one above.
		"geoFencePositionCeiling",
		"geoFenceCeiling",
		"geoFencePositionBudget",
		// The calculated-metrics ceiling — standalone, and the one ceiling where zero is a
		// legal value (and the platform default): calculated metrics are off until a tier
		// turns them on.
		"calculatedMetricsPerProfile",
		// The inbound-integrations ceiling — standalone, zero legal, default 5.
		"integrationsPerTenant",
		"rulesPerTenant",
		"subscriptionsPerTenant",
		"fleetTargetsPerOperation", "fleetUnpostedLines", "fleetEvidenceOpenLines",
		"fleetRetainedLines", "fleetAttemptsPerSecond",
		// The MFA floor — the one boolean key: a flag, not a ceiling, with no override column.
		"mfaRequired",
	}, TierConfigKeys())
}

func TestFleetTierCeilings(t *testing.T) {
	for key, max := range map[string]int{
		"fleetTargetsPerOperation": 100000, "fleetUnpostedLines": 100000, "fleetEvidenceOpenLines": 100000,
		"fleetRetainedLines": 500000, "fleetAttemptsPerSecond": 400,
	} {
		t.Run(key, func(t *testing.T) {
			v, src, err := (&Tenant{}).EffectiveFleetCeiling(key)
			require.Error(t, err)
			require.Nil(t, v)
			require.Empty(t, src)
			for _, tier := range []*TenantTier{{}, {Config: map[string]any{"shedPriority": 25}}} {
				v, src, err := (&Tenant{Tier: tier}).EffectiveFleetCeiling(key)
				require.NoError(t, err)
				require.Nil(t, v)
				require.Equal(t, SourcePlatformDefault, src)
			}
			for _, value := range []any{1, float64(max)} {
				cfg := map[string]any{key: value}
				require.NoError(t, ValidateTierConfig(cfg))
				v, src, err := (&Tenant{Tier: &TenantTier{Config: cfg}}).EffectiveFleetCeiling(key)
				require.NoError(t, err)
				require.EqualValues(t, value, *v)
				require.Equal(t, SourceTier, src)
			}
			for _, bad := range []any{nil, "2", false, -1, 0, 1.5, math.NaN(), math.Inf(1), max + 1} {
				cfg := map[string]any{key: bad}
				require.ErrorContains(t, ValidateTierConfig(cfg), key)
				v, _, err := (&Tenant{Tier: &TenantTier{Config: cfg}}).EffectiveFleetCeiling(key)
				require.ErrorContains(t, err, key)
				require.Nil(t, v)
			}
		})
	}
}

// TestValidateTierConfigRejectsUnknownKeys is the reason the registry exists
// (ADR-065 decision 8). An unvalidated blob fails OPEN: a typo is accepted, read by
// nobody, and does nothing — the operator believes they configured a ceiling and the
// tenant quietly keeps the platform default. Rejecting at write is what makes that
// impossible.
func TestValidateTierConfigRejectsUnknownKeys(t *testing.T) {
	// A plausible typo of a real key — the case that matters, since it is the one
	// an operator will actually produce.
	err := ValidateTierConfig(map[string]any{"ingestMessagesPerSec": float64(500)})
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown tier setting")
	// The error names the real keys: the operator needs the right spelling.
	require.Contains(t, err.Error(), "ingestReadingsPerSecond")

	// A key no subsystem has registered is equally unknown — no key gets in ahead of
	// its validator.
	require.Error(t, ValidateTierConfig(map[string]any{"retentionWindowDays": float64(30)}))

	// An empty or nil config is valid: a tier that declares nothing inherits the
	// platform default everywhere, which is exactly what the standard tier does.
	require.NoError(t, ValidateTierConfig(nil))
	require.NoError(t, ValidateTierConfig(map[string]any{}))
}

// TestValidateTierConfigRejectsUnusableValues holds a tier setting to the same bar
// as a per-tenant override: a ceiling must be a positive number. A zero ceiling is
// not a limit, it is an outage for every tenant at the tier.
func TestValidateTierConfigRejectsUnusableValues(t *testing.T) {
	bad := []struct {
		name string
		cfg  map[string]any
	}{
		{"zero rate", map[string]any{"ingestReadingsPerSecond": float64(0)}},
		{"negative rate", map[string]any{"ingestReadingsPerSecond": float64(-1)}},
		{"string rate", map[string]any{"ingestReadingsPerSecond": "fast"}},
		{"bool rate", map[string]any{"ingestReadingsPerSecond": true}},
		{"zero burst", map[string]any{"ingestBurst": float64(0)}},
		{"negative burst", map[string]any{"ingestBurst": float64(-5)}},
		{"fractional burst", map[string]any{"ingestBurst": float64(1.5)}},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			require.Error(t, ValidateTierConfig(c.cfg))
		})
	}

	// A fractional RATE is legal — 0.5/s is one call every two seconds.
	require.NoError(t, ValidateTierConfig(map[string]any{"outboundCallsPerSecond": float64(0.5)}))
}

// TestTierRateAndBurstReads pins the typed read path, including the defensive
// direction: an unusable value that reached the row out of band reads as "inherit",
// never as a live ceiling of zero (which would admit nothing).
func TestTierRateAndBurstReads(t *testing.T) {
	tier := &TenantTier{Config: map[string]any{
		"ingestReadingsPerSecond": float64(2000),
		"ingestBurst":             float64(4000),
	}}
	require.Equal(t, float64(2000), *tier.RateFor(governance.Ingest))
	require.Equal(t, 4000, *tier.BurstFor(governance.Ingest))

	// An undeclared dimension inherits.
	require.Nil(t, tier.RateFor(governance.Outbound))
	require.Nil(t, tier.BurstFor(governance.Outbound))

	// A nil tier and an empty config both inherit, so callers need not special-case
	// an unloaded association.
	var nilTier *TenantTier
	require.Nil(t, nilTier.RateFor(governance.Ingest))
	require.Nil(t, (&TenantTier{}).RateFor(governance.Ingest))

	// Out-of-band garbage reads as inherit, NOT as zero.
	junk := &TenantTier{Config: map[string]any{
		"ingestReadingsPerSecond": float64(0),
		"ingestBurst":             "lots",
	}}
	require.Nil(t, junk.RateFor(governance.Ingest))
	require.Nil(t, junk.BurstFor(governance.Ingest))
}

func TestSubscriptionAllowanceTierConfig(t *testing.T) {
	const key = "subscriptionsPerTenant"
	for _, value := range []any{0, -1, 1.5, 2147483648.0, "10", nil} {
		cfg := map[string]any{key: value}
		require.ErrorContains(t, ValidateTierConfig(cfg), "tier setting "+`"subscriptionsPerTenant"`)
		require.Nil(t, (&TenantTier{Config: cfg}).SubscriptionsPerTenant())
	}
	cfg := map[string]any{key: float64(42)}
	require.NoError(t, ValidateTierConfig(cfg))
	got := (&TenantTier{Config: cfg}).SubscriptionsPerTenant()
	require.NotNil(t, got)
	require.Equal(t, 42, *got)
	require.NoError(t, ValidateTierConfig(nil))
	require.Nil(t, (&TenantTier{}).SubscriptionsPerTenant())
}
