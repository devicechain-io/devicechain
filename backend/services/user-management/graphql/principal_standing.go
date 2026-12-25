// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-user-management/identity"
)

type PrincipalStandingResolver struct{ standing identity.PrincipalStanding }

func (r *PrincipalStandingResolver) Principal() string { return r.standing.Principal }
func (r *PrincipalStandingResolver) Qualifies() bool   { return r.standing.Qualifies }

// PrincipalStanding answers only device-management's own service token.
func (r *SchemaResolver) PrincipalStanding(ctx context.Context, args struct {
	Principals  []string
	Authorities []string
}) ([]*PrincipalStandingResolver, error) {
	tenant, err := standingCaller(ctx, "device-management")
	if err != nil {
		return nil, err
	}
	if len(args.Principals) < 1 || len(args.Principals) > 10 || len(args.Authorities) < 1 || len(args.Authorities) > 8 {
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "principals must contain 1 to 10 entries and authorities 1 to 8 entries")
	}
	for _, principal := range args.Principals {
		if principal == "" {
			return nil, integrity.NewRefusal(integrity.ClassInvalid, "principals must be non-empty")
		}
	}
	authorities, err := standingAuthorities(args.Authorities)
	if err != nil {
		return nil, err
	}
	standing, err := r.getIdentityManager(ctx).PrincipalStanding(ctx, tenant, args.Principals, authorities)
	if err != nil {
		return nil, err
	}
	out := make([]*PrincipalStandingResolver, 0, len(standing))
	for _, entry := range standing {
		out = append(out, &PrincipalStandingResolver{standing: entry})
	}
	return out, nil
}

// standingCaller admits only the named service's own token, never an agent-origin
// one, and returns the tenant it asks in.
func standingCaller(ctx context.Context, subject string) (string, error) {
	if err := auth.AuthorizeService(ctx, auth.TenantRead); err != nil {
		return "", auth.ErrForbidden
	}
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok || claims.Subject != subject || auth.IsAgentOrigin(claims) {
		return "", auth.ErrForbidden
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return "", core.ErrNoTenant
	}
	return tenant, nil
}

func standingAuthorities(in []string) ([]auth.Authority, error) {
	authorities := make([]auth.Authority, len(in))
	for i, authority := range in {
		if authority == "" {
			return nil, integrity.NewRefusal(integrity.ClassInvalid, "authorities must be non-empty")
		}
		authorities[i] = auth.Authority(authority)
	}
	return authorities, nil
}

// PrincipalSessionInput is one sign-in principalSessionStanding is asked about.
type PrincipalSessionInput struct {
	Principal string
	Sid       string
}

type PrincipalSessionStandingResolver struct {
	standing identity.PrincipalSessionStanding
}

func (r *PrincipalSessionStandingResolver) Principal() string { return r.standing.Principal }
func (r *PrincipalSessionStandingResolver) Sid() string       { return r.standing.Sid }
func (r *PrincipalSessionStandingResolver) Qualifies() bool   { return r.standing.Qualifies }

// Incarnation is null unless the sign-in qualifies.
func (r *PrincipalSessionStandingResolver) Incarnation() *string {
	if !r.standing.Qualifies || r.standing.Incarnation == "" {
		return nil
	}
	v := r.standing.Incarnation
	return &v
}

// PrincipalSessionStanding is PrincipalStanding bound to a sign-in, behind the same gate. An
// empty or malformed sid is not refused as invalid input: it is answered as not qualifying, so
// a caller can pass a token's sid claim straight through and one sid-less token cannot fail the
// answer for the others.
func (r *SchemaResolver) PrincipalSessionStanding(ctx context.Context, args struct {
	Sessions    []PrincipalSessionInput
	Authorities []string
}) ([]*PrincipalSessionStandingResolver, error) {
	tenant, err := standingCaller(ctx, "device-management")
	if err != nil {
		return nil, err
	}
	if len(args.Sessions) < 1 || len(args.Sessions) > 10 || len(args.Authorities) < 1 || len(args.Authorities) > 8 {
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "sessions must contain 1 to 10 entries and authorities 1 to 8 entries")
	}
	sessions := make([]identity.PrincipalSession, len(args.Sessions))
	for i, s := range args.Sessions {
		if s.Principal == "" {
			return nil, integrity.NewRefusal(integrity.ClassInvalid, "principals must be non-empty")
		}
		sessions[i] = identity.PrincipalSession{Principal: s.Principal, Sid: s.Sid}
	}
	authorities, err := standingAuthorities(args.Authorities)
	if err != nil {
		return nil, err
	}
	standing, err := r.getIdentityManager(ctx).PrincipalSessionStanding(ctx, tenant, sessions, authorities)
	if err != nil {
		return nil, err
	}
	out := make([]*PrincipalSessionStandingResolver, 0, len(standing))
	for _, entry := range standing {
		out = append(out, &PrincipalSessionStandingResolver{standing: entry})
	}
	return out, nil
}

// PrincipalIncarnationInput is one identity incarnation principalIncarnationStanding is asked about.
type PrincipalIncarnationInput struct {
	Principal   string
	Incarnation string
}

type PrincipalIncarnationStandingResolver struct {
	standing identity.PrincipalIncarnationStanding
}

func (r *PrincipalIncarnationStandingResolver) Principal() string   { return r.standing.Principal }
func (r *PrincipalIncarnationStandingResolver) Incarnation() string { return r.standing.Incarnation }
func (r *PrincipalIncarnationStandingResolver) Qualifies() bool     { return r.standing.Qualifies }

// PrincipalIncarnationStanding is PrincipalStanding bound to an identity incarnation recorded
// earlier, behind the same gate. An empty incarnation is answered as not qualifying rather than
// refused as invalid input, as an empty sid is by PrincipalSessionStanding.
func (r *SchemaResolver) PrincipalIncarnationStanding(ctx context.Context, args struct {
	Incarnations []PrincipalIncarnationInput
	Authorities  []string
}) ([]*PrincipalIncarnationStandingResolver, error) {
	tenant, err := standingCaller(ctx, "device-management")
	if err != nil {
		return nil, err
	}
	if len(args.Incarnations) < 1 || len(args.Incarnations) > 10 || len(args.Authorities) < 1 || len(args.Authorities) > 8 {
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "incarnations must contain 1 to 10 entries and authorities 1 to 8 entries")
	}
	pairs := make([]identity.PrincipalIncarnation, len(args.Incarnations))
	for i, p := range args.Incarnations {
		if p.Principal == "" {
			return nil, integrity.NewRefusal(integrity.ClassInvalid, "principals must be non-empty")
		}
		pairs[i] = identity.PrincipalIncarnation{Principal: p.Principal, Incarnation: p.Incarnation}
	}
	authorities, err := standingAuthorities(args.Authorities)
	if err != nil {
		return nil, err
	}
	standing, err := r.getIdentityManager(ctx).PrincipalIncarnationStanding(ctx, tenant, pairs, authorities)
	if err != nil {
		return nil, err
	}
	out := make([]*PrincipalIncarnationStandingResolver, 0, len(standing))
	for _, entry := range standing {
		out = append(out, &PrincipalIncarnationStandingResolver{standing: entry})
	}
	return out, nil
}

// ControlHoldAccess is restricted to the same DM service identity as standing.
func (r *SchemaResolver) ControlHoldAccess(ctx context.Context, args struct {
	Principal string
	Anchors   []string
}) (bool, error) {
	tenant, err := standingCaller(ctx, "device-management")
	if err != nil {
		return false, err
	}
	if args.Principal == "" {
		return false, integrity.NewRefusal(integrity.ClassInvalid, "a holder is required")
	}
	return r.getIdentityManager(ctx).ControlHoldAccess(ctx, tenant, args.Principal, args.Anchors)
}
