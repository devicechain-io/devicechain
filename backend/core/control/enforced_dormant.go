// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claims_dormant

package control

// Enforced is off under the claims_dormant tag, whatever the shipped build says. CI uses
// the tag to keep running the tests of the switched-off build; no released binary sets it
// (hack/claims-enforced-tests.py --check-release).
const Enforced = false
