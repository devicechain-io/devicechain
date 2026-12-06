// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package capability defines the AO-7 vocabulary and semantic target contracts.
// An Area target includes its root and descendants in the Area containment
// forest. Only the tenant's exact live assigned DEVICE-to-AREA edges are
// placement edges. A device can have several placements and contributes one
// member per incarnation. Area fences and coordinates do not define placement.
package capability

// Role identifies the purpose of a concrete endpoint for a capability.
type Role string

const (
	Setpoint Role = "setpoint"
	Measure  Role = "measure"
)

func (r Role) Valid() bool { return r == Setpoint || r == Measure }

// Definition describes the endpoint a term may bind in one role. Units are
// canonical UCUM codes. V1 bindings are identity mappings in that unit.
type Definition struct {
	EndpointKind string
	ValueType    string
	Unit         string
}

const (
	LightingPackID      = "devicechain-lighting"
	LightingPackVersion = "1"
	LightingPrefix      = "lighting"

	lightingNamespace = "https://devicechain.io/vocab/lighting#"
	DimLevel          = lightingNamespace + "dimLevel"
	Illuminance       = lightingNamespace + "illuminance"
)

// BuiltinV1 is the first built-in vocabulary fixture. The authoring prefix
// LightingPrefix is an alias for lightingNamespace. Callers supply expanded IRIs.
func BuiltinV1(iri string, role Role) (Definition, bool) {
	switch {
	case iri == DimLevel && role == Setpoint:
		return Definition{"CONFIGURATION_KEY", "DOUBLE", "%"}, true
	case iri == DimLevel && role == Measure:
		return Definition{"METRIC", "DOUBLE", "%"}, true
	case iri == Illuminance && role == Measure:
		return Definition{"METRIC", "DOUBLE", "lx"}, true
	default:
		return Definition{}, false
	}
}

// Refusal is a stable v1 code. Callers may wrap it with diagnostic context.
type Refusal string

func (code Refusal) Error() string { return string(code) }

const (
	InvalidSelector       Refusal = "INVALID_SELECTOR"
	AreaNotFound          Refusal = "AREA_NOT_FOUND" // Also used for foreign Area tokens.
	VocabularyUnavailable Refusal = "VOCABULARY_UNAVAILABLE"
	ClosureStale          Refusal = "CLOSURE_STALE"
	ProfileBindingInvalid Refusal = "PROFILE_BINDING_INVALID"
	TargetTooLarge        Refusal = "TARGET_TOO_LARGE"
	TargetCostExceeded    Refusal = "TARGET_COST_EXCEEDED"
	TargetBusy            Refusal = "TARGET_BUSY"
	TargetTimeout         Refusal = "TARGET_TIMEOUT"
	DependencyUnavailable Refusal = "DEPENDENCY_UNAVAILABLE"
	SnapshotConflict      Refusal = "CONFLICT" // A request ID was reused with a different actor or target.
	SnapshotExpired       Refusal = "SNAPSHOT_EXPIRED"
	QuotaExceeded         Refusal = "QUOTA_EXCEEDED"
)
