// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"net"
	"testing"
)

// UseFreeTCPPort sets port to an unused, positive TCP port and restores it at cleanup.
// Call after initialization and before starting the server, and register server cleanup
// afterwards so the server stops before the port setting is restored.
//
// This listen-and-close workaround is for servers whose test seam cannot use zero
// (GraphQL treats zero as 8080). The port is not reserved after the listener closes;
// servers that support binding port zero directly should prefer that instead (UseEphemeralTCPPort).
//
// 🔴 THAT GAP IS A RACE, NOT A THEORY. Between the close here and the server's bind, another
// process on the machine (a sibling test binary under `go test ./...`, which runs packages in
// parallel) or an outbound connection of this very process can be handed the same ephemeral
// port, and the server then fails to start with "address already in use". It did so in
// device-management's catalog boot test.
func UseFreeTCPPort(t testing.TB, port *int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find a free TCP port: %v", err)
	}
	freePort := int32(ln.Addr().(*net.TCPAddr).Port)
	if err := ln.Close(); err != nil {
		t.Fatalf("close the TCP port probe: %v", err)
	}
	previous := *port
	*port = freePort
	t.Cleanup(func() { *port = previous })
}

// UseEphemeralTCPPort sets port to zero and restores it at cleanup, for a server whose seam
// passes the port to listen(2) unchanged: the operating system then picks a free port in the
// same call that binds it, so there is no moment at which a chosen port is unreserved and
// nothing for another process to take. service.ProbesPort is such a seam (its probe servers
// bind port zero, and report what they bound).
//
// Use it instead of UseFreeTCPPort wherever the server accepts zero. Register server cleanup
// afterwards so the server stops before the port setting is restored.
func UseEphemeralTCPPort(t testing.TB, port *int32) {
	t.Helper()
	previous := *port
	*port = 0
	t.Cleanup(func() { *port = previous })
}
