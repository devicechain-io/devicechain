// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build race

package model

// raceEnabled is true under the race detector, which runs the scheduler tests of many
// tenants an order of magnitude slower.
const raceEnabled = true
