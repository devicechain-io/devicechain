// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"math"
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
func (r *ControlAdmissionPolicyResolver) EffectiveMode() (string, error) {
	requested := r.policy.Requested
	effective := requested
	if requested == control.ModeInherit {
		effective = r.policy.InstanceRequested
	}
	mode, err := control.ResolveV112Mode(requested, effective)
	if err != nil {
		return "", err
	}
	return string(mode), nil
}
func (r *ControlAdmissionPolicyResolver) ActivationRevision() string {
	return strconv.FormatInt(r.policy.Revision, 10)
}

func (r *ControlAdmissionPolicyResolver) EffectiveRevision() string {
	revision := r.policy.Revision
	if revision > math.MaxInt64-r.policy.InstanceRevision {
		return strconv.FormatInt(math.MaxInt64, 10)
	}
	return strconv.FormatInt(revision+r.policy.InstanceRevision, 10)
}

func (r *AdminResolver) InstanceControlAdmissionPolicy(ctx context.Context) (*ControlAdmissionPolicyResolver, error) {
	if err := auth.Authorize(ctx, auth.SettingsRead); err != nil {
		return nil, err
	}
	policy, err := r.sso(ctx).InstanceControlAdmissionPolicy(ctx)
	return &ControlAdmissionPolicyResolver{policy: policy}, err
}

func (r *AdminResolver) SetInstanceControlAdmissionPolicy(ctx context.Context, args struct {
	RequestedMode    string
	ExpectedRevision string
	Reason           string
}) (*ControlAdmissionPolicyResolver, error) {
	if err := auth.Authorize(ctx, auth.SettingsWrite); err != nil {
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
	if mode != control.ModeShadow {
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "requestedMode must be SHADOW")
	}
	policy, err := r.sso(ctx).SetInstanceControlAdmissionPolicy(ctx, mode, revision, claims.Username, args.Reason)
	return &ControlAdmissionPolicyResolver{policy: policy}, err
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
	if !ok || auth.IsAgentOrigin(claims) {
		return nil, auth.ErrForbidden
	}
	switch claims.Subject {
	case "command-delivery", "device-management", "update-management":
	default:
		return nil, auth.ErrForbidden
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, core.ErrNoTenant
	}
	policy, err := r.getIdentityManager(ctx).ControlAdmissionPolicy(ctx, tenant)
	return &ControlAdmissionPolicyResolver{policy: policy}, err
}
