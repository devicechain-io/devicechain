// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"fmt"
	"strings"
)

// ParseTenantList reads a setting that switches a feature on for the tenants an operator names: a
// comma-separated list of tenant tokens. Empty is an empty set, which means off. Anything that is
// not such a list is refused, so a typo fails the start rather than silently enabling nothing.
// setting is the variable's name, for the error.
func ParseTenantList(setting, raw string) (map[string]bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	tenants := map[string]bool{}
	for _, t := range strings.Split(raw, ",") {
		t = strings.TrimSpace(t)
		if ValidateToken(t) != nil {
			return nil, fmt.Errorf("%s must be a comma-separated list of tenant tokens, got %q", setting, raw)
		}
		tenants[t] = true
	}
	return tenants, nil
}
