// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcome

import (
	"errors"
	"os"
)

// PreviewEnabled reads the same process switch in automation and device-management.
// Only absence defaults to off. An explicitly empty value is a configuration error.
func PreviewEnabled() (bool, error) {
	const key = "DC_OUTCOME_INTENTS_PREVIEW"
	value, set := os.LookupEnv(key)
	if !set || value == "false" {
		return false, nil
	}
	if value == "true" {
		return true, nil
	}
	return false, errors.New(key + " must be true or false")
}
