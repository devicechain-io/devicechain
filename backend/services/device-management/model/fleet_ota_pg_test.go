// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFleetPGOTALostCreateReply(t *testing.T) {
	api, ctx := newF6SPostgres(t)
	armed(t)
	dev := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "mode", ValueType: "STRING"}})
	api.OTAEligibility = func(context.Context, string) (FleetOTAArtifact, []string, error) {
		return otaArtifact(), []string{"prof"}, nil
	}
	judgeOTAReplay(t, api, otaWriter(ctx), dev, func() uint {
		api.TokenQuarantine = &quarantineTestBroker{window: time.Hour}
		ok, err := api.DeleteDevice(ctx, dev.Token)
		require.NoError(t, err)
		require.True(t, ok)
		api.tokenPruneTenant, err = ctxTenant(ctx)
		require.NoError(t, err)
		require.NoError(t, api.PruneDeviceTokenTombstones(ctx))
		row, blocked, err := api.DeviceTokenQuarantine(ctx, dev.Token)
		require.NoError(t, err)
		require.True(t, blocked)
		require.NotNil(t, row)
		replacement, err := api.CreateDeviceWithTokenOverride(otaWriter(ctx), &DeviceCreateRequest{Token: dev.Token, DeviceTypeToken: "sensor"}, row.Generation)
		require.NoError(t, err)
		return replacement.ID
	})
}
