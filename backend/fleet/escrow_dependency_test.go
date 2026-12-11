// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"os/exec"
	"strings"
	"testing"
)

// Check the fleet module's production build graph, including transitive imports.
func TestFleetDoesNotLinkRootKeyEscrow(t *testing.T) {
	const escrow = "github.com/devicechain-io/dc-microservice/secrets/escrow"
	output, err := exec.CommandContext(t.Context(), "go", "list", "-deps", "./...").CombinedOutput()
	if err != nil {
		t.Fatalf("list fleet dependencies: %v\n%s", err, output)
	}
	for _, dependency := range strings.Fields(string(output)) {
		if dependency == escrow {
			t.Fatalf("fleet must exclude root key escrow from its build graph: %s", dependency)
		}
	}
}
