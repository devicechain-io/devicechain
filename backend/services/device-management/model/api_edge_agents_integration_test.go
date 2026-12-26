// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// The same list over the migrated table: its upsert keeps the newest report on a real server too.
func TestEdgeGatewaysShowTheNewestReportOnPostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	ctx := core.WithTenant(context.Background(), fmt.Sprintf("edge-%d", time.Now().UnixNano()))
	kind := &DeviceType{}
	kind.Token = "dt"
	require.NoError(t, api.RDB.DB(ctx).Create(kind).Error)
	for _, token := range []string{"gw", "silent", "c1", "c2", "c3", "alone"} {
		_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "dt"})
		require.NoError(t, err)
	}
	checkEdgeGateways(t, api, ctx)
}
