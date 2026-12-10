// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import "testing"

// The derivation is stored (review approvals, fleet provider grants), so its output is pinned to
// a literal: changing the prefix, the domain string or the encoding orphans every stored value.
func TestIdentityIncarnationIsPinned(t *testing.T) {
	if got, want := IdentityIncarnation("epoch-1"), "inc1.aETD_Dri4BQ9YVOYdexdF5y36_hLhzE7jMvtKMfgNNw"; got != want {
		t.Fatalf("IdentityIncarnation(epoch-1) = %q, want %q", got, want)
	}
	if IdentityIncarnation("epoch-1") == IdentityIncarnation("epoch-2") {
		t.Fatal("two epochs must name two incarnations")
	}
	if got := IdentityIncarnation(""); got != "" {
		t.Fatalf("an empty epoch must name no incarnation, got %q", got)
	}
}
