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
