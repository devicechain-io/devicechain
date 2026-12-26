// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"errors"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-microservice/auth"
)

// A crossing rule is refused at publish until 3D areas are on.
func TestCrossingRulesNeed3DAreas(t *testing.T) {
	in := []detectionRuleInput{{Token: "lap", Definition: `{"name":"Lap","type":"crossing","gate":"start","direction":"forward","gap":"300ms"}`}}
	t.Cleanup(func() { rules.SetCrossings(false) })
	for _, on := range []bool{false, true} {
		rules.SetCrossings(on)
		res, err := (&SchemaResolver{}).ValidateDetectionRules(authedContext(auth.DeviceRead), validateArgs{Rules: in})
		if err != nil {
			t.Fatal(err)
		}
		if on != (len(res.errors) == 0) {
			t.Errorf("3D areas on=%v: %+v", on, res.errors)
		}
		if !on && !strings.Contains(res.errors[0].message, "not enabled") {
			t.Errorf("the refusal must say why: %q", res.errors[0].message)
		}
	}
}

// Knowing when a device passed a gate is knowing where it was.
func TestGateCrossingsNeedLocationRead(t *testing.T) {
	_, err := (&SchemaResolver{}).GateCrossings(authedContext(auth.DeviceRead), struct {
		GateToken   string
		DeviceToken *string
		StartTime   string
		EndTime     string
		PageSize    *int32
		After       *string
	}{GateToken: "start"})
	if !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("got %v", err)
	}
}
