// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-update-management/config"
	"github.com/stretchr/testify/require"
)

func sbomCaller(grants ...string) context.Context {
	return auth.WithClaims(core.WithTenant(context.Background(), "north"), &auth.Claims{
		Tenant: "north", TokenType: auth.TokenTypeAccess, Authorities: grants,
	})
}

func TestSBOMPreviewMixedPods(t *testing.T) {
	ctx := sbomCaller("*")
	tenants := map[string]bool{"north": true}
	on := &Api{SBOMPreview: config.SBOMPreview{Enabled: true, Tenants: tenants}}
	off := &Api{SBOMPreview: config.SBOMPreview{Tenants: tenants}}
	for _, pod := range []*Api{new(Api), off, on} {
		err := pod.AuthorizeSBOM(ctx, SBOMRead)
		if pod == on {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, auth.ErrForbidden)
		}
	}
}

func TestSBOMPreviewNeedsWholeSelectedTenant(t *testing.T) {
	api := &Api{SBOMPreview: config.SBOMPreview{Enabled: true}}
	ctx := sbomCaller("*")
	require.ErrorIs(t, api.AuthorizeSBOM(ctx, SBOMRead), auth.ErrForbidden)
	api.SBOMPreview.Tenants = map[string]bool{"south": true}
	require.ErrorIs(t, api.AuthorizeSBOM(ctx, SBOMRead), auth.ErrForbidden)
	require.ErrorIs(t, api.AuthorizeSBOM(core.WithTenant(ctx, "south"), SBOMRead), auth.ErrForbidden)

	api.SBOMPreview.Tenants["north"] = true
	require.ErrorIs(t, api.AuthorizeSBOM(tenantCtx("north"), SBOMRead), auth.ErrForbidden)
	require.ErrorIs(t, api.AuthorizeSBOM(core.WithTenant(t.Context(), "north"), SBOMRead), auth.ErrUnauthenticated)
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.ScopeAnchors = []string{"customer:west"}
	require.ErrorIs(t, api.AuthorizeSBOM(ctx, SBOMRead), auth.ErrScopeUnsupported)
}

func TestSBOMDirectAccessRequiresEveryGrant(t *testing.T) {
	api := &Api{SBOMPreview: config.SBOMPreview{Enabled: true, Tenants: map[string]bool{"north": true}}}
	reader := sbomCaller("artifact:read")
	require.NoError(t, api.AuthorizeSBOM(reader, SBOMRead))
	require.ErrorIs(t, api.AuthorizeSBOM(sbomCaller("*"), ""), auth.ErrForbidden)

	for op, extra := range map[SBOMOperation]string{
		SBOMAttach:   "artifact:write",
		SBOMImport:   "artifact:trust",
		SBOMDecision: "artifact:trust",
		SBOMDevices:  "device:read",
	} {
		t.Run(string(op), func(t *testing.T) {
			require.ErrorIs(t, api.AuthorizeSBOM(reader, op), auth.ErrForbidden)
			require.ErrorIs(t, api.AuthorizeSBOM(sbomCaller(extra), op), auth.ErrForbidden)
			require.NoError(t, api.AuthorizeSBOM(sbomCaller("artifact:read", extra), op))
		})
	}
}
