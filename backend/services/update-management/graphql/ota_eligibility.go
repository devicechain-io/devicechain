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

// This peer can inspect eligibility only. It has no assignment or receipt mutation.
func (r *SchemaResolver) OTAAssignmentEligibility(ctx context.Context, args struct{ ArtifactToken string }) (*otaEligibilityResolver, error) {
	if err := auth.AuthorizeService(ctx, auth.OTAEligibilityRead); err != nil {
		return nil, err
	}
	claims, _ := auth.ClaimsFromContext(ctx)
	tenant, _ := core.TenantFromContext(ctx)
	// Keep this closed to real service tokens (no signed tenant) until the mint
	// binds device-management to its own credential. Only then use the header
	// tenant alone. A wildcard never substitutes for the explicit grant.
	if claims.Subject != "device-management" || auth.IsAgentOrigin(claims) || tenant == "" || claims.Tenant != tenant ||
		!slices.Contains(claims.Authorities, string(auth.OTAEligibilityRead)) {
		return nil, auth.ErrForbidden
	}
	api, err := r.GetApi(ctx)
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
