// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// fakeQuotaClock replaces the store clock for one test.
func fakeQuotaClock(t *testing.T, start time.Time) *time.Time {
	t.Helper()
	now := start
	var mu sync.Mutex
	prior := replayQuotaClock
	replayQuotaClock = func(*gorm.DB) (time.Time, error) {
		mu.Lock()
		defer mu.Unlock()
		return now, nil
	}
	t.Cleanup(func() { replayQuotaClock = prior })
	return &now
}

func newQuotaTestApi(t *testing.T) (*Api, context.Context) {
	t.Helper()
	api := newFailedEventsTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&ReplayQuotaAccount{}, &ReplayQuotaReservation{}, &ReplayQuotaHolderFence{}))
	return api, core.WithTenant(context.Background(), "acme")
}

func quotaAccount(t *testing.T, api *Api, ctx context.Context) ReplayQuotaAccount {
	t.Helper()
	account, err := api.ReplayQuota(ctx)
	require.NoError(t, err)
	require.NotNil(t, account)
	return *account
}

func TestReplayQuotaRefillIsCappedByOutstandingReservations(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	a := ReplayQuotaAccount{Generation: 1, RatePerSecond: 10, Burst: 100, Free: 0, Reserved: 60, RefillAt: t0}
	a.refill(t0.Add(time.Hour))
	require.Equal(t, 40.0, a.Free, "refill stops at B − E")
	a.Reserved = 0
	a.refill(t0.Add(time.Hour + time.Second))
	require.Equal(t, 50.0, a.Free, "closing a reservation frees room for refill, never tokens")

	// A store clock behind the account's refills nothing and does not move it back.
	a.refill(t0)
	require.Equal(t, 50.0, a.Free)
	require.Equal(t, t0.Add(time.Hour+time.Second), a.RefillAt)
}

func TestReplayQuotaLowerCeilingDrainsBeforeItApplies(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	a := ReplayQuotaAccount{Generation: 1, RatePerSecond: 10, Burst: 100, Free: 40, Reserved: 60, RefillAt: t0}
	a.apply(ReplayQuotaCeiling{RatePerSecond: 20, Burst: 200})
	require.EqualValues(t, 1, a.Generation, "a higher ceiling fits every outstanding token")
	require.False(t, a.Draining())

	a.apply(ReplayQuotaCeiling{RatePerSecond: 1, Burst: 30})
	require.EqualValues(t, 2, a.Generation)
	require.True(t, a.Draining())
	require.Zero(t, a.Free, "free tokens burn down to the lower burst less what is outstanding")
	a.refill(t0.Add(time.Hour))
	require.Zero(t, a.Free, "nothing refills while outstanding reservations exceed the lower burst")
	a.activate()
	require.True(t, a.Draining(), "the lower ceiling waits for outstanding reservations")

	a.Reserved = 0
	a.activate()
	require.False(t, a.Draining())
	require.Equal(t, 1.0, a.RatePerSecond)
	require.Equal(t, 30.0, a.Burst)
	a.refill(t0.Add(2 * time.Hour))
	require.Equal(t, 30.0, a.Free)
}

func TestLocalCreditsStopIsIrreversibleUnderConcurrentSpending(t *testing.T) {
	c := NewLocalCredits(ReplayQuotaReservation{Tokens: 1_000_000})
	var spent atomic.Int64
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			for c.Spend(1) {
				spent.Add(1)
			}
		})
	}
	for spent.Load() < 300 {
		time.Sleep(time.Millisecond)
	}
	reported := c.Stop()
	group.Wait()
	require.Equal(t, spent.Load(), reported, "Stop reports exactly what was spent, and nothing is spent after it")
	require.Less(t, reported, int64(1_000_000))
	require.Equal(t, reported, c.Stop())
	require.False(t, c.Spend(0))
	require.Zero(t, c.Remaining())
}

func TestReplayQuotaIssueIsIdempotentAndBoundToItsHolder(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	fakeQuotaClock(t, time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
	ceiling := ReplayQuotaCeiling{RatePerSecond: 1, Burst: 50}
	req := ReplayQuotaIssue{RequestID: "r1", Holder: "pod-a/1", Scope: "mqtt", Tokens: 20}
	first, err := api.IssueReplayQuota(ctx, ceiling, req)
	require.NoError(t, err)
	again, err := api.IssueReplayQuota(ctx, ceiling, req)
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID, "a duplicate request gets the same reservation")
	account := quotaAccount(t, api, ctx)
	require.EqualValues(t, 20, account.Reserved, "and moves tokens once")
	require.Equal(t, 30.0, account.Free)

	successor := req
	successor.Holder = "pod-a/2"
	_, err = api.IssueReplayQuota(ctx, ceiling, successor)
	require.ErrorIs(t, err, ErrReplayQuotaRequestConflict, "a restarted process cannot adopt its predecessor's grant")
	require.ErrorIs(t, api.CloseReplayQuota(ctx, ceiling, "pod-a/2", first.ID, 0), ErrReplayQuotaNotOwner)

	// A close whose reply was lost is retried; the second answer changes nothing.
	require.NoError(t, api.CloseReplayQuota(ctx, ceiling, "pod-a/1", first.ID, 5))
	require.NoError(t, api.CloseReplayQuota(ctx, ceiling, "pod-a/1", first.ID, 5))
	account = quotaAccount(t, api, ctx)
	require.Zero(t, account.Reserved)
	require.Equal(t, 30.0, account.Free, "the unspent balance is burned, not returned")

	big, err := api.IssueReplayQuota(ctx, ceiling, ReplayQuotaIssue{RequestID: "r2", Holder: "pod-b/1", Scope: "http", Tokens: 100})
	require.NoError(t, err)
	require.EqualValues(t, 30, big.Tokens, "a grant never exceeds what is free")
	_, err = api.IssueReplayQuota(ctx, ceiling, ReplayQuotaIssue{RequestID: "r3", Holder: "pod-b/1", Scope: "http", Tokens: 1})
	require.ErrorIs(t, err, ErrReplayQuotaExhausted)
}

func TestReplayQuotaClosesACrashedHoldersGrantOnlyAfterItsFence(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	clock := fakeQuotaClock(t, time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
	ceiling := ReplayQuotaCeiling{RatePerSecond: 1, Burst: 50}
	lost, err := api.IssueReplayQuota(ctx, ceiling, ReplayQuotaIssue{RequestID: "r1", Holder: "pod-a/1", Scope: "mqtt", Tokens: 40})
	require.NoError(t, err)

	*clock = clock.Add(365 * 24 * time.Hour)
	require.ErrorIs(t, api.CloseFencedReplayQuota(ctx, ceiling, lost.ID), ErrReplayQuotaNotFenced,
		"a year of silence is not evidence that the holder stopped")
	require.EqualValues(t, 40, quotaAccount(t, api, ctx).Reserved)

	require.NoError(t, api.FenceReplayQuotaHolder(ctx, "pod-a/1"))
	_, err = api.IssueReplayQuota(ctx, ceiling, ReplayQuotaIssue{RequestID: "r2", Holder: "pod-a/1", Scope: "mqtt", Tokens: 1})
	require.ErrorIs(t, err, ErrReplayQuotaHolderFenced)
	open, err := api.OpenReplayQuotaReservations(ctx, "pod-a/1")
	require.NoError(t, err)
	require.Len(t, open, 1)
	require.NoError(t, api.CloseFencedReplayQuota(ctx, ceiling, lost.ID))
	account := quotaAccount(t, api, ctx)
	require.Zero(t, account.Reserved)
	require.Equal(t, 10.0, account.Free, "the fenced grant is burned; refill resumes from B − E")
}

func TestReplayQuotaReplayDebitKeepsTheLiveReserveAndWaitsWhileDraining(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	clock := fakeQuotaClock(t, time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
	ceiling := ReplayQuotaCeiling{RatePerSecond: 0.001, Burst: 50}
	debit := func(replay bool, n int, c ReplayQuotaCeiling) bool {
		var ok bool
		require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
			var err error
			if replay {
				ok, err = DebitReplayQuota(ctx, tx, c, n)
			} else {
				ok, err = DebitLiveQuota(ctx, tx, c, n)
			}
			return err
		}))
		return ok
	}
	require.False(t, debit(true, 46, ceiling), "replay leaves the live reserve of 5")
	require.True(t, debit(true, 45, ceiling))
	require.True(t, debit(false, 5, ceiling), "live may spend the reserve")
	require.False(t, debit(false, 1, ceiling))
	require.False(t, debit(true, 1, ReplayQuotaCeiling{}), "no ceiling admits nothing")

	// A higher ceiling applies at once, and the time before it refilled at the old rate.
	faster := ReplayQuotaCeiling{RatePerSecond: 1000, Burst: 50}
	require.True(t, debit(false, 0, faster))
	require.Equal(t, 1000.0, quotaAccount(t, api, ctx).RatePerSecond)
	*clock = clock.Add(time.Second)
	grant, err := api.IssueReplayQuota(ctx, faster,
		ReplayQuotaIssue{RequestID: "r", Holder: "h", Scope: "mqtt", Tokens: 10})
	require.NoError(t, err)
	lower := ReplayQuotaCeiling{RatePerSecond: 1000, Burst: 20}
	require.False(t, debit(true, 1, lower), "replay waits while a lower ceiling drains")
	require.True(t, quotaAccount(t, api, ctx).Draining())
	require.NoError(t, api.CloseReplayQuota(ctx, lower, "h", grant.ID, 10))
	account := quotaAccount(t, api, ctx)
	require.False(t, account.Draining())
	require.Equal(t, 20.0, account.Burst)
	require.Equal(t, 10.0, account.Free, "free tokens were burned to the lower burst less the outstanding grant")
	require.EqualValues(t, 2, account.Generation)
}
