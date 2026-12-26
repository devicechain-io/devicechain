// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"math/rand"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntegrationReplayQueueTenantFenceAndSharedBudget(t *testing.T) {
	api := NewApi(newFailedEventsManager(t, "itreplayqueue"))
	tenant := fmt.Sprintf("replay-%d", time.Now().UnixNano())
	ctx := core.WithTenant(context.Background(), tenant)
	items := make([]ReplayItem, MaxReplayItems)
	for i := range items {
		items[i] = ReplayItem{FailureID: fmt.Sprint(i), Status: ReplayPending}
	}
	job := ReplayJob{RequestID: "r", Selectors: "device=sensor", Actor: "original-jwt-subject"}
	id, err := api.SubmitReplay(ctx, job, items)
	require.NoError(t, err)
	job.RequestID = "over-pending-cap"
	_, err = api.SubmitReplay(ctx, job, items[:1])
	require.ErrorIs(t, err, ErrReplayQueueFull)
	foreign := core.WithTenant(context.Background(), tenant+"-other")
	seen, _, err := api.ReplayStatus(foreign, id)
	require.NoError(t, err)
	require.Nil(t, seen)
	seen, _, err = api.ReplayStatus(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "original-jwt-subject", seen.Actor)

	// Hold the shared clock at a future instant, so the burst does not depend on how many
	// milliseconds the test machine takes.
	require.NoError(t, api.RDB.DB(ctx).Model(&ReplayBudget{}).Where("tenant_id = ?", tenant).
		Updates(map[string]any{"attempt_at": time.Now().Add(time.Hour), "attempt_tokens": 10}).Error)
	type claimedResult struct {
		item  *ReplayItem
		actor string
		err   error
	}
	out := make(chan claimedResult, 20)
	var group sync.WaitGroup
	for range cap(out) {
		group.Go(func() {
			item, actor, err := NewApi(api.RDB).ClaimReplayItem(ctx)
			out <- claimedResult{item: item, actor: actor, err: err}
		})
	}
	group.Wait()
	close(out)
	positions := make(map[int]bool)
	take := func(item *ReplayItem) {
		require.False(t, positions[item.Position])
		positions[item.Position] = true
		require.NoError(t, api.ReleaseReplayItem(ctx, *item))
	}
	var won []*ReplayItem
	for result := range out {
		require.NoError(t, result.err)
		if result.item != nil {
			require.Equal(t, "original-jwt-subject", result.actor)
			won = append(won, result.item)
		}
	}
	require.Len(t, won, 1, "one item of a tenant is in flight, whatever the number of replicas")
	take(won[0])
	for {
		item, _, err := NewApi(api.RDB).ClaimReplayItem(ctx)
		require.NoError(t, err)
		if item == nil {
			break
		}
		take(item)
	}
	require.Len(t, positions, 10)

	at := time.Now().UTC()
	fence := &rdb.PurgedTenant{Token: tenant, Epoch: at, PlantedAt: at}
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).Create(fence).Error)
	_, err = api.SubmitReplay(ctx, job, items[:1])
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	err = api.PersistInTx(ctx, func(tx *gorm.DB) error {
		_, err := ClaimReplayReceipt(ctx, tx, 12, "inbound-events:1:2:0", at)
		return err
	})
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
}

// A replay's value is compared as its column would give it back, so the rounding here must be the
// server's own.
func TestIntegrationReplayRoundsAsTheColumnDoes(t *testing.T) {
	db := newFailedEventsManager(t, "itreplayround").Database
	rng := rand.New(rand.NewSource(1))
	values := []float64{0, 6e-9, 5e-9, 4.9e-9, -5e-9, -1e-9, 1.000000005, 0.00005, -179.999999995, 90000000.12345679}
	for range 2000 {
		values = append(values, (rng.Float64()-0.5)*math.Pow10(rng.Intn(12)))
	}
	for column, places := range map[string]int{"numeric(20,8)": 8, "numeric(20,4)": 4} {
		for _, v := range values {
			var held float64
			require.NoError(t, db.Raw("SELECT CAST(CAST(? AS numeric) AS "+column+")", v).Scan(&held).Error)
			number := func(f float64) replayNumber {
				return replayNumber{value: sql.NullFloat64{Float64: f, Valid: true}, places: places}
			}
			require.Equal(t, held, number(v).stored(), "%s of %v", column, v)
			require.True(t, number(v).same(number(held)), "%s of %v", column, v)
		}
	}
}
