// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build race

package agent

// raceEnabled is true under the race detector, which slows the agent by an order of magnitude.
const raceEnabled = true
