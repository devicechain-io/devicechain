// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !claimsfixture

package controljournal

import (
	"os/exec"
	"strings"
	"testing"
)

func TestOwnerFixtureExcludedFromProductionExports(t *testing.T) {
	// go doc inspects the production package source selected by the Go tool.
	out, err := exec.CommandContext(t.Context(), "go", "doc", "-all", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("inspect controljournal exports: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "\nfunc NewOwnerForTest(") {
		t.Fatal("untagged controljournal exports NewOwnerForTest")
	}
}
