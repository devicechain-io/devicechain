// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"errors"
	"strings"
)

// ShareLinkTenantsEnv is the tenant opt-in read by both services.
const ShareLinkTenantsEnv = "DC_DASHBOARD_SHARE_LINK_TENANTS"

// ParseShareLinkTenants parses the tenant opt-in at service startup.
func ParseShareLinkTenants(configured string) (map[string]bool, error) {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return nil, nil
	}
	tenants := make(map[string]bool)
	for _, tenant := range strings.Split(configured, ",") {
		tenant = strings.TrimSpace(tenant)
		if ValidateToken(tenant) != nil {
			return nil, errors.New(ShareLinkTenantsEnv + " must contain comma-separated tenant tokens")
		}
		tenants[tenant] = true
	}
	return tenants, nil
}
