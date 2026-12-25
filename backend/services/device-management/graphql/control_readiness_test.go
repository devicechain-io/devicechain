// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

func TestControlAdmissionReadinessProbeRequiresUserManagement(t *testing.T) {
	t.Setenv("DC_POD_UID", "writer-pod")
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	const query = `{ controlAdmissionReadinessEvidence(probeOnly: true) { tenant writerUID writerProtocol canEnforce transports } }`
	probe := func(binding *auth.ReadinessBinding) *gql.Response {
		claims := &auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeService, Readiness: binding}
		claims.Subject = auth.ReadinessCaller
		ctx := auth.WithClaims(core.WithTenant(t.Context(), claims.Tenant), claims)
		return schema.Exec(ctx, query, "", nil)
	}

	refused := probe(nil)
	require.Len(t, refused.Errors, 1)
	require.ErrorIs(t, refused.Errors[0].ResolverError, auth.ErrForbidden)
	require.NotContains(t, string(refused.Data), "writer-pod")

	allowed := probe(&auth.ReadinessBinding{Tenant: "acme", Area: controljournal.DeviceManagement, WriterUID: "writer-pod"})
	require.Empty(t, allowed.Errors)
	require.JSONEq(t, fmt.Sprintf(`{"controlAdmissionReadinessEvidence":{"tenant":"acme","writerUID":"writer-pod",
		"writerProtocol":3,"canEnforce":%t,"transports":[]}}`, control.Enforced), string(allowed.Data))
}
