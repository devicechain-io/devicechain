// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcome

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
)

func TestReviewWire(t *testing.T) {
	s := mustParse(t, thermostat)
	r := Review{Binding: Binding{Tenant: "room", Token: "heat", Version: 1, Publisher: "owner", CompilerBuild: "build", RequiredApprovals: 1, PolicyGeneration: 1,
		Incarnation: 7, Baseline: Facts{Incarnation: 7, ReportStatus: "APPLIED", ReportedAt: time.Now().UTC()}}}
	wire, digest, err := r.Freeze(s)
	setting, _ := ledger.Canonical(approved.SettingMeasurement)
	if err != nil || !bytes.Contains(wire, append([]byte(`"settingMeasurement":`), setting...)) {
		t.Fatalf("missing setting measurement: %s %v", wire, err)
	}
	if _, err := ParseReview(wire, digest); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseReview(wire, "sha256:"+digest[8:]+digest[7:8]); err == nil {
		t.Fatal("accepted review with another digest")
	}
	for _, bad := range [][]byte{
		bytes.Replace(wire, []byte("{"), []byte(`{"extra":1,`), 1),
		bytes.Replace(wire, []byte(`"Generation":0,`), nil, 1),
	} {
		digest, _ := ledger.Digest(json.RawMessage(bad))
		if _, err := ParseReview(bad, digest); err == nil {
			t.Fatal("accepted extra or missing field")
		}
	}
}
