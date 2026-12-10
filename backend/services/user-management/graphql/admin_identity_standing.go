// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-user-management/identity"
)

// IdentitySessionInput is one sign-in identitySessionStanding is asked about.
type IdentitySessionInput struct {
	Principal string
	Sid       string
}

type IdentitySessionStandingResolver struct {
	standing identity.IdentitySessionStanding
}

func (r *IdentitySessionStandingResolver) Principal() string { return r.standing.Principal }
func (r *IdentitySessionStandingResolver) Sid() string       { return r.standing.Sid }
func (r *IdentitySessionStandingResolver) Qualifies() bool   { return r.standing.Qualifies }

// Incarnation is null unless the sign-in qualifies.
func (r *IdentitySessionStandingResolver) Incarnation() *string {
	if !r.standing.Qualifies || r.standing.Incarnation == "" {
		return nil
	}
	v := r.standing.Incarnation
	return &v
}

// IdentitySessionStanding answers only the fleet manager's own service token. The admin
// handler already admits that token for this one document alone (gqlcore.WithServiceDocument);
// the gate here holds on its own, so a person's identity token, a superuser's included, and
// any other service's token are refused even if the handler's admission changed. An empty or
// malformed sid is answered as not qualifying, not refused as invalid input, so one sid-less
// pair cannot fail the answer for the others.
func (r *AdminResolver) IdentitySessionStanding(ctx context.Context, args struct {
	Sessions []IdentitySessionInput
}) ([]*IdentitySessionStandingResolver, error) {
	if err := identityStandingCaller(ctx); err != nil {
		return nil, err
	}
	if len(args.Sessions) < 1 || len(args.Sessions) > 10 {
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "sessions must contain 1 to 10 entries")
	}
	sessions := make([]identity.IdentitySession, len(args.Sessions))
	for i, s := range args.Sessions {
		if s.Principal == "" {
			return nil, integrity.NewRefusal(integrity.ClassInvalid, "principals must be non-empty")
		}
		sessions[i] = identity.IdentitySession{Principal: s.Principal, Sid: s.Sid}
	}
	standing, err := r.sso(ctx).IdentitySessionStanding(ctx, sessions)
	if err != nil {
		return nil, err
	}
	out := make([]*IdentitySessionStandingResolver, 0, len(standing))
	for _, entry := range standing {
		out = append(out, &IdentitySessionStandingResolver{standing: entry})
	}
	return out, nil
}

// identityStandingCaller admits only the fleet manager's own service token carrying the
// standing authority, never an agent-origin one.
func identityStandingCaller(ctx context.Context) error {
	if err := auth.AuthorizeService(ctx, auth.IdentitySessionStanding); err != nil {
		return auth.ErrForbidden
	}
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok || claims.Subject != auth.FleetManagerCaller || auth.IsAgentOrigin(claims) {
		return auth.ErrForbidden
	}
	return nil
}

// NewAdminHandler builds the /admin/graphql handler. The fleet manager's service token is
// admitted here for its one document and nothing else; every other admin operation still takes
// an identity token only. main.go mounts exactly this, so the tests that drive it drive what is
// served.
func NewAdminHandler(providers map[gqlcore.ContextKey]interface{}, gate *core.ReadinessGate) *gqlcore.HttpHandler {
	return gqlcore.NewAdminHttpHandler(gqlcore.MustParseSchema(AdminSchemaContent, &AdminResolver{}), providers, gate,
		gqlcore.WithServiceDocument(auth.FleetManagerCaller, auth.IdentitySessionStandingDocument))
}
