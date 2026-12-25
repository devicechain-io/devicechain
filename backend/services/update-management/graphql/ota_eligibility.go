// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"slices"
	"strconv"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-update-management/model"
)

type otaEligibilityResolver struct {
	identity model.OTAArtifactIdentity
	profiles []string
}

func (r *otaEligibilityResolver) ArtifactID() string {
	return strconv.FormatUint(uint64(r.identity.ArtifactID), 10)
}
func (r *otaEligibilityResolver) ArtifactToken() string        { return r.identity.ArtifactToken }
func (r *otaEligibilityResolver) Digest() string               { return r.identity.Digest }
func (r *otaEligibilityResolver) Component() string            { return r.identity.Component }
func (r *otaEligibilityResolver) MinimumTrust() string         { return r.identity.MinimumTrust }
func (r *otaEligibilityResolver) SignerToken() string          { return r.identity.SignerToken }
func (r *otaEligibilityResolver) CompatibleProfiles() []string { return r.profiles }

func (r *SchemaResolver) otaFleetAPI(ctx context.Context, grant auth.Authority) (*model.Api, error) {
	if err := auth.AuthorizeService(ctx, grant); err != nil {
		return nil, err
	}
	claims, _ := auth.ClaimsFromContext(ctx)
	tenant, _ := core.TenantFromContext(ctx)
	if claims.Subject != auth.FleetOTACaller || auth.IsAgentOrigin(claims) ||
		tenant == "" || claims.Tenant != "" || core.IsSystemContext(ctx) ||
		!slices.Contains(claims.Authorities, string(grant)) {
		return nil, auth.ErrForbidden
	}
	return r.GetApi(ctx)
}

func (r *SchemaResolver) OTAAssignmentEligibility(ctx context.Context, args struct{ ArtifactToken string }) (*otaEligibilityResolver, error) {
	api, err := r.otaFleetAPI(ctx, auth.OTAEligibilityRead)
	if err != nil {
		return nil, err
	}
	if err := api.RefuseDeletedTenant(ctx); err != nil {
		return nil, err
	}
	identity, profiles, err := api.OTAAssignmentEligibility(ctx, args.ArtifactToken)
	if err != nil {
		return nil, err
	}
	return &otaEligibilityResolver{identity, profiles}, nil
}
