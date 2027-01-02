// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-update-management/config"
	"github.com/devicechain-io/dc-update-management/sbom"
	"github.com/stretchr/testify/require"
)

func importAPI(t *testing.T) *Api {
	api := newTestEnv(t).api
	api.SBOMPreview = config.SBOMPreview{Enabled: true, Tenants: map[string]bool{"north": true}}
	return api
}

func TestFeedAcrossReplicas(t *testing.T) {
	a := importAPI(t)
	b := NewApi(a.RDB, nil, Limits{})
	b.SBOMPreview = a.SBOMPreview
	ctx := sbomCaller("*")
	first, err := a.BeginFeed(ctx, "first")
	require.NoError(t, err)
	_, err = b.BeginFeed(ctx, "other")
	require.ErrorIs(t, err, ErrImportBusy)
	_, err = first.Finish(ctx, "sample", "", &sbom.Feed{Source: "sample"})
	require.NoError(t, err)
}

func TestFeedTakeoverWhileReading(t *testing.T) {
	api := importAPI(t)
	ctx := sbomCaller("*")
	now := time.Now().UTC()
	api.Clock = func() time.Time { return now }
	old, err := api.BeginFeed(ctx, "same")
	require.NoError(t, err)
	now = now.Add(2 * FeedRenewal)
	require.NoError(t, old.Renew(ctx))
	now = now.Add(2 * FeedRenewal)
	_, err = api.BeginFeed(ctx, "next")
	require.ErrorIs(t, err, ErrImportBusy)
	now = now.Add(FeedRenewal)
	require.ErrorIs(t, old.Renew(ctx), ErrImportLost)
	_, err = old.Finish(ctx, "expired", "", &sbom.Feed{Source: "sample"})
	require.ErrorIs(t, err, ErrImportLost)
	newer, err := api.BeginFeed(ctx, "same")
	require.NoError(t, err)
	_, err = old.Finish(ctx, "stale", "", &sbom.Feed{Source: "sample"})
	require.ErrorIs(t, err, ErrImportLost)
	_, err = newer.Finish(ctx, "fresh", "", &sbom.Feed{Source: "sample"})
	require.NoError(t, err)
}

func TestFeedTenantRecreatedDuringUpload(t *testing.T) {
	api := importAPI(t)
	ctx := sbomCaller("*")
	old, err := api.BeginFeed(ctx, "reuse")
	require.NoError(t, err)
	now := time.Now().UTC()
	system := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, system.Create(&rdb.PurgedTenant{Token: "north", Epoch: now, PlantedAt: now, CompletedAt: &now}).Error)
	_, err = old.Finish(ctx, "obsolete", "", &sbom.Feed{Source: "sample"})
	require.ErrorIs(t, err, ErrImportLost, "even a surviving row belongs to the old incarnation")
	require.NoError(t, api.RDB.DB(ctx).Where("request_id = ?", "reuse").Delete(&SBOMImportAttempt{}).Error)
	live, err := api.BeginFeed(ctx, "reuse")
	require.NoError(t, err)
	_, err = old.Finish(ctx, "stale", "", &sbom.Feed{Source: "sample"})
	require.ErrorIs(t, err, ErrImportLost)
	_, err = live.Finish(ctx, "current", "", &sbom.Feed{Source: "sample"})
	require.NoError(t, err)
}

func TestFeedSweepAfterCrash(t *testing.T) {
	api := importAPI(t)
	ctx := sbomCaller("*")
	_, err := api.BeginFeed(ctx, "lost")
	require.NoError(t, err)
	api.Clock = func() time.Time { return time.Now().Add(time.Hour) }
	require.NoError(t, api.SweepFeedLeases(t.Context()))
	var row SBOMImportAttempt
	require.NoError(t, api.RDB.DB(ctx).First(&row).Error)
	require.Nil(t, row.LeaseUntil)
	require.Zero(t, row.ReservedBytes)
	require.Equal(t, "interrupted", row.State)
}
