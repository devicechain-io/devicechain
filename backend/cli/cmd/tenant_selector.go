// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/spf13/cobra"
)

// resolveTenant uses the caller's registry or membership roster.
func resolveTenant(cmd *cobra.Command, selection string, identity userclient.IdentityAuth, userURL, adminURL string, writes bool) (string, error) {
	for _, membership := range identity.Memberships {
		if membership.Tenant == selection {
			return selection, nil
		}
	}

	var registry struct{ Tenants []userclient.Membership }
	err := identity.QueryAdmin(cmd.Context(), adminURL, `{tenants{tenant:token tenantName:name}}`, &registry)
	var status *userclient.StatusError
	if userclient.AllHaveCode(err, "FORBIDDEN") || errors.As(err, &status) && status.StatusCode == http.StatusForbidden {
		registry.Tenants, err = identity.ReadTenantNames(cmd.Context(), userURL)
	}
	if err != nil {
		registry.Tenants = nil
	}
	return chooseTenant(cmd, selection, registry.Tenants, writes)
}

// chooseTenant picks the one tenant a selection names from the tenants the caller may see: an exact
// ID first, then a unique exact name, otherwise a refusal; a bare ID that nothing lists stays literal.
func chooseTenant(cmd *cobra.Command, selection string, visible []userclient.Membership, writes bool) (string, error) {
	var ids []string
	name := strings.TrimSpace(selection)
	for _, tenant := range visible {
		if tenant.Tenant == selection {
			return selection, nil
		}
		if tenant.Tenant != "" && name == strings.TrimSpace(tenant.TenantName) {
			ids = append(ids, tenant.Tenant)
		}
	}
	switch len(ids) {
	case 0:
		if core.ValidateToken(selection) != nil {
			return "", fmt.Errorf("no visible tenant matched %q; specify its exact ID", selection)
		}
		return selection, nil
	case 1:
		id := ids[0]
		if writes && !stdinIsTerminal() {
			return "", fmt.Errorf("tenant name %q resolved to ID %q; specify that exact ID without a terminal", name, id)
		}
		_, err := fmt.Fprintf(cmd.ErrOrStderr(), "Tenant %q (ID %q)\n", name, id)
		return id, err
	default:
		slices.Sort(ids)
		return "", fmt.Errorf("tenant name %q is ambiguous (IDs %q); specify the exact ID", name, ids)
	}
}
