// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/sharelink"
)

// registerShareIssuerHandler serves dashboard-management's question about the person behind a
// public dashboard share link (Preview): may they issue one in this tenant, and under which
// grant (identity.Manager.ShareIssuerStanding). It registers on the INTERNAL mux only, and
// answers only a service token minted for dashboard-management that names member:verify.
//
// Served whether or not any tenant uses share links: the answer is yes/no and a digest, and
// dashboard-management asks only for a tenant it has share links enabled for.
func registerShareIssuerHandler() {
	internalAuthMux().Handle(sharelink.MemberVerifyPath, sharelink.Peer(
		sharelink.ServiceValidator(Microservice.Readiness), auth.MemberVerify,
		sharelink.MemberVerifyDocument, "issuer", sharelink.IssuerInput.Valid,
		func(ctx context.Context, in sharelink.IssuerInput) (sharelink.IssuerStanding, error) {
			tenant, ok := core.TenantFromContext(ctx)
			if !ok {
				return sharelink.IssuerStanding{}, core.ErrNoTenant
			}
			return IdentityManager.ShareIssuerStanding(ctx, tenant, in.Principal)
		}))
}
