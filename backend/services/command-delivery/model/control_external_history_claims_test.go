// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

package model

import "testing"

// An enforcing build asks an ENFORCE tenant for its released owner, which only the
// claimsfixture tag can make, so the same test runs here on that build.
func TestSparkplugTenantClaimsWithAReleasedOwner(t *testing.T) {
	TestSparkplugTenantClaims(t)
}
