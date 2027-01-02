// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package effect

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
)

func TestCommandPlanWire(t *testing.T) {
	p := Plan{
		Format: PlanVersion, Tenant: "example", Epoch: time.Unix(100, 0).UTC(), Definition: lamp(),
		Target: Binding{DeviceID: 1, ProfileID: 2, Version: 3}, MetricID: 4, DataType: "DOUBLE",
	}
	p.Sensor = p.Target
	raw, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodePlan(raw)
	if err != nil || got.Target.Generation != nil {
		t.Fatalf("unknown generation lost: %+v, %v", got, err)
	}
	if again, err := got.Encode(); err != nil || !bytes.Equal(raw, again) {
		t.Fatalf("unstable plan: %s, %v", again, err)
	}
	for _, edit := range [][2]string{
		{`"format":1`, `"format":2`}, {`"format":1`, `"format":1,"format":1`},
		{`"format":1`, `"format":1,"extra":0`}, {`"generation":null,`, ""},
		{`"deviceId":1`, `"deviceId":2`}, {`"metricId":4`, `"metricId":0`},
		{`"generation":null`, `"generation":0`}, {`"SELF"`, `"7"`},
	} {
		if _, err := DecodePlan(bytes.Replace(raw, []byte(edit[0]), []byte(edit[1]), 1)); err == nil {
			t.Errorf("accepted %v", edit)
		}
	}
	p.Definition.Unit = strings.Repeat("W", intent.MaxSpecBytes)
	if _, err := p.Encode(); err != ErrSize {
		t.Fatalf("encode limit: %v", err)
	}
	if _, err := DecodePlan(make([]byte, intent.MaxSpecBytes+1)); err != ErrSize {
		t.Fatalf("decode limit: %v", err)
	}
}
