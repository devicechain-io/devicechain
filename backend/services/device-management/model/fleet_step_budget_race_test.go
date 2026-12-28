// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build race

package model

import "time"

// The race detector makes the 100,000-row steps about 25 times slower: the slowest takes almost two
// minutes on a CI runner. The step budget still ends a hang well inside the job's 30 minutes.
const fleetTestStepBudget = 6 * time.Minute
