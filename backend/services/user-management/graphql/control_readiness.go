// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-microservice/controljournal"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-user-management/internal/claimreadiness"
)

const ContextClaimsReadinessKey = gqlcore.ContextKey("claims-readiness")

type ControlAdmissionReadinessResolver struct {
	tenant, mode string
	blockers     []controljournal.ReadinessBlocker
}

func (r *ControlAdmissionReadinessResolver) Tenant() string        { return r.tenant }
func (r *ControlAdmissionReadinessResolver) EffectiveMode() string { return r.mode }
func (r *ControlAdmissionReadinessResolver) Ready() bool           { return r.Prepared() }
func (r *ControlAdmissionReadinessResolver) Prepared() bool {
	return r.blockers != nil && len(r.blockers) == 0
}

// No verified activation is served in this build. Even a clean census is
// advisory and cannot establish a committed, acknowledged epoch.
func (r *ControlAdmissionReadinessResolver) Active() bool { return false }

func (r *ControlAdmissionReadinessResolver) Blockers() []*ControlAdmissionBlockerResolver {
	result := make([]*ControlAdmissionBlockerResolver, 0, len(r.blockers))
	for _, blocker := range r.blockers {
		result = append(result, &ControlAdmissionBlockerResolver{blocker})
	}
	return result
}

type ControlAdmissionBlockerResolver struct {
	blocker controljournal.ReadinessBlocker
}

func (r *ControlAdmissionBlockerResolver) Area() string    { return r.blocker.Area }
func (r *ControlAdmissionBlockerResolver) Code() string    { return r.blocker.Code }
func (r *ControlAdmissionBlockerResolver) Subject() string { return r.blocker.Subject }

func (r *AdminResolver) TenantControlAdmissionReadiness(ctx context.Context, args struct{ Tenant string }) (*ControlAdmissionReadinessResolver, error) {
	policy, err := r.TenantControlAdmissionPolicy(ctx, args)
	if err != nil {
		return nil, err
	}
	mode, err := policy.EffectiveMode()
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
	}
	return &ControlAdmissionReadinessResolver{tenant: args.Tenant, mode: mode, blockers: blockers}, nil
}
