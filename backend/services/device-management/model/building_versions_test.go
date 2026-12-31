// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func readyBuilding(t *testing.T) (*Api, context.Context, *Building) {
	t.Helper()
	api, ctx, doc := buildingFixture(t)
	return api, ctx, seedReadyBuilding(t, api, ctx, doc)
}

func seedReadyBuilding(t *testing.T, api *Api, ctx context.Context, doc string) *Building {
	t.Helper()
	b, err := api.CreateBuilding(ctx, "hq", "HQ", doc)
	require.NoError(t, err)
	ref := "fixture"
	require.NoError(t, api.RDB.DB(ctx).Create(&BuildingPicture{
		BuildingId: b.ID, Token: "pic", Status: "READY", ObjectRef: &ref,
		WidthPx: 100, HeightPx: 100, SizeBytes: 1, SHA256: strings.Repeat("a", 64), CreatedBy: "author",
	}).Error)
	return b
}

func buildingStamp(b *Building) string {
	return b.UpdatedAt.Format(time.RFC3339Nano)
}
