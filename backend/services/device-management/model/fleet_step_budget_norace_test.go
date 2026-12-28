// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !race

package model

import "time"

// fleetTestStepBudget bounds one step of the snapshot tests, so a hang names its step.
const fleetTestStepBudget = 2 * time.Minute
