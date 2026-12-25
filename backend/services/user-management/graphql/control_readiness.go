// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/internal/claimreadiness"
)

const ContextClaimsReadinessKey = gqlcore.ContextKey("claims-readiness")

type ControlAdmissionReadinessResolver struct {
	tenant, mode string
	active       bool
	blockers     []controljournal.ReadinessBlocker
}

func (r *ControlAdmissionReadinessResolver) Tenant() string        { return r.tenant }
func (r *ControlAdmissionReadinessResolver) EffectiveMode() string { return r.mode }
func (r *ControlAdmissionReadinessResolver) Ready() bool           { return r.Prepared() }
func (r *ControlAdmissionReadinessResolver) Prepared() bool {
	return r.blockers != nil && len(r.blockers) == 0
}

func (r *ControlAdmissionReadinessResolver) Active() bool { return r.active }

func (r *ControlAdmissionReadinessResolver) Blockers() []*ControlAdmissionBlockerResolver {
	result := make([]*ControlAdmissionBlockerResolver, 0, len(r.blockers))
	for _, blocker := range r.blockers {
		result = append(result, &ControlAdmissionBlockerResolver{blocker})
	}
	return result
}

type controlClosedRoute struct{ route iam.ClosedRoute }

func (r *controlClosedRoute) Area() string  { return r.route.Area }
func (r *controlClosedRoute) Route() string { return r.route.Route }
func (r *controlClosedRoute) State() string { return r.route.State }
func (r *controlClosedRoute) Cost() string  { return r.route.Cost }
func (r *controlClosedRoute) Since() *string {
	if r.route.Since.IsZero() {
		return nil
	}
	since := r.route.Since.Format(time.RFC3339)
	return &since
}

// ClosedRoutes is asked of the owners only when a caller selects it.
func (r *ControlAdmissionReadinessResolver) ClosedRoutes(ctx context.Context) ([]*controlClosedRoute, error) {
	out := []*controlClosedRoute{}
	c, _ := ctx.Value(ContextControlCoordinatorKey).(*iam.Coordinator)
	if c == nil {
		return out, nil
	}
	routes, err := c.ClosedRoutes(ctx, r.tenant)
	if err != nil {
		return nil, err
	}
	for _, route := range routes {
		out = append(out, &controlClosedRoute{route})
	}
	return out, nil
}

type ControlAdmissionBlockerResolver struct {
	blocker controljournal.ReadinessBlocker
}

func (r *ControlAdmissionBlockerResolver) Area() string    { return r.blocker.Area }
func (r *ControlAdmissionBlockerResolver) Code() string    { return r.blocker.Code }
func (r *ControlAdmissionBlockerResolver) Subject() string { return r.blocker.Subject }

func (r *AdminResolver) TenantControlAdmissionReadiness(ctx context.Context, args struct{ Tenant string }) (*ControlAdmissionReadinessResolver, error) {
	if _, err := controlOperator(ctx, auth.TenantRead); err != nil {
		return nil, err
	}
	policy, err := r.TenantControlAdmissionPolicy(ctx, args)
	if err != nil {
		return nil, err
	}
	active := false
	if policy.policy.Requested == control.ModeEnforce {
		status, err := r.TenantControlActivation(ctx, args)
		if err != nil {
			return nil, err
		}
		if status != nil && status.Phase() == "RECOVERY_REQUIRED" {
			return &ControlAdmissionReadinessResolver{tenant: args.Tenant, mode: status.EffectiveMode(), blockers: status.status.Blockers}, nil
		}
		active = status != nil && status.Active() && status.Revision() == policy.EffectiveRevision()
	}
	mode, err := policy.EffectiveMode()
	if active {
		mode, err = string(control.ModeEnforce), nil
	}
	if err != nil {
		return nil, err
	}
	check, _ := ctx.Value(ContextClaimsReadinessKey).(claimreadiness.Check)
	var blockers []controljournal.ReadinessBlocker
	if check != nil {
		blockers = check(ctx, args.Tenant, policy.EffectiveRevision())
	}
	if blockers == nil {
		blockers = controljournal.AssessReadiness(args.Tenant, policy.EffectiveRevision(), nil,
			[]controljournal.ReadinessBlocker{{Area: "user-management", Code: "READINESS_EVIDENCE_UNAVAILABLE"}})
		blockers = append(blockers, (claimreadiness.Census{}).RouteBlockers(args.Tenant)...)
	}
	return &ControlAdmissionReadinessResolver{tenant: args.Tenant, mode: mode, blockers: blockers, active: active}, nil
}
