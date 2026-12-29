// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package solutionwire

import "encoding/json"

// MaxPackageBytes bounds a package request between the two services, which carries every rule and
// metric of the profile. The file inside it keeps the far smaller limit of its own.
const MaxPackageBytes = 2 << 20

// MaxFileBytes bounds a package file.
const MaxFileBytes = 32 << 10

type Refusal string
type ExportReason string
type Missing string
type RuleRefusal string

// ExportRequest carries the selected published rows in request order. For
// verdicts only, send published rules in batches with no selection limit on
// the profile itself. Each answer is positional, with no source identifiers.
type ExportRequest struct {
	Label        string
	Revision     int
	Rules        []SourceRule
	Metrics      []SourceMetric
	VerdictsOnly bool
}

type ExportAnswer struct {
	Reasons  []ExportReason // Empty reason means exportable.
	FileJSON string
	Refusal  Refusal
}

type PlanRequest struct {
	PackageJSON string
	Bindings    PackageBindings
	Target      *PackageTarget
}

type PlanAnswer struct {
	Label    string
	Revision int
	Metrics  []Reading
	Alarms   []RulePlan
	Refusal  Refusal
}

// SourceRule is one selected rule of a published profile version.
type SourceRule struct {
	Name        string // the rule's own name; empty when it has none
	Definition  []byte
	Enabled     bool
	GroupScoped bool // limited to an entity group
}

// SourceMetric is one metric of the same version. Unit is empty when it has none.
type SourceMetric struct {
	Key, DataType, Unit string
	Calculated          bool
}

// PackageBindings maps local metric keys to measured keys and alarm keys to
// proposed new rule tokens. Version 1 fixes the alarm key and action.
type PackageBindings struct {
	Profile string
	Metrics map[string]string
	Tokens  map[string]string
}

// PackageTarget is one consistent read of the active profile, effective policy
// and draft. Clean requires equality with publication and no pending policy
// change. TakenTokens covers the tenant, including rules on other profiles.
type PackageTarget struct {
	Tenant, Profile              string
	ProfileID                    uint
	Version                      int32
	Protected, Clean, RaiseAlarm bool
	Metrics                      []*TargetMetric
	Rules                        []*TargetRule
	TakenTokens                  map[string]bool
}

type TargetMetric struct {
	Metric    Reading
	Tenant    string
	ProfileID uint
	Measured  bool
}

type TargetRule struct {
	Tenant, Token, Name  string
	ProfileID            uint
	Enabled, ProfileWide bool
	Definition           []byte
}

// Reading is one reading of the device.
type Reading struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	DataType string `json:"dataType"`
	Unit     string `json:"unit,omitempty"`
}

// Alarm raises while a reading compares true, or once it has for ForSeconds.
type Alarm struct {
	Key        string   `json:"key"`
	Name       string   `json:"name"`
	Metric     string   `json:"metric"`
	Op         string   `json:"op"`
	Threshold  *float64 `json:"threshold"`
	ForSeconds int      `json:"forSeconds,omitempty"`
	Severity   string   `json:"severity"`
}

// Check is one tested expectation of one alarm: a value, how long it was held, and the outcome.
type Check struct {
	AlarmKey string
	Expect   string
	Value    float64
	Seconds  int
	Passed   bool
}

// RulePlan keeps the package key separate from the bound local measurement.
type RulePlan struct {
	Alarm       Alarm
	Measurement string
	Missing     []Missing
	Refusals    []RuleRefusal
	Existing    []string
	Identical   bool
	Checks      []Check
	Create      *Rule
}

// DecodePackage accepts exactly the encoding/json.Marshal representation used
// by both services. The round trip rejects omitted, unknown, duplicate and
// mis-cased fields, including a missing false or empty snapshot field.
func DecodePackage[T ExportRequest | ExportAnswer | PlanRequest | PlanAnswer](text string) (T, Refusal) {
	var zero, v T
	if len(text) > MaxPackageBytes {
		return zero, "TOO_LARGE"
	}
	if json.Unmarshal([]byte(text), &v) != nil {
		return zero, "INVALID_FILE"
	}
	if b, err := json.Marshal(v); err != nil || string(b) != text {
		return zero, "INVALID_FILE"
	}
	return v, ""
}
