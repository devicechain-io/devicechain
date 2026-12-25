// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import "fmt"

// EnvAreas3DPreview opts the instance in to 3D areas. device-management reads the same variable. It is
// not a configuration key, so that a pod of the previous release still parses the shared configuration
// during a rollout.
const EnvAreas3DPreview = "DC_AREAS_3D_PREVIEW"

// Areas3DPreview reads the opt-in. A value it does not know is an error.
func Areas3DPreview(getenv func(string) string) (bool, error) {
	switch getenv(EnvAreas3DPreview) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	}
	return false, fmt.Errorf("%s must be true or false", EnvAreas3DPreview)
}
