// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"slices"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/stretchr/testify/require"
)

func TestDiagnosticGrantsFollowThePreviewSwitches(t *testing.T) {
	for _, tc := range []struct {
		preview mscfg.DiagnosticsPreview
		enabled bool
	}{
		{mscfg.DiagnosticsPreview{}, false},
		{mscfg.DiagnosticsPreview{CrashFiles: true}, true},
		{mscfg.DiagnosticsPreview{RequestedLogs: true}, true},
	} {
		var manager identity.Manager
		var service admin.Service
		configureDiagnosticGrants(&manager, &service, tc.preview)
		for _, grant := range []auth.Authority{auth.DiagnosticRead, auth.DiagnosticRequest} {
			require.Equal(t, tc.enabled, slices.Contains(service.TenantRoleAuthorities(), string(grant)))
		}
	}
}
