// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strconv"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-user-management/iam"
)

type ControlAdmissionPolicyResolver struct {
	policy iam.ControlAdmissionPolicyRevision
}

func (r *ControlAdmissionPolicyResolver) Tenant() string { return r.policy.TenantId }
func (r *ControlAdmissionPolicyResolver) RequestedMode() string {
	return string(r.policy.Requested)
}
func (r *ControlAdmissionPolicyResolver) EffectiveMode() string { return string(control.ModeShadow) }
func (r *ControlAdmissionPolicyResolver) ActivationRevision() string {
	return strconv.FormatInt(r.policy.Revision, 10)
}

func (r *AdminResolver) TenantControlAdmissionPolicy(ctx context.Context, args struct{ Tenant string }) (*ControlAdmissionPolicyResolver, error) {
	if err := auth.Authorize(ctx, auth.TenantRead); err != nil {
		return nil, err
	}
	policy, err := r.sso(ctx).ControlAdmissionPolicy(ctx, args.Tenant)
	return &ControlAdmissionPolicyResolver{policy: policy}, err
}

func (r *AdminResolver) SetTenantControlAdmissionPolicy(ctx context.Context, args struct {
	Tenant           string
	RequestedMode    string
	ExpectedRevision string
	Reason           string
}) (*ControlAdmissionPolicyResolver, error) {
	if err := auth.Authorize(ctx, auth.TenantWrite); err != nil {
		return nil, err
	}
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok {
		return nil, auth.ErrUnauthenticated
	}
	revision, err := strconv.ParseInt(args.ExpectedRevision, 10, 64)
	if err != nil || revision < 0 {
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "expectedRevision must be a non-negative decimal")
	}
	mode := control.Mode(args.RequestedMode)
	if mode != control.ModeShadow && mode != control.ModeInherit {
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "requestedMode must be INHERIT or SHADOW")
	}
	policy, err := r.sso(ctx).SetControlAdmissionPolicy(ctx, args.Tenant, mode, revision, claims.Username, args.Reason)
	return &ControlAdmissionPolicyResolver{policy: policy}, err
}

func (r *SchemaResolver) TenantControlAdmissionPolicy(ctx context.Context) (*ControlAdmissionPolicyResolver, error) {
	if err := auth.AuthorizeService(ctx, auth.TenantRead); err != nil {
		return nil, auth.ErrForbidden
	}
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok || auth.IsAgentOrigin(claims) || (claims.Subject != "command-delivery" && claims.Subject != "device-management") {
		return nil, auth.ErrForbidden
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, core.ErrNoTenant
	}
	policy, err := r.getIdentityManager(ctx).ControlAdmissionPolicy(ctx, tenant)
	return &ControlAdmissionPolicyResolver{policy: policy}, err
}
