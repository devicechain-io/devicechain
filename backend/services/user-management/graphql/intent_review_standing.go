// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-user-management/identity"
)

// IntentReviewStanding answers the automation service's read-only review check. The caller
// supplies the tenant through the authenticated service header. The authorities are fixed.
func (r *SchemaResolver) IntentReviewStanding(ctx context.Context, args struct {
	Sessions []PrincipalSessionInput
}) ([]*PrincipalSessionStandingResolver, error) {
	tenant, err := standingCaller(ctx, "automation")
	if err != nil {
		return nil, err
	}
	if len(args.Sessions) < 1 || len(args.Sessions) > approval.MaxRequired {
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "one or two reviewer sign-ins are required")
	}
	sessions := make([]identity.PrincipalSession, len(args.Sessions))
	for i, s := range args.Sessions {
		sessions[i] = identity.PrincipalSession{Principal: s.Principal, Sid: s.Sid}
	}
	standing, err := r.getIdentityManager(ctx).PrincipalSessionStanding(ctx, tenant, sessions,
		[]auth.Authority{auth.IntentRead, auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate})
	if err != nil {
		return nil, err
	}
	out := make([]*PrincipalSessionStandingResolver, 0, len(standing))
	for _, entry := range standing {
		out = append(out, &PrincipalSessionStandingResolver{standing: entry})
	}
	return out, nil
}
