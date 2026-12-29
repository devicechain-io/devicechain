// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build race

package agent

// raceEnabled is true under the race detector, which slows a full spool too much to measure it.
const raceEnabled = true
