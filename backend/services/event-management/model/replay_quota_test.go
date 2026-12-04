// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestReplayQuotaIssueAndFenceRequireTheSameTransactionLock(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{DisableAutomaticPing: true})
	require.NoError(t, err)
	api := NewApi(&rdb.RdbManager{Database: db})
	ctx := core.WithTenant(t.Context(), "acme")
	req := ReplayQuotaIssue{RequestID: "r", Holder: "pod/1", Scope: "mqtt", Tokens: 1}
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
	lockErr := errors.New("holder lock unavailable")
	expectDeniedLock := func() {
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta("SELECT pg_advisory_xact_lock(hashtextextended($1, 0))")).
			WithArgs("replay-quota-holder:" + req.Holder).WillReturnError(lockErr)
		mock.ExpectRollback()
	}
	expectDeniedLock()
	_, err = api.IssueReplayQuota(ctx, ceiling, req)
	require.ErrorIs(t, err, lockErr)
	expectDeniedLock()
	require.ErrorIs(t, api.FenceReplayQuotaHolder(ctx, req.Holder), lockErr)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReplayClaimChecksPendingStateWhenItUpdates(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	db := api.RDB.Database
	require.NoError(t, db.AutoMigrate(&ReplayBudget{}, &ReplayJob{}, &ReplayItem{}))
	job, err := api.SubmitReplay(ctx, ReplayJob{RequestID: "race", Actor: "operator"}, []ReplayItem{
		{FailureID: "failure", Status: ReplayPending},
	})
	require.NoError(t, err)
	require.NoError(t, db.Callback().Update().Before("gorm:update").
		Register("test:simulate-settlement-before-claim-update", func(tx *gorm.DB) {
			changes, _ := tx.Statement.Dest.(map[string]any)
			if _, claiming := changes["claim_until"]; !claiming {
				return
			}
			// Use the same connection on SQLite to inject the state change between the
			// claimant's read and its UPDATE. The tagged test uses a separate transaction.
			settlement := tx.Session(&gorm.Session{NewDB: true, Initialized: true})
			won, err := SettleReplayItem(ctx, settlement, ReplayItem{JobID: job, Status: ReplayReplayed})
			if err == nil && !won {
				err = errors.New("fixture did not settle the pending generation")
			}
			if err != nil {
				_ = tx.AddError(err)
			}
		}))
	claimed, _, err := api.ClaimReplayItem(ctx)
	require.NoError(t, err)
	require.Nil(t, claimed)
	_, outcomes, err := api.ReplayStatus(ctx, job)
	require.NoError(t, err)
	require.Len(t, outcomes, 1)
	require.Equal(t, ReplayReplayed, outcomes[0].Status)
	require.Zero(t, outcomes[0].Generation)
}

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

func TestReplayQuotaForwardClockStepCannotRefillABurst(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	a := ReplayQuotaAccount{Generation: 1, RatePerSecond: 100, Burst: 256, RefillAt: t0}
	jumped := t0.Add(3 * time.Second)
	a.refill(jumped)
	require.InDelta(t, 25, a.Free, 0.001)
	require.Equal(t, jumped, a.RefillAt)
	a.refill(jumped)
	require.InDelta(t, 25, a.Free, 0.001, "retries cannot collect the skipped elapsed time")
}

func TestReplayQuotaStaleCeilingCannotUndoDecrease(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	fakeQuotaClock(t, time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
	high := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
	low := ReplayQuotaCeiling{Version: 2, RatePerSecond: 10, Burst: 50}
	grant, err := api.IssueReplayQuota(ctx, high, ReplayQuotaIssue{RequestID: "old", Holder: "old", Scope: "mqtt", Tokens: 20})
	require.NoError(t, err)
	_, err = api.IssueReplayQuota(ctx, low, ReplayQuotaIssue{RequestID: "lower", Holder: "new", Scope: "mqtt", Tokens: 1})
	require.NoError(t, err)
	require.True(t, quotaAccount(t, api, ctx).Draining())

	require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
		_, err := DebitLiveQuota(ctx, tx, high, 1)
		return err
	}))
	account := quotaAccount(t, api, ctx)
	require.True(t, account.Draining(), "a stale reading cannot clear a pending decrease")
	require.Equal(t, grant.Generation+1, account.Generation)
	require.NoError(t, api.CloseReplayQuota(ctx, low, grant.Holder, grant.ID, 0))
	require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
		_, err := DebitLiveQuota(ctx, tx, high, 1)
		return err
	}))
	account = quotaAccount(t, api, ctx)
	require.Equal(t, 10.0, account.RatePerSecond)
	require.Equal(t, 50.0, account.Burst)
	require.Equal(t, low.Version, account.CeilingVersion)
}

func TestReplayQuotaDrainIgnoresNewGenerationGrants(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	fakeQuotaClock(t, time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
	high := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
	low := ReplayQuotaCeiling{Version: 2, RatePerSecond: 10, Burst: 50}
	old, err := api.IssueReplayQuota(ctx, high, ReplayQuotaIssue{RequestID: "old", Holder: "old", Scope: "mqtt", Tokens: 20})
	require.NoError(t, err)
	newGrant, err := api.IssueReplayQuota(ctx, low, ReplayQuotaIssue{RequestID: "new", Holder: "new", Scope: "mqtt", Tokens: 10})
	require.NoError(t, err)
	require.Greater(t, newGrant.Generation, old.Generation)
	require.True(t, quotaAccount(t, api, ctx).Draining())
	require.NoError(t, api.CloseReplayQuota(ctx, low, old.Holder, old.ID, 0))
	account := quotaAccount(t, api, ctx)
	require.False(t, account.Draining())
	require.Equal(t, newGrant.Tokens, account.Reserved)
	require.Equal(t, 50.0, account.Burst)
}

func TestReplayQuotaGrantsCloseDuringHardStop(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	fakeQuotaClock(t, time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
	high := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
	stop := ReplayQuotaCeiling{Version: 2}
	owned, err := api.IssueReplayQuota(ctx, high, ReplayQuotaIssue{RequestID: "own", Holder: "own", Scope: "mqtt", Tokens: 20})
	require.NoError(t, err)
	fenced, err := api.IssueReplayQuota(ctx, high, ReplayQuotaIssue{RequestID: "fence", Holder: "fence", Scope: "http", Tokens: 20})
	require.NoError(t, err)
	require.NoError(t, api.FenceReplayQuotaHolder(ctx, fenced.Holder))
	require.NoError(t, api.CloseReplayQuota(ctx, stop, owned.Holder, owned.ID, 0))
	require.NoError(t, api.CloseFencedReplayQuota(ctx, ReplayQuotaCeiling{}, fenced.ID))
	account := quotaAccount(t, api, ctx)
	require.Zero(t, account.Reserved)
	require.Zero(t, account.Free)
	require.Zero(t, account.Burst)
}

func TestLocalCreditsDuplicateAndClosedReplies(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	fakeQuotaClock(t, time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
	req := ReplayQuotaIssue{RequestID: "same", Holder: "pod/1", Scope: "mqtt", Tokens: 50}
	original, err := api.IssueReplayQuota(ctx, ceiling, req)
	require.NoError(t, err)
	retry, err := api.IssueReplayQuota(ctx, ceiling, req)
	require.NoError(t, err)
	var first, second *LocalCredits
	var group sync.WaitGroup
	group.Go(func() { first = NewLocalCredits(original) })
	group.Go(func() { second = NewLocalCredits(retry) })
	group.Wait()
	require.Same(t, first, second)
	require.True(t, first.Spend(30))
	require.False(t, second.Spend(30))
	require.EqualValues(t, 30, first.Stop())
	require.NoError(t, api.CloseReplayQuota(ctx, ceiling, req.Holder, original.ID, 30))

	closed, err := api.IssueReplayQuota(ctx, ceiling, req)
	require.NoError(t, err)
	require.Equal(t, ReplayQuotaClosed, closed.State)
	require.False(t, NewLocalCredits(closed).Spend(1))
	require.False(t, NewLocalCredits(original).Spend(1), "an old open reply cannot revive a stopped reservation")

	// A closed reply can also be the first reply the process sees.
	closed.ID += "-unseen"
	require.False(t, NewLocalCredits(closed).Spend(1))
	original.ID = closed.ID
	require.False(t, NewLocalCredits(original).Spend(1))
}

func TestReplayQuotaRefillIsCappedByOutstandingReservations(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	a := ReplayQuotaAccount{Generation: 1, RatePerSecond: 10, Burst: 100, Free: 39, Reserved: 60, RefillAt: t0}
	a.refill(t0.Add(250 * time.Millisecond))
	require.Equal(t, 40.0, a.Free, "refill stops at B − E")
	a.Reserved = 0
	a.refill(t0.Add(500 * time.Millisecond))
	require.Equal(t, 42.5, a.Free, "closing a reservation frees room for refill")

	// A store clock behind the account's refills nothing and does not move it back.
	a.refill(t0)
	require.Equal(t, 42.5, a.Free)
	require.Equal(t, t0.Add(500*time.Millisecond), a.RefillAt)
}

func TestReplayQuotaLowerCeilingDrainsBeforeItApplies(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	a := ReplayQuotaAccount{Generation: 1, RatePerSecond: 10, Burst: 100, Free: 40, Reserved: 60, RefillAt: t0}
	a.apply(ReplayQuotaCeiling{Version: 1, RatePerSecond: 20, Burst: 200})
	require.EqualValues(t, 1, a.Generation, "a higher ceiling fits every outstanding token")
	require.False(t, a.Draining())

	a.apply(ReplayQuotaCeiling{Version: 2, RatePerSecond: 1, Burst: 30})
	require.EqualValues(t, 2, a.Generation)
	require.True(t, a.Draining())
	require.Zero(t, a.Free, "free tokens burn down to the lower burst less what is outstanding")
	a.refill(t0.Add(time.Hour))
	require.Zero(t, a.Free, "nothing refills while outstanding reservations exceed the lower burst")
}

func TestLocalCreditsStopIsIrreversibleUnderConcurrentSpending(t *testing.T) {
	c := NewLocalCredits(ReplayQuotaReservation{ID: t.Name(), State: ReplayQuotaOpen, Tokens: 1_000_000})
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
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 1, Burst: 50}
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
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 1, Burst: 50}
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
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 0.001, Burst: 50}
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
	require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
		allowed, err := DebitReplayQuota(ctx, tx, ceiling, 46)
		require.False(t, allowed, "replay leaves the live reserve of 5")
		require.ErrorIs(t, err, ErrReplayQuotaOversize)
		return nil
	}))
	require.True(t, debit(true, 45, ceiling))
	require.True(t, debit(false, 5, ceiling), "live may spend the reserve")
	require.False(t, debit(false, 1, ceiling))
	require.False(t, debit(true, 1, ReplayQuotaCeiling{}), "no ceiling admits nothing")

	// A higher ceiling applies at once, and the time before it refilled at the old rate.
	faster := ReplayQuotaCeiling{Version: 2, RatePerSecond: 1000, Burst: 50}
	require.True(t, debit(false, 0, faster))
	require.Equal(t, 1000.0, quotaAccount(t, api, ctx).RatePerSecond)
	*clock = clock.Add(time.Second)
	grant, err := api.IssueReplayQuota(ctx, faster,
		ReplayQuotaIssue{RequestID: "r", Holder: "h", Scope: "mqtt", Tokens: 10})
	require.NoError(t, err)
	lower := ReplayQuotaCeiling{Version: 3, RatePerSecond: 1000, Burst: 20}
	require.False(t, debit(true, 1, lower), "replay waits while a lower ceiling drains")
	require.True(t, quotaAccount(t, api, ctx).Draining())
	require.NoError(t, api.CloseReplayQuota(ctx, lower, "h", grant.ID, 10))
	account := quotaAccount(t, api, ctx)
	require.False(t, account.Draining())
	require.Equal(t, 20.0, account.Burst)
	require.Equal(t, 10.0, account.Free, "free tokens were burned to the lower burst less the outstanding grant")
	require.EqualValues(t, 2, account.Generation)
}
