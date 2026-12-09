// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"net/http"
	"os"

	"github.com/devicechain-io/dc-device-management/evidenceexport"
	"github.com/devicechain-io/dc-device-management/evidencekeys"
	"github.com/devicechain-io/dc-device-management/graphql"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/rs/zerolog/log"
)

// adminGraphQLPath is device-management's admin plane. The public front ends reach it at
// /api/device-management/admin/graphql, as they reach every area's.
const adminGraphQLPath = "/admin/graphql"

// evidenceDeps is what the evidence surfaces are built from. Any of store, spool, tenantActive
// and standing may be nil: the surfaces are still registered, and refuse what they cannot do.
type evidenceDeps struct {
	store        secrets.SecretStore
	source       evidenceexport.Source
	spool        *evidenceexport.Spool
	tenantActive func(context.Context, string) bool
	standing     func() model.PrincipalSessionStandingChecker
	gate         *core.ReadinessGate
}

// registerEvidence mounts the two evidence surfaces and returns the tenant-plane service for
// the GraphQL resolver. The tenant download (DownloadPath) authenticates exactly as the data
// plane's /graphql does; the operator's trust and issuer (/admin/graphql) take identity
// tokens only. Production and the served tests both register through here.
func registerEvidence(mux interface{ Handle(string, http.Handler) }, d evidenceDeps) *evidenceexport.Service {
	var (
		signer evidenceexport.Signer
		keys   evidenceexport.Keys
	)
	if d.store != nil {
		keyring := evidencekeys.New(d.store)
		signer, keys = keyring, keyring
	}
	svc := evidenceexport.New(evidenceexport.Options{
		Source: d.source, Signer: signer, Spool: d.spool,
		TenantActive: d.tenantActive, Standing: d.standing,
	})
	mux.Handle(evidenceexport.DownloadPath, svc.Handler(evidenceBearer(d.gate)))
	admin := gqlcore.MustParseSchema(graphql.AdminSchemaContent, &graphql.AdminResolver{Evidence: evidenceexport.NewOperator(keys)})
	mux.Handle(adminGraphQLPath, gqlcore.NewAdminHttpHandler(admin, nil, d.gate))
	return svc
}

// evidenceBearer is the data plane's bearer check: a verified tenant access token under the
// plane's audience policy, read from the readiness gate per request.
func evidenceBearer(gate *core.ReadinessGate) auth.BearerAuth {
	return auth.BearerAuth{
		Plane: auth.PlaneGraphQL,
		Verify: auth.AccessVerifier(func() *auth.Validator {
			if gate == nil {
				return nil
			}
			return gate.Validator()
		}),
		Policy: func() *auth.PlanePolicy {
			if gate == nil {
				return nil
			}
			return gate.AudiencePolicy()
		},
	}
}

// wireEvidence builds the production dependencies and registers the surfaces. A missing one
// is logged and leaves exports refused; it never stops device-management from starting.
func wireEvidence(ctx context.Context, api *model.Api, peers *svcclient.Peers, gates *governance.SafetyGates) *evidenceexport.Service {
	d := evidenceDeps{source: api, gate: Microservice.Readiness}
	store, err := secrets.NewFromConfig(ctx, Microservice.InstanceConfiguration.Infrastructure.Secrets, RdbManager.Database)
	if err != nil {
		log.Error().Err(err).Msg("Bulk-change evidence keys are unavailable: the secret store could not be opened. Evidence downloads and the operator's trust and issuer calls will be refused.")
	} else {
		d.store = store
	}
	d.spool, err = evidenceexport.SpoolFromEnv(os.Getenv)
	if err != nil {
		log.Error().Err(err).Msg("Bulk-change evidence downloads will be refused: no usable staging spool.")
	}
	_, strict := governance.NewTenantLifecycleGatesFor(peers, gates)
	database := RdbManager.Database
	d.tenantActive = func(ctx context.Context, tenant string) bool {
		return strict != nil && !strict(tenant) && rdb.CheckTenantFence(ctx, database, tenant) == nil
	}
	// The evidence surfaces ask about the sign-in the caller's token descends from. The one
	// user-management client answers both standing questions; a checker that does not answer
	// the sign-in-bound one leaves downloads refused as unavailable, never email-bound.
	d.standing = func() model.PrincipalSessionStandingChecker {
		standing, _ := api.PrincipalStanding.(model.PrincipalSessionStandingChecker)
		return standing
	}
	return registerEvidence(Microservice.Mux(), d)
}
