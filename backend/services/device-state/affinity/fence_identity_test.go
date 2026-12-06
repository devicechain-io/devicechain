// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import "testing"

func TestFenceLockUsesLeaseRowIdentity(t *testing.T) {
	a, err := NewFence("instance-a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewFence("instance-b")
	if err != nil {
		t.Fatal(err)
	}
	key := a.LockKey(RoutingVersion, 0)
	if key != b.LockKey(RoutingVersion, 0) {
		t.Fatal("callers using the same lease row must take the same lock")
	}
	if key == a.LockKey(RoutingVersion+1, 0) || key == a.LockKey(RoutingVersion, 1) {
		t.Fatal("different lease rows must have different locks")
	}
}
