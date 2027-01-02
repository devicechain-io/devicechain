// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
)

// SBOMOperation selects the additional authority required beyond artifact:read.
type SBOMOperation string

const (
	SBOMRead     SBOMOperation = "read"
	SBOMAttach   SBOMOperation = "attach"
	SBOMImport   SBOMOperation = "import"
	SBOMDecision SBOMOperation = "decision"
	SBOMDevices  SBOMOperation = "devices"
)

// AuthorizeSBOM gates HTTP handlers before reading a body, resolvers and workers
// before doing work. Use the original verified claims and the tenant of the work.
func (api *Api) AuthorizeSBOM(ctx context.Context, op SBOMOperation) error {
	if err := auth.Authorize(ctx, auth.ArtifactRead); err != nil {
		return err
	}
	claims, _ := auth.ClaimsFromContext(ctx)
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant != claims.Tenant || !api.SBOMPreview.Enabled || !api.SBOMPreview.Tenants[tenant] {
		return auth.ErrForbidden
	}
	switch op {
	case SBOMRead:
		return nil
	case SBOMAttach:
		return auth.Authorize(ctx, auth.ArtifactWrite)
	case SBOMImport, SBOMDecision:
		return auth.Authorize(ctx, auth.ArtifactTrust)
	case SBOMDevices:
		return auth.Authorize(ctx, auth.DeviceRead)
	default:
		return auth.ErrForbidden
	}
}
