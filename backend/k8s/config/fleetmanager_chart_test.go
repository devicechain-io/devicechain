// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"bytes"
	"os"
	"testing"
)

// TestFleetChartCarriesTheGeneratedCRD holds the Preview fleet manager chart's copy of the
// FleetManager CRD byte-identical to the one controller-gen writes here. The chart installs its
// copy; this directory is where the kind is generated. A copy that drifted would install a schema
// the operator's own admission tests never saw. `make manifests` refreshes both.
//
// It reads a file outside this module, so it runs with -count=1 (CI does) and is selected by
// hack/ci-select.py for any change under deploy/helm/.
func TestFleetChartCarriesTheGeneratedCRD(t *testing.T) {
	const name = "core.devicechain.io_fleetmanagers.yaml"
	generated, err := overlay.ReadFile("crd/bases/" + name)
	if err != nil {
		t.Fatal(err)
	}
	shipped, err := os.ReadFile("../../../deploy/helm/devicechain-fleet/crds/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(normalizeNewlines(generated), normalizeNewlines(shipped)) {
		t.Fatalf("deploy/helm/devicechain-fleet/crds/%s differs from config/crd/bases/%s; run `make manifests` in backend/k8s", name, name)
	}
	if !bytes.Contains(shipped, []byte("name: fleetmanagers.core.devicechain.io")) {
		t.Fatal("the chart's CRD is not the FleetManager CRD")
	}
}

// normalizeNewlines tolerates a Windows checkout with autocrlf; content must otherwise match.
func normalizeNewlines(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }
