// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-update-management/sbom"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func sampleFeed(revision uint64, n int) *sbom.Feed {
	a := &sbom.Advisory{
		ID: "blue", Revision: "draft", Published: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Aliases: []string{"lake"}, Severity: "high", Fix: "next build",
	}
	f := &sbom.Feed{Source: "workshop", Revision: revision}
	for i := range n {
		f.Pairs = append(f.Pairs, sbom.Pair{Advisory: a, Package: fmt.Sprintf("pkg:example/toy@%d", i)})
	}
	return f
}

func activeFeed(t *testing.T, api *Api, ctx context.Context) SBOMFeedGeneration {
	t.Helper()
	db := api.RDB.DB(ctx)
	var head SBOMFeedHead
	require.NoError(t, db.First(&head).Error)
	var g SBOMFeedGeneration
	require.NoError(t, db.Where("generation = ?", head.Generation).First(&g).Error)
	var count int64
	require.NoError(t, db.Model(&SBOMAdvisoryPair{}).Where("generation = ?", head.Generation).Count(&count).Error)
	require.EqualValues(t, g.PairCount, count)
	return g
}

func publishFeed(t *testing.T, api *Api, ctx context.Context, id string, revision uint64, n int) {
	t.Helper()
	lease, err := api.BeginFeed(ctx, id)
	require.NoError(t, err)
	why, err := lease.Finish(ctx, id, "", sampleFeed(revision, n))
	require.NoError(t, err)
	require.Empty(t, why)
	require.Equal(t, id, activeFeed(t, api, ctx).Digest)
}

func TestFeedCrashBeforeActivation(t *testing.T) {
	api := importAPI(t)
	ctx := sbomCaller("*")
	publishFeed(t, api, ctx, "first", 1, 2)
	lost, err := api.BeginFeed(ctx, "lost")
	require.NoError(t, err)
	_, err = lost.stage(ctx, "lost", sampleFeed(3, feedBatch+1))
	require.NoError(t, err)
	require.Equal(t, "first", activeFeed(t, api, ctx).Digest)
	require.NoError(t, api.SweepFeedLeases(t.Context()))
	db := api.RDB.DB(ctx)
	var count int64
	require.NoError(t, db.Model(&SBOMAdvisoryPair{}).Count(&count).Error)
	require.EqualValues(t, feedBatch+3, count)
	api.Clock = func() time.Time { return time.Now().Add(time.Hour) }
	require.NoError(t, api.SweepFeedLeases(t.Context()))
	require.NoError(t, db.Model(&SBOMAdvisoryPair{}).Count(&count).Error)
	require.EqualValues(t, 3, count)
	publishFeed(t, api, ctx, "winner", 2, 1)
	_, err = lost.Finish(ctx, "lost", "", sampleFeed(3, 1))
	require.ErrorIs(t, err, ErrImportLost)
	require.Equal(t, "winner", activeFeed(t, api, ctx).Digest)
}

func TestFeedSweepKeepsActive(t *testing.T) {
	api := importAPI(t)
	ctx := sbomCaller("*")
	publishFeed(t, api, ctx, "first", 1, 2)
	publishFeed(t, api, ctx, "second", 2, 3)
	for range 2 {
		require.NoError(t, api.SweepFeedLeases(t.Context()))
	}
	require.Equal(t, "second", activeFeed(t, api, ctx).Digest)
	var generations []SBOMFeedGeneration
	require.NoError(t, api.RDB.DB(ctx).Find(&generations).Error)
	require.Len(t, generations, 1)
}

func TestFeedRevisionOrder(t *testing.T) {
	api := importAPI(t)
	ctx := sbomCaller("*")
	publishFeed(t, api, ctx, "nine", 9, 1)
	publishFeed(t, api, ctx, "ten", 10, 2)
	for _, revision := range []uint64{9, 10} {
		id := "retry-" + strconv.FormatUint(revision, 10)
		lease, err := api.BeginFeed(ctx, id)
		require.NoError(t, err)
		why, err := lease.Finish(ctx, id, "", sampleFeed(revision, 1))
		require.NoError(t, err)
		require.NotEmpty(t, why)
		var attempt SBOMImportAttempt
		require.NoError(t, api.RDB.DB(ctx).Where("request_id = ?", id).First(&attempt).Error)
		require.Equal(t, "rejected", attempt.State)
		require.Equal(t, why, attempt.RejectionCode)
		require.Nil(t, attempt.LeaseUntil)
	}
	require.Equal(t, "ten", activeFeed(t, api, ctx).Digest)
}

func TestFeedCompleteWithinLease(t *testing.T) {
	checkFullFeed(t, importAPI(t), sbomCaller("*"))
}

func checkFullFeed(t *testing.T, api *Api, ctx context.Context) {
	start := time.Now()
	publishFeed(t, api, ctx, "full", 1, 50_000)
	t.Logf("a full snapshot took %s", time.Since(start))
	g := activeFeed(t, api, ctx)
	require.Equal(t, 50_000, g.PairCount)
	var pair SBOMAdvisoryPair
	require.NoError(t, api.RDB.DB(ctx).Where("generation = ? AND package_url = ?", g.Generation, "pkg:example/toy@49999").First(&pair).Error)
	require.JSONEq(t, `["lake"]`, pair.Aliases)
	require.Equal(t, "next build", *pair.Fix)
}

// Expire after the head write but before settlement. The two must roll back together.
func TestFeedExpiryAtSwitch(t *testing.T) {
	api := importAPI(t)
	ctx := sbomCaller("*")
	publishFeed(t, api, ctx, "first", 1, 1)
	lease, err := api.BeginFeed(ctx, "paused")
	require.NoError(t, err)
	hook := api.RDB.Database.Callback().Update()
	require.NoError(t, hook.After("gorm:update").Register("pause_switch", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*SBOMFeedHead); ok {
			api.Clock = func() time.Time { return time.Now().Add(time.Hour) }
		}
	}))
	defer hook.Remove("pause_switch")
	_, err = lease.Finish(ctx, "paused", "", sampleFeed(2, 2))
	require.ErrorIs(t, err, ErrImportLost)
	require.Equal(t, "first", activeFeed(t, api, ctx).Digest)
	require.NoError(t, api.SweepFeedLeases(t.Context()))
	var attempt SBOMImportAttempt
	require.NoError(t, api.RDB.DB(ctx).Where("request_id = ?", "paused").First(&attempt).Error)
	require.Equal(t, "interrupted", attempt.State)
}

// Two tenants use the same generation number. The other tenant's rows must not
// fill the batch that removes this tenant's unused ones.
func TestFeedSweepStaysInItsTenant(t *testing.T) {
	api := importAPI(t)
	api.SBOMPreview.Tenants["east"] = true
	east := auth.WithClaims(core.WithTenant(context.Background(), "east"), &auth.Claims{
		Tenant: "east", TokenType: auth.TokenTypeAccess, Authorities: []string{"*"},
	})
	publishFeed(t, api, east, "east", 1, feedBatch+1)
	north := sbomCaller("*")
	lost, err := api.BeginFeed(north, "lost")
	require.NoError(t, err)
	unused := sampleFeed(1, 2)
	unused.Pairs[0].Package, unused.Pairs[1].Package = "pkg:example/zebra@1", "pkg:example/zebra@2"
	_, err = lost.stage(north, "lost", unused)
	require.NoError(t, err)
	api.Clock = func() time.Time { return time.Now().Add(time.Hour) }
	require.NoError(t, api.SweepFeedLeases(t.Context()))
	var count int64
	require.NoError(t, api.RDB.DB(north).Model(&SBOMAdvisoryPair{}).Count(&count).Error)
	require.Zero(t, count)
	publishFeed(t, api, north, "north", 1, 2)
	require.Equal(t, feedBatch+1, activeFeed(t, api, east).PairCount)
}

func TestAttachLeaseCannotActivateFeed(t *testing.T) {
	api := importAPI(t)
	ctx := sbomCaller("*")
	lease, err := api.BeginFeed(ctx, "attach")
	require.NoError(t, err)
	lease.op = SBOMAttach
	_, err = lease.Finish(ctx, "attach", "", sampleFeed(1, 1))
	require.ErrorIs(t, err, ErrImportLost)
	_, err = lease.Finish(ctx, "", "attachment failed", nil)
	require.NoError(t, err)
}
