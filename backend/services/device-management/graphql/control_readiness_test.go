// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

func TestControlAdmissionReadinessProbeRequiresUserManagement(t *testing.T) {
	t.Setenv("DC_POD_UID", "writer-pod")
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	const query = `{ controlAdmissionReadinessEvidence(probeOnly: true) { tenant writerUID } }`
	probe := func(subject string) *gql.Response {
		claims := &auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeService, Authorities: []string{string(auth.TenantRead)}}
		claims.Subject = subject
		ctx := auth.WithClaims(core.WithTenant(t.Context(), claims.Tenant), claims)
		return schema.Exec(ctx, query, "", nil)
	}

	refused := probe("command-delivery")
	require.Len(t, refused.Errors, 1)
	require.ErrorIs(t, refused.Errors[0].ResolverError, auth.ErrForbidden)
	require.NotContains(t, string(refused.Data), "writer-pod")

	allowed := probe("user-management")
	require.Empty(t, allowed.Errors)
	require.JSONEq(t, `{"controlAdmissionReadinessEvidence":{"tenant":"acme","writerUID":"writer-pod"}}`, string(allowed.Data))
}
