// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import "fmt"

// EnvAssistantPreview opts the instance in to the Console assistant. It is not a configuration
// key, so that a pod of the previous release still parses the shared configuration during a rollout.
const EnvAssistantPreview = "DC_ASSISTANT_PREVIEW"

// AssistantPreview reads the opt-in. A value it does not know is an error.
func AssistantPreview(getenv func(string) string) (bool, error) {
	switch getenv(EnvAssistantPreview) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	}
	return false, fmt.Errorf("%s must be true or false", EnvAssistantPreview)
}
