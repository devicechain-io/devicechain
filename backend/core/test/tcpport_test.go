// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"net"
	"testing"
)

// UseEphemeralTCPPort hands the server port zero, so the operating system picks the port in
// the call that binds it, and puts the previous value back when the test ends.
func TestUseEphemeralTCPPort(t *testing.T) {
	port := int32(8080)
	t.Run("sets zero and restores", func(t *testing.T) {
		t.Run("inner", func(t *testing.T) {
			UseEphemeralTCPPort(t, &port)
			if port != 0 {
				t.Fatalf("port = %d during the test, want 0", port)
			}
			// Zero is bindable and yields a distinct live port each time: the property a
			// server relies on when it passes the setting to listen unchanged.
			a, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			b, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			if a.Addr().(*net.TCPAddr).Port == b.Addr().(*net.TCPAddr).Port {
				t.Fatal("two zero binds returned the same port")
			}
		})
		if port != 8080 {
			t.Fatalf("port = %d after the test, want the previous 8080", port)
		}
	})
}
