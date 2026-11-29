// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/test/isolationsweep"
	"github.com/stretchr/testify/require"
)

// automationAuthorities is what the automation area's service token carries. It is
// written out rather than read from auth.ServiceCeiling because the area is not in that
// table yet; once it is, this literal must equal ServiceCeiling("automation").
var automationAuthorities = []auth.Authority{auth.DeviceRead, auth.TenantRead}

func walkCommandDelivery(t *testing.T, authorities ...auth.Authority) []string {
	t.Helper()
	ctx, _ := newWireTestCtx(t)
	held := make([]string, 0, len(authorities))
	for _, a := range authorities {
		held = append(held, string(a))
	}
	claims := &auth.Claims{TokenType: auth.TokenTypeService, Tenant: "A", Username: "automation", Authorities: held}
	claims.Subject = "automation"
	return isolationsweep.MutationWalk(t, isolationsweep.WalkConfig{
		Schema: gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{}),
		Caller: auth.WithClaims(ctx, claims),
		Probe:  "device-1",
	})
}

// The automation area's token reaches no command-delivery mutation: queuing, cancelling,
// claiming and every other write is refused to a token that only reads devices and the
// tenant. Commands are what the area asks event-processing and command-delivery to do on
// its behalf, never something it writes here itself.
func TestAutomationTokenReachesNoCommandDeliveryWrite(t *testing.T) {
	require.Empty(t, walkCommandDelivery(t, automationAuthorities...))
}

// The negative control: a service token holding every authority reaches writes, so the
// empty list above is the gates answering, not the walk being unable to reach one.
func TestAnAllPowerfulServiceTokenReachesCommandDeliveryWrites(t *testing.T) {
	got := walkCommandDelivery(t, auth.AuthorityAll)
	require.Contains(t, got, "createCommand")
	require.Contains(t, got, "markCommandSent")
}
