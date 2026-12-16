// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/ledger"
)

type BulkChangeSnapshotCapabilitiesResolver struct {
	capabilities ledger.SnapshotPlanCapabilities
}

func (r *BulkChangeSnapshotCapabilitiesResolver) ContractVersion() int32 {
	return r.capabilities.ContractVersion
}

func (r *BulkChangeSnapshotCapabilitiesResolver) DriverProtocol() int32 {
	return int32(r.capabilities.DriverProtocol)
}

func (r *BulkChangeSnapshotCapabilitiesResolver) SupportedKinds() []string {
	return r.capabilities.SupportedKinds
}

func (r *BulkChangeSnapshotCapabilitiesResolver) MaxTargets() int32 {
	return r.capabilities.MaxTargets
}

func (r *BulkChangeSnapshotCapabilitiesResolver) MaxKeys() int32 {
	return r.capabilities.MaxKeys
}

func (r *BulkChangeSnapshotCapabilitiesResolver) MaxIntentBytes() int32 {
	return r.capabilities.MaxIntentBytes
}

func (r *BulkChangeSnapshotCapabilitiesResolver) StartActivated() bool {
	return r.capabilities.StartActivated
}

func (r *SchemaResolver) BulkChangeSnapshotCapabilities(ctx context.Context) (*BulkChangeSnapshotCapabilitiesResolver, error) {
	if err := auth.Authorize(ctx, auth.FleetOperate); err != nil {
		return nil, err
	}
	api, _ := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	return &BulkChangeSnapshotCapabilitiesResolver{capabilities: api.SnapshotCapabilities()}, nil
}
