// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"strconv"
)

// EnvFailedReplayActivation carries the number dcctl issued when it switched failed-event
// replay on. The chart sets it on device-management and event-management only.
const EnvFailedReplayActivation = "DC_FAILED_REPLAY_ACTIVATION"

// FailedReplayActivation reads the activation number, or 0 with replay off. A value that is not
// a number is refused: reading it as off would store events without receipts.
func FailedReplayActivation(getenv func(string) string) (int64, error) {
	raw := getenv(EnvFailedReplayActivation)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be the positive number dcctl issued", EnvFailedReplayActivation)
	}
	return n, nil
}
