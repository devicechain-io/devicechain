// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package selector

import (
	"errors"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/semantic/capability"
)

func TestSemanticGrammarV1(t *testing.T) {
	const area = `inArea("district-4")`
	const point = `hasCapability("lighting:dimLevel", "setpoint")`
	const facet = `attr["coastal"] == true || "street" in attr`
	for _, src := range []string{
		area + " && " + point + " && (" + facet + ")",
		"(" + facet + ") && (" + point + " && " + area + ")",
		`inArea("district-\u0034")` + " && " + point + " && (" + facet + ")",
	} {
		got, err := CompileSemanticV1(src)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		want := SemanticSelector{AreaToken: "district-4", CapabilityTerm: "lighting:dimLevel", Role: "setpoint", FacetCEL: facet}
		if got != want {
			t.Errorf("compile %s = %+v, want %+v", src, got, want)
		}
	}
	if got, err := CompileSemanticV1(area); err != nil || got != (SemanticSelector{AreaToken: "district-4"}) {
		t.Fatalf("Area-only: %+v, %v", got, err)
	}
	if got, err := CompileSemanticV1(area + ` && hasCapability("lighting:illuminance", "measure")`); err != nil || got.Role != "measure" {
		t.Fatalf("measure: %+v, %v", got, err)
	}
	const compound = area + ` && ("street" in attr || "site" in attr) && attr["coastal"] == true`
	got, err := CompileSemanticV1(compound)
	if err != nil || got.FacetCEL != `("street" in attr || "site" in attr) && (attr["coastal"] == true)` {
		t.Fatalf("compound facets: %+v, %v", got, err)
	}
	for _, src := range []string{
		point, facet, "!" + area, area + " || " + point, area + " && " + area,
		area + " && " + point + " && " + point, area + " && (" + point + " || " + facet + ")",
		`inArea(memberType)`, `inArea("")`, `inArea(4)`, `"district-4".inArea()`,
		area + ` && hasCapability(memberType, "setpoint")`,
		area + ` && hasCapability("lighting:dimLevel", "")`,
		area + ` && hasCapability("lighting:dimLevel", "action")`,
		area + ` && hasCapability("", "measure")`,
		area + ` && has(attr.coastal)`,
		area + ` && memberType == "device"`,
	} {
		if _, err := CompileSemanticV1(src); !errors.Is(err, capability.InvalidSelector) {
			t.Errorf("compile %s: got %v, want INVALID_SELECTOR", src, err)
		}
	}
}

func TestSemanticGrammarV1Cost(t *testing.T) {
	const area = `inArea("district-4")`
	if _, err := CompileSemanticV1(strings.Repeat(" ", MaxSemanticSelectorBytes-len(area)) + area); err != nil {
		t.Fatalf("selector at byte ceiling: %v", err)
	}
	if _, err := CompileSemanticV1(strings.Repeat(" ", MaxSemanticSelectorBytes-len(area)+1) + area); !errors.Is(err, capability.TargetCostExceeded) {
		t.Fatalf("selector over byte ceiling: %v", err)
	}
	if _, err := CompileSemanticV1(area + strings.Repeat(` && attr["coastal"] == true`, MaxSelectorLeaves+1)); !errors.Is(err, capability.TargetCostExceeded) {
		t.Fatalf("excessive facet work: %v", err)
	}
}

func TestLegacyGroupSelectorV1Boundary(t *testing.T) {
	if SchemaVersion != 1 {
		t.Fatalf("saved group schema version = %d, want 1", SchemaVersion)
	}
	if _, err := Compile(`"street" in attr`, "device"); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{`inArea("district-4")`, `hasCapability("lighting:dimLevel", "setpoint")`} {
		var compileErr *CompileError
		if _, err := Compile(src, "device"); !errors.As(err, &compileErr) {
			t.Errorf("saved groups must reject %s at type check: %v", src, err)
		}
	}
}
