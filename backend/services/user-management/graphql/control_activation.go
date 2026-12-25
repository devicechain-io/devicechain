// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-user-management/iam"
)

const ContextControlCoordinatorKey = gqlcore.ContextKey("control-activation")

type controlActivationArgs struct {
	Request struct {
		Tenant, ExpectedRevision, ExpectedEffectiveRevision, RequestID, Reason string
		ConfirmRouteClosures                                                   *bool
	}
}

type controlActivationStatus struct{ status *iam.ControlStatus }

func (r *controlActivationStatus) Tenant() string        { return r.status.Tenant }
func (r *controlActivationStatus) RequestID() string     { return r.status.RequestID }
func (r *controlActivationStatus) Phase() string         { return r.status.Phase }
func (r *controlActivationStatus) RequestedMode() string { return string(r.status.Target) }
func (r *controlActivationStatus) EffectiveMode() string { return string(r.status.Effective) }
func (r *controlActivationStatus) Incarnation() *string {
	if r.status.Incarnation == 0 {
		return nil
	}
	id := strconv.FormatUint(uint64(r.status.Incarnation), 10)
	return &id
}
func (r *controlActivationStatus) RevisionProvisional() bool { return r.status.RevisionProvisional }
func (r *controlActivationStatus) Epoch() *string {
	if r.status.Epoch == 0 {
		return nil
	}
	epoch := strconv.FormatInt(r.status.Epoch, 10)
	return &epoch
}
func (r *controlActivationStatus) Revision() string          { return strconv.FormatInt(r.status.Revision, 10) }
func (r *controlActivationStatus) Active() bool              { return r.status.Active }
func (r *controlActivationStatus) Fenced() bool              { return r.status.Fenced }
func (r *controlActivationStatus) DeviceAcknowledged() bool  { return r.status.DeviceAck }
func (r *controlActivationStatus) CommandAcknowledged() bool { return r.status.CommandAck }
func (r *controlActivationStatus) Blockers() []*ControlAdmissionBlockerResolver {
	return (&ControlAdmissionReadinessResolver{blockers: r.status.Blockers}).Blockers()
}

func controlOperator(ctx context.Context, authority auth.Authority) (*auth.Claims, error) {
	if err := auth.Authorize(ctx, authority); err != nil {
		return nil, err
	}
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok || claims.TokenType != auth.TokenTypeIdentity || auth.IsAgentOrigin(claims) {
		return nil, auth.ErrForbidden
	}
	return claims, nil
}

func coordinator(ctx context.Context) (*iam.Coordinator, error) {
	c, _ := ctx.Value(ContextControlCoordinatorKey).(*iam.Coordinator)
	if c == nil {
		return nil, errors.New("control activation coordinator unavailable")
	}
	return c, nil
}

func (*AdminResolver) TenantControlActivation(ctx context.Context, args struct{ Tenant string }) (*controlActivationStatus, error) {
	if _, err := controlOperator(ctx, auth.TenantRead); err != nil {
		return nil, err
	}
	c, err := coordinator(ctx)
	if err != nil {
		return nil, err
	}
	status, err := c.StatusWithRoutes(ctx, args.Tenant)
	if err != nil || status == nil {
		return nil, err
	}
	return &controlActivationStatus{status}, nil
}

func (*AdminResolver) RequestTenantControlEnforcement(ctx context.Context, args controlActivationArgs) (*controlActivationStatus, error) {
	return requestControl(ctx, args, control.ModeEnforce)
}
func (*AdminResolver) ReturnTenantControlToShadow(ctx context.Context, args controlActivationArgs) (*controlActivationStatus, error) {
	return requestControl(ctx, args, control.ModeShadow)
}

func requestControl(ctx context.Context, args controlActivationArgs, target control.Mode) (*controlActivationStatus, error) {
	operator, err := controlOperator(ctx, auth.TenantWrite)
	if err != nil {
		return nil, err
	}
	in := args.Request
	rev, err := strconv.ParseInt(in.ExpectedRevision, 10, 64)
	effective, other := strconv.ParseInt(in.ExpectedEffectiveRevision, 10, 64)
	if err != nil || other != nil || rev < 0 || effective < rev {
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "invalid control policy revisions")
	}
	c, err := coordinator(ctx)
	if err != nil {
		return nil, err
	}
	status, err := c.Request(ctx, iam.ControlRequest{Tenant: in.Tenant, RequestID: in.RequestID, Reason: in.Reason,
		Actor: operator.Username, ExpectedRevision: rev, ExpectedEffectiveRevision: effective, Target: target,
		ConfirmRouteClosures: in.ConfirmRouteClosures != nil && *in.ConfirmRouteClosures})
	if err != nil {
		return nil, err
	}
	return &controlActivationStatus{status}, nil
}

func (*AdminResolver) AbortTenantControlActivation(ctx context.Context, args struct {
	Request struct{ Tenant, RequestID, ExpectedIncarnation, ExpectedEpoch, Reason string }
}) (*controlActivationStatus, error) {
	operator, err := controlOperator(ctx, auth.TenantWrite)
	if err != nil {
		return nil, err
	}
	in := args.Request
	incarnation, err := strconv.ParseUint(in.ExpectedIncarnation, 10, strconv.IntSize)
	if err != nil || incarnation == 0 {
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "invalid control activation incarnation")
	}
	epoch, err := strconv.ParseInt(in.ExpectedEpoch, 10, 64)
	if err != nil || epoch <= 0 {
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "invalid control activation epoch")
	}
	c, err := coordinator(ctx)
	if err != nil {
		return nil, err
	}
	status, err := c.Abort(ctx, iam.ControlAbort{Tenant: in.Tenant, RequestID: in.RequestID, ExpectedEpoch: epoch, ExpectedIncarnation: uint(incarnation), Actor: operator.Username, Reason: in.Reason})
	if err != nil {
		return nil, err
	}
	return &controlActivationStatus{status}, nil
}

type tenantControlClaims struct{ claims *iam.ControlClaims }

func (r *tenantControlClaims) Generation() string { return strconv.FormatInt(r.claims.Generation, 10) }
func (r *tenantControlClaims) Live() string       { return strconv.FormatInt(r.claims.Live, 10) }
func (r *tenantControlClaims) Incarnation() string {
	return strconv.FormatUint(uint64(r.claims.Incarnation), 10)
}
func (r *tenantControlClaims) Confirmed() bool { return r.claims.Confirmed }
func (r *tenantControlClaims) RequestID() *string {
	if r.claims.Epoch == 0 {
		return nil
	}
	return &r.claims.RequestID
}
func (r *tenantControlClaims) Epoch() *string {
	if r.claims.Epoch == 0 {
		return nil
	}
	epoch := strconv.FormatInt(r.claims.Epoch, 10)
	return &epoch
}
func (r *tenantControlClaims) NextAfter() *string {
	if r.claims.Next == 0 {
		return nil
	}
	next := strconv.FormatUint(r.claims.Next, 10)
	return &next
}
func (r *tenantControlClaims) Claims() []*tenantControlClaim {
	out := make([]*tenantControlClaim, 0, len(r.claims.Claims))
	for _, c := range r.claims.Claims {
		out = append(out, &tenantControlClaim{c})
	}
	return out
}

type tenantControlClaim struct{ claim cj.LiveClaim }

func (r *tenantControlClaim) Token() string     { return r.claim.Token }
func (r *tenantControlClaim) Holder() string    { return r.claim.Holder }
func (r *tenantControlClaim) ScopeKind() string { return r.claim.ScopeKind }
func (r *tenantControlClaim) Scope() string     { return r.claim.Scope }
func (r *tenantControlClaim) Reason() string    { return r.claim.Reason }
func (r *tenantControlClaim) ExpiresAt() string { return r.claim.ExpiresAt.Format(time.RFC3339Nano) }

func (*AdminResolver) TenantControlClaims(ctx context.Context, args struct {
	Tenant string
	After  *string
}) (*tenantControlClaims, error) {
	if _, err := controlOperator(ctx, auth.TenantRead); err != nil {
		return nil, err
	}
	var after uint64
	if args.After != nil {
		var err error
		if after, err = strconv.ParseUint(*args.After, 10, 63); err != nil {
			return nil, integrity.NewRefusal(integrity.ClassInvalid, "invalid control claims cursor")
		}
	}
	c, err := coordinator(ctx)
	if err != nil {
		return nil, err
	}
	claims, err := c.Claims(ctx, args.Tenant, after)
	if err != nil {
		return nil, err
	}
	return &tenantControlClaims{claims}, nil
}

func (*AdminResolver) ConfirmTenantControlClaims(ctx context.Context, args struct {
	Request struct {
		Tenant, RequestID, ExpectedIncarnation, ExpectedEpoch, ClaimGeneration, Reason, Incident string
	}
}) (*controlActivationStatus, error) {
	operator, err := controlOperator(ctx, auth.TenantWrite)
	if err != nil {
		return nil, err
	}
	in := args.Request
	incarnation, err := strconv.ParseUint(in.ExpectedIncarnation, 10, strconv.IntSize)
	epoch, other := strconv.ParseInt(in.ExpectedEpoch, 10, 64)
	generation, last := strconv.ParseInt(in.ClaimGeneration, 10, 64)
	if err != nil || other != nil || last != nil || incarnation == 0 || epoch <= 0 || generation < 0 {
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "invalid control return identity or claim generation")
	}
	c, err := coordinator(ctx)
	if err != nil {
		return nil, err
	}
	status, err := c.ConfirmClaims(ctx, iam.ControlConfirmation{Tenant: in.Tenant, RequestID: in.RequestID, ExpectedIncarnation: uint(incarnation),
		ExpectedEpoch: epoch, ClaimGeneration: generation, Actor: operator.Username, Reason: in.Reason, Incident: in.Incident})
	if err != nil {
		return nil, err
	}
	return &controlActivationStatus{status}, nil
}
