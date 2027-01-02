// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package installtui

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dcctl/internal/installtui/terminal"
)

// On a cluster without cert-manager the TLS choice is off, says why, and cannot be
// ticked; the command carries no flag for it, since bootstrap settles it from the cluster.
func TestTLSCannotBeTickedOnAClusterWithoutCertManager(t *testing.T) {
	m := newInstanceModel(InstanceSeed{Name: "acme", NoCertManager: true, FromFlag: map[string]bool{}})
	m.setFocus(fieldTLS)
	m.update(bsKey("space"))
	if c := m.choices(); !c.NoTLS || c.Given["no-tls"] {
		t.Fatalf("no-tls %v, given %v", c.NoTLS, c.Given["no-tls"])
	}
	body := strings.Join(m.screen(newBSTheme(terminal.Capabilities{Width: 100, Height: 30})).body, "\n")
	body = bsStrip(body)
	if !strings.Contains(body, "without cert-manager") || strings.Contains(body, "[x] ") {
		t.Fatalf("the TLS row:\n%s", body)
	}
	for _, k := range m.keys() {
		if k.Help().Desc == "toggle" {
			t.Fatal("the key bar still offers a toggle")
		}
	}
}
