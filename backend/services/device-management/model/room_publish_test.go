// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func roomDraft(t *testing.T, api *Api, ctx context.Context, key string) string {
	t.Helper()
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	p, _, err := readBuildingDocument(b.Draft, true)
	require.NoError(t, err)
	r := &p.Floors[0].Rooms[0]
	r.Key = key
	r.Polygon = []planPoint{{0, 0}, {4, 0}, {4, 4}, {2, 3}, {0, 4}}
	return storePlan(t, api, ctx, b, *p)
}
