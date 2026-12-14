// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"github.com/devicechain-io/dc-microservice/governance"
)

// The ADR-065 decision 5 cascade — tenant override → tier → platform default —
// resolved ONCE, here, for every reader.
//
// Two surfaces need it and they must never disagree: the data-plane
// tenantGovernance query an enforcing service reads its ceiling from, and the admin
// plane's effective-settings view an operator reads to answer "what is this tenant
// actually metered at, and why?". If the second re-implemented the cascade, the
// console would eventually tell an operator something the platform does not do —
// the worst possible failure for a screen whose entire job is to be the truth about
// packaging.
//
// The platform default is deliberately NOT a value here, only a SOURCE. It is not
// user-management's to know: each enforcing service constructs its own default from
// its own Helm config (event-sources for ingest, ai-inference for AI drafting), and
// the outbound dimension has TWO independent copies — event-processing charges at
// the REACT source, outbound-connectors at the sink (ADR-060 SD-3) — which may
// legally differ. So the cascade resolves to "nil, and the reason is
// SourcePlatformDefault"; the consumer folds that onto its own number, and the admin
// plane says "Platform default" rather than inventing one. A copy of it here would
// be a third statement of a number this service does not own, drifting silently the
// first time an operator edits a chart value.

// SettingSource names which level of the cascade produced an effective setting. It
// is the provenance half of decision 7: effective settings must stay inspectable as
// tier + delta, never an opaque merged blob, so a value never travels without the
// reason it won.
type SettingSource string

const (
	// SourceOverride: the tenant carries a usable per-tenant override, which is an
	// audited exception to its tier rather than part of what the tier sells.
	SourceOverride SettingSource = "override"
	// SourceTier: no override, so the tenant's packaging decides.
	SourceTier SettingSource = "tier"
	// SourcePlatformDefault: neither level declares one. The effective value is the
	// enforcing service's own default, which is a real ceiling and never unlimited
	// (ADR-023), but is not a number this service can state.
	SourcePlatformDefault SettingSource = "platform-default"
)

// overridesFor maps a dimension to the tenant's override columns, reporting false
// for a dimension this tenant row has no columns for.
//
// This mapping is hand-written and cannot be derived — the overrides are typed
// struct fields, so something must connect "the ingest dimension" to
// IngestReadingsPerSecond. What matters is that it exists in exactly ONE place and
// FAILS LOUD rather than silent: a dimension with no columns returns false, and
// TestEveryDimensionHasOverrideColumns turns that into a build-time failure the day
// a fourth dimension is declared without them. The alternative — returning nil, nil
// and letting it look like "no override declared" — would ship a dimension whose
// per-tenant overrides silently did nothing.
func (t *Tenant) overridesFor(dim governance.Dimension) (rate *float64, burst *int, ok bool) {
	switch dim.Name {
	case governance.Ingest.Name:
		return t.IngestReadingsPerSecond, t.IngestBurst, true
	case governance.Outbound.Name:
		return t.OutboundCallsPerSecond, t.OutboundBurst, true
	case governance.AIInference.Name:
		return t.AiInferenceRequestsPerMinute, t.AiInferenceBurst, true
	case governance.Provisioning.Name:
		return t.ProvisioningRegistrationsPerSecond, t.ProvisioningBurst, true
	}
	return nil, nil, false
}

// OverrideRate returns the tenant's own rate override for a dimension, or nil when
// it declares none (or declares an unusable one — see EffectiveRate). Exposed so the
// admin plane can show the delta beside the tier's value.
func (t *Tenant) OverrideRate(dim governance.Dimension) *float64 {
	rate, _, ok := t.overridesFor(dim)
	if !ok || rate == nil || !UsableRate(*rate) {
		return nil
	}
	return rate
}

// OverrideBurst is OverrideRate for a burst.
func (t *Tenant) OverrideBurst(dim governance.Dimension) *int {
	_, burst, ok := t.overridesFor(dim)
	if !ok || burst == nil || !UsableBurst(*burst) {
		return nil
	}
	return burst
}

// EffectiveRate resolves one dimension's rate down the cascade, returning the value
// and the level that produced it. A nil value means SourcePlatformDefault.
//
// An override only wins if it is USABLE. An unusable one (non-positive) is
// unreachable through the API — the write path rejects it — so it can only arrive by
// a direct DB write; but passing it through would send it to the consumer, which
// floors an unusable value to the PLATFORM DEFAULT and would thereby skip the tier
// entirely. That is the one case where "the consumer already folds onto the default"
// is not equivalent to decision 5's cascade: a gold tenant carrying a junk -5
// override would meter at 1000/s instead of its tier's 2000/s. Judging it here keeps
// the levels in the order the ADR specifies.
//
// A tenant whose tier is not preloaded degrades to override-or-platform-default —
// the fail-safe direction, since a missed preload then costs a tier's tuning rather
// than a ceiling. The tier is a required FK and every read path preloads it.
func (t *Tenant) EffectiveRate(dim governance.Dimension) (*float64, SettingSource) {
	if v := t.OverrideRate(dim); v != nil {
		return v, SourceOverride
	}
	if v := t.Tier.RateFor(dim); v != nil {
		return v, SourceTier
	}
	return nil, SourcePlatformDefault
}

// EffectiveBurst resolves one dimension's burst the same way.
func (t *Tenant) EffectiveBurst(dim governance.Dimension) (*int, SettingSource) {
	if v := t.OverrideBurst(dim); v != nil {
		return v, SourceOverride
	}
	if v := t.Tier.BurstFor(dim); v != nil {
		return v, SourceTier
	}
	return nil, SourcePlatformDefault
}

// UsableShedPriority reports whether a per-tenant shed-priority override is a live
// value (a whole 1–100), by the same rule a tier's shedPriority is held to. Like
// UsableRate it lets the cascade tell an override that MEANS something from one that
// does not, so an unusable override falls through to the tier rather than past it.
func UsableShedPriority(v int) bool { return validateShedPriority(v) == nil }

// OverrideShedPriority returns the tenant's own ADR-063 shed-priority override, or nil
// when it declares none (or declares an unusable one — see EffectiveShedPriority).
// A scalar, so it takes no dimension, unlike OverrideRate/OverrideBurst.
func (t *Tenant) OverrideShedPriority() *int {
	if t.ShedPriority == nil || !UsableShedPriority(*t.ShedPriority) {
		return nil
	}
	return t.ShedPriority
}

// EffectiveShedPriority resolves the tenant's ADR-063 shed priority down the same
// cascade the ceilings use — tenant override → tier → nil (SourcePlatformDefault).
// A nil value means the enforcing service substitutes governance.DefaultShedPriority
// (a bronze-band fail-safe, never gold): an unclassifiable tenant degrades before the
// premium ones, mirroring how an absent ceiling falls to a real limit, never
// unlimited. The value is a point on the 1–100 band scale, NOT a rate, so it never
// passes through overridesFor / PerSecond — it is its own scalar path end to end.
func (t *Tenant) EffectiveShedPriority() (*int, SettingSource) {
	if v := t.OverrideShedPriority(); v != nil {
		return v, SourceOverride
	}
	if v := t.Tier.ShedPriority(); v != nil {
		return v, SourceTier
	}
	return nil, SourcePlatformDefault
}

// UsableHeldCommandCeiling reports whether a per-tenant HELD-command ceiling override
// is a live bound, by the same rule a tier's heldCommandCeiling is held to. Like
// UsableRate it lets the cascade tell an override that MEANS something from one that
// does not, so an unusable override falls through to the tier rather than past it.
func UsableHeldCommandCeiling(v int) bool { return validateHeldCommandCeiling(v) == nil }

// OverrideHeldCommandCeiling returns the tenant's own HELD-command ceiling override, or
// nil when it declares none (or declares an unusable one — see
// EffectiveHeldCommandCeiling). A scalar, so it takes no dimension, unlike
// OverrideRate/OverrideBurst.
func (t *Tenant) OverrideHeldCommandCeiling() *int {
	if t.HeldCommandCeiling == nil || !UsableHeldCommandCeiling(*t.HeldCommandCeiling) {
		return nil
	}
	return t.HeldCommandCeiling
}

// EffectiveHeldCommandCeiling resolves how many commands this tenant may park in the
// HELD state, down the same cascade the ceilings use — tenant override → tier → nil
// (SourcePlatformDefault). A nil value means the enforcing service (command-delivery)
// substitutes its own configured default, which is itself a real bound: null is
// "inherit", NEVER "unlimited", and nothing in this path can produce an unlimited
// reading. That matters more here than for a rate, because a HELD backlog drains only
// when the devices come back: a fleet that stays offline accumulates in durable storage
// until an operator notices, which is precisely the case the ceiling is for.
//
// Like the shed priority it is a scalar end to end: it never passes through
// overridesFor / PerSecond, having neither a burst nor a rate unit. Unlike it, it is a
// ceiling rather than a band, so its usability rule is "a positive whole number", not
// "a point on the 1–100 scale".
func (t *Tenant) EffectiveHeldCommandCeiling() (*int, SettingSource) {
	if v := t.OverrideHeldCommandCeiling(); v != nil {
		return v, SourceOverride
	}
	if v := t.Tier.HeldCommandCeiling(); v != nil {
		return v, SourceTier
	}
	return nil, SourcePlatformDefault
}

// The three geofence caps (ADR-023 governance, ADR-065 tier), each with the Usable / Override /
// Effective trio every scalar in this file carries.
//
// 🔴 THEY CASCADE INDEPENDENTLY, AND THAT IS A DECISION, NOT AN ACCIDENT OF THE SHAPE. A tenant
// that overrides only its fence count inherits its tier's vertex ceiling and its tier's budget;
// there is no all-or-nothing group. Treating them as a group would mean an operator raising one
// cap silently reset the other two to the platform default — the same full-replace hazard the
// admin overrides guard against by being individually readable.
//
// Each Usable* rule is the tier validator, which includes that key's MAXIMUM. So an override
// above the maximum — reachable only by a direct out-of-band DB write, since both write doors
// reject it — falls through to the tier rather than being honoured, and a tenant cannot be
// escalated past the platform bound by editing a row.

// UsableGeoFencePositionCeiling reports whether a per-tenant per-fence position ceiling override
// is a live bound, by the same rule a tier's geoFencePositionCeiling is held to.
func UsableGeoFencePositionCeiling(v int) bool { return validateGeoFencePositionCeiling(v) == nil }

// UsableGeoFenceCeiling reports whether a per-tenant fence-count override is a live bound.
func UsableGeoFenceCeiling(v int) bool { return validateGeoFenceCeiling(v) == nil }

// UsableGeoFencePositionBudget reports whether a per-tenant whole-fence-set budget override is a
// live bound.
func UsableGeoFencePositionBudget(v int) bool { return validateGeoFencePositionBudget(v) == nil }

// OverrideGeoFencePositionCeiling returns the tenant's own per-fence position ceiling override, or
// nil when it declares none (or declares an unusable one).
func (t *Tenant) OverrideGeoFencePositionCeiling() *int {
	if t.GeoFencePositionCeiling == nil || !UsableGeoFencePositionCeiling(*t.GeoFencePositionCeiling) {
		return nil
	}
	return t.GeoFencePositionCeiling
}

// OverrideGeoFenceCeiling returns the tenant's own fence-count override, or nil to inherit.
func (t *Tenant) OverrideGeoFenceCeiling() *int {
	if t.GeoFenceCeiling == nil || !UsableGeoFenceCeiling(*t.GeoFenceCeiling) {
		return nil
	}
	return t.GeoFenceCeiling
}

// OverrideGeoFencePositionBudget returns the tenant's own whole-fence-set budget override, or nil
// to inherit.
func (t *Tenant) OverrideGeoFencePositionBudget() *int {
	if t.GeoFencePositionBudget == nil || !UsableGeoFencePositionBudget(*t.GeoFencePositionBudget) {
		return nil
	}
	return t.GeoFencePositionBudget
}

// EffectiveGeoFencePositionCeiling resolves how many positions ONE of this tenant's fences may
// carry, down the same cascade every ceiling uses — tenant override → tier → nil
// (SourcePlatformDefault). A nil value means device-management substitutes the platform default,
// which is itself a real bound: null is "inherit", NEVER "unlimited".
func (t *Tenant) EffectiveGeoFencePositionCeiling() (*int, SettingSource) {
	if v := t.OverrideGeoFencePositionCeiling(); v != nil {
		return v, SourceOverride
	}
	if v := t.Tier.GeoFencePositionCeiling(); v != nil {
		return v, SourceTier
	}
	return nil, SourcePlatformDefault
}

// EffectiveGeoFenceCeiling resolves how many fences this tenant may hold, down the same cascade.
func (t *Tenant) EffectiveGeoFenceCeiling() (*int, SettingSource) {
	if v := t.OverrideGeoFenceCeiling(); v != nil {
		return v, SourceOverride
	}
	if v := t.Tier.GeoFenceCeiling(); v != nil {
		return v, SourceTier
	}
	return nil, SourcePlatformDefault
}

// EffectiveGeoFencePositionBudget resolves how many positions this tenant's whole fence set may
// carry, down the same cascade. Unlike the two beside it this one bounds a SHARED resource —
// event-processing's geometry cache serves every tenant in one process — which is why its
// maximum is the only one of the three DERIVED (from the cache) rather than measured off a cost
// curve or a wire size. See core/governance for the derivation; this file should not retell it.
func (t *Tenant) EffectiveGeoFencePositionBudget() (*int, SettingSource) {
	if v := t.OverrideGeoFencePositionBudget(); v != nil {
		return v, SourceOverride
	}
	if v := t.Tier.GeoFencePositionBudget(); v != nil {
		return v, SourceTier
	}
	return nil, SourcePlatformDefault
}

// EffectiveCalculatedMetricsPerProfile resolves how many calculated metrics one of this
// tenant's profiles may publish: the tier's setting, else nil (SourcePlatformDefault),
// which device-management folds onto the platform default of zero. There is no
// per-tenant override level for this setting; the count is packaging, set on the tier.
func (t *Tenant) EffectiveCalculatedMetricsPerProfile() (*int, SettingSource) {
	if v := t.Tier.CalculatedMetricsPerProfile(); v != nil {
		return v, SourceTier
	}
	return nil, SourcePlatformDefault
}

// EffectiveFleetCeiling is tier-only. Only an omitted setting can inherit.
func (t *Tenant) EffectiveFleetCeiling(key string) (*int, SettingSource, error) {
	v, err := t.Tier.FleetCeiling(key)
	if err != nil {
		return nil, "", err
	}
	if v == nil {
		return nil, SourcePlatformDefault, nil
	}
	return v, SourceTier, nil
}

// EffectiveIntegrationsPerTenant resolves how many inbound integrations this tenant may
// hold: the tier's setting, else nil (SourcePlatformDefault), which device-management folds
// onto the platform default. There is no per-tenant override level for this setting; the
// count is packaging, set on the tier.
func (t *Tenant) EffectiveIntegrationsPerTenant() (*int, SettingSource) {
	if v := t.Tier.IntegrationsPerTenant(); v != nil {
		return v, SourceTier
	}
	return nil, SourcePlatformDefault
}

// EffectiveRulesPerTenant inherits the platform budget when the tier sets no ceiling.
func (t *Tenant) EffectiveRulesPerTenant() (*int, SettingSource) {
	if v := t.Tier.RulesPerTenant(); v != nil {
		return v, SourceTier
	}
	return nil, SourcePlatformDefault
}

// EffectiveSubscriptionsPerTenant returns the tier value or defers to the instance fallback.
func (t *Tenant) EffectiveSubscriptionsPerTenant() (*int, SettingSource) {
	if v := t.Tier.SubscriptionsPerTenant(); v != nil {
		return v, SourceTier
	}
	return nil, SourcePlatformDefault
}
