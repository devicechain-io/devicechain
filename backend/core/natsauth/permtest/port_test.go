// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package permtest

import (
	"net/url"
	"testing"
)

func TestBrokerPortRejectsValuesOutsideTCPRange(t *testing.T) {
	for _, tt := range []struct {
		port string
		want uint32
		bad  bool
	}{
		{"0", 0, false},
		{"4222", 4222, false},
		{"65535", 65535, false},
		{"65536", 0, true},
		{"4294967296", 0, true},
		{"18446744073709551616", 0, true},
		{"", 0, true},
	} {
		t.Run(tt.port, func(t *testing.T) {
			u, err := url.Parse("nats://127.0.0.1:" + tt.port)
			if err != nil {
				t.Fatal(err)
			}
			got, err := brokerPort(u)
			if tt.bad {
				if err == nil {
					t.Fatalf("port %q accepted as %d", tt.port, got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("port %q = %d, %v; want %d, nil", tt.port, got, err, tt.want)
			}
		})
	}
}
