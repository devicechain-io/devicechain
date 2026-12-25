// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/stretchr/testify/require"
)

func init() {
	releaseCommandOwnerAt = func(t *testing.T, api *Api, epoch, revision int64) {
		t.Helper()
		op := commandOwnerFixture(control.ModeEnforce, time.Now().UTC().Truncate(time.Microsecond))
		op.Epoch, op.Revision, op.RequestID = epoch, revision, fmt.Sprint(epoch)
		releaseCommandOwner(t, api, op)
	}
	releaseCommandOwner = func(t *testing.T, api *Api, op controljournal.OwnerOperation) {
		t.Helper()
		ctx := core.WithTenant(context.Background(), op.TenantId)
		_, transport := ownerqual.Owned(t, ctx, api, &op)
		api.OwnerTransport = transport()
		api.PlacementMirror = api.OwnerTransport.Mirror
		// The SQLite fixtures read this stamp as the database's clock, so it must not
		// be older than the statement just signed.
		require.NoError(t, api.RDB.DB(ctx).Model(&controljournal.Policy{}).Where("tenant_id = ?", op.TenantId).
			UpdateColumn("synced_at", time.Now().UTC()).Error)
	}
}
