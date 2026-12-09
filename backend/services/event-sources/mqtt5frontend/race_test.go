// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build race

package frontend

// raceEnabled is true under the race detector. It instruments every allocation and drops
// sync.Pool entries at random, so heap measurements describe the detector, not the decoder.
const raceEnabled = true
