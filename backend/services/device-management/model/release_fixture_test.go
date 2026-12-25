// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
)

func init() {
	ownFixture = func(t *testing.T, api *Api, ctx context.Context, op *controljournal.OwnerOperation) (context.Context, func()) {
		bound, transport := ownerqual.Owned(t, ctx, api, op)
		return bound, func() {
			api.OwnerTransport = transport()
			api.PlacementMirror = api.OwnerTransport.Mirror
		}
	}
}
