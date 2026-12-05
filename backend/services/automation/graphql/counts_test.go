// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

const countsQuery = `{ intentConfigurationCounts(token: "t") { availability reason snapshot { memberCount } } }`

func TestConfigurationCountsRequiresTenantWideDeviceAndIntentRead(t *testing.T) {
	checks := 0
	r := &SchemaResolver{Lifecycle: &Lifecycle{Strict: func(string) bool { checks++; return false }}}
	scoped := auth.WithClaims(core.WithTenant(context.Background(), "acme"), &auth.Claims{
		Tenant: "acme", TokenType: auth.TokenTypeAccess, ScopeAnchors: []string{"customer:acme"},
		Authorities: []string{string(auth.IntentRead), string(auth.DeviceRead)},
	})
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want error
	}{
		{"device read alone", reader("acme", auth.DeviceRead), auth.ErrForbidden},
		{"intent read alone", reader("acme", auth.IntentRead), auth.ErrForbidden},
		{"scoped member", scoped, auth.ErrScopeUnsupported},
		{"no tenant", reader("", auth.IntentRead, auth.DeviceRead), auth.ErrUnauthenticated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errs := exec(t, r, tc.ctx, countsQuery)
			require.Len(t, errs, 1)
			require.ErrorIs(t, errs[0], tc.want)
		})
	}
	require.Zero(t, checks, "authorization must precede lifecycle lookup and demand")
	ctx := reader("acme", auth.IntentRead, auth.DeviceRead)
	require.Equal(t, CodeDependencyUnavailable, code(t, exec(t, r, ctx, countsQuery)))
	require.Equal(t, 1, checks)
	r.Lifecycle = nil
	require.Equal(t, CodeDependencyUnavailable, code(t, exec(t, r, ctx, countsQuery)))
}
