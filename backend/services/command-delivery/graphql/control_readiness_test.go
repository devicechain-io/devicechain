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

func TestControlAdmissionReadinessProbeIsBoundToCommandDelivery(t *testing.T) {
	t.Setenv("DC_POD_UID", "cd-writer")
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	const query = `{ controlAdmissionReadinessEvidence(probeOnly: true) { tenant writerUID writerProtocol canEnforce transports } }`
	probe := func(area string) *gql.Response {
		claims := &auth.Claims{TokenType: auth.TokenTypeService,
			Readiness: &auth.ReadinessBinding{Tenant: "acme", Area: area, WriterUID: "cd-writer"}}
		claims.Subject = auth.ReadinessCaller
		ctx := auth.WithClaims(core.WithTenant(t.Context(), "acme"), claims)
		return schema.Exec(ctx, query, "", nil)
	}
	refused := probe(controljournal.DeviceManagement)
	require.Len(t, refused.Errors, 1)
	require.ErrorIs(t, refused.Errors[0].ResolverError, auth.ErrForbidden)
	allowed := probe(controljournal.CommandDelivery)
	require.Empty(t, allowed.Errors)
	// A build that enforces says so, and names the transport it can fence.
	transports := "[]"
	if control.Enforced {
		transports = `["mqtt"]`
	}
	require.JSONEq(t, fmt.Sprintf(`{"controlAdmissionReadinessEvidence":{"tenant":"acme","writerUID":"cd-writer",
		"writerProtocol":3,"canEnforce":%t,"transports":%s}}`, control.Enforced, transports), string(allowed.Data))
}
