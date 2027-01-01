// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"os"
	"strings"
	"testing"
)

// The console's IFC import proposes testdata/ifc-plan.json, which its preview.test.ts holds it to:
// rooms turned onto two landmarks and rounded to millimetres, concave and sharing walls.
func TestBuildingPlanFromIFC(t *testing.T) {
	raw, err := os.ReadFile("testdata/ifc-plan.json")
	if err != nil {
		t.Fatal(err)
	}
	checkPlan(t, string(raw), true)
	// The same plan with one corner moved into the next room is refused, so the check above looked.
	moved := strings.Replace(string(raw), `"polygon":[[6.196,5.732],[8.794`, `"polygon":[[5.33,5.232],[8.794`, 1)
	if moved == string(raw) {
		t.Fatal("the corner to move is not in the plan")
	}
	checkPlan(t, moved, false)
}

// Several storeys of a file become floors of one plan: testdata/ifc-floors-plan.json, which the console's
// storeys.test.ts holds its import to.
func TestBuildingFloorsFromIFC(t *testing.T) {
	raw, err := os.ReadFile("testdata/ifc-floors-plan.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := readBuildingDocument(raw, false); err != nil {
		t.Fatal(err)
	}
	// The basement as high as its highest room would reach into the ground floor.
	high := strings.Replace(string(raw), `"height":3.5`, `"height":5`, 1)
	if high == string(raw) {
		t.Fatal("the height to change is not in the plan")
	}
	if _, _, err := readBuildingDocument([]byte(high), false); err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("want the floors to overlap, got %v", err)
	}
}
