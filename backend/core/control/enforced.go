// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !claims_dormant

package control

// Enforced is a build constant: this build refuses effects under a claim, but only for a
// tenant whose activation is verified in ENFORCE. Every other tenant stays in SHADOW.
const Enforced = true
