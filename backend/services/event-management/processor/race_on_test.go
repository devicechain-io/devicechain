// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build race

package processor

// raceEnabled is true under the race detector, which adds allocations of its own: a test that
// compares allocation counts leaves out that comparison there.
const raceEnabled = true
