// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/graph-gophers/graphql-go"
)

// StageSolutionDevices creates the device side of an approved solution setup as drafts.
func (r *SchemaResolver) StageSolutionDevices(ctx context.Context, args struct {
	RequestId        graphql.ID
	DeviceBundleJson string
}) (*SolutionDeviceDraftResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}
	receipt, replayed, err := r.GetApi(ctx).StageSolutionDevices(ctx, string(args.RequestId), args.DeviceBundleJson)
	if err != nil {
		return nil, err
	}
	return &SolutionDeviceDraftResolver{receipt: receipt, replayed: replayed}, nil
}

// SolutionDeviceDraftResolver resolves what a setup request created.
type SolutionDeviceDraftResolver struct {
	receipt  *model.SolutionReceipt
	replayed bool
}

func (r *SolutionDeviceDraftResolver) ProfileToken() string    { return r.receipt.ProfileToken }
func (r *SolutionDeviceDraftResolver) DeviceTypeToken() string { return r.receipt.DeviceTypeToken }
func (r *SolutionDeviceDraftResolver) Replayed() bool          { return r.replayed }
