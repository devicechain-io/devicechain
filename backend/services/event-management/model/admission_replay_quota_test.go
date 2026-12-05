// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Pin the protocol TTL in the fixtures so shortening the hold or lengthening a lease is visible.
const quotaTestLeaseTTL = 5 * time.Second

func quotaWithFixedAuthority(ceiling ReplayQuotaCeiling) ReplayQuotaCeiling {
	return ceiling.WithAuthority(func(context.Context) ReplayQuotaCeiling { return ceiling })
}

func TestLocalCreditsSpendDoesNotReadAuthority(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
	local := NewLocalCreditHolder(api, t.Name())
	grant, err := api.IssueReplayQuota(ctx, ceiling, local.Request(ctx, "mqtt", 2))
	require.NoError(t, err)
	credits := local.Accept(grant)

	reads := 0
	previous := replayQuotaEpoch
	replayQuotaEpoch = func(db *gorm.DB) (string, error) {
		reads++
		return grant.Epoch, nil
	}
	t.Cleanup(func() { replayQuotaEpoch = previous })
	require.True(t, credits.Spend(ctx, "mqtt", 1))
	require.True(t, credits.Spend(ctx, "mqtt", 1))
	require.Zero(t, reads, "spending cannot read the quota authority")
}

func TestLocalCreditsLeaseExpiresWithoutExtendingOnLateReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api, ctx := newQuotaTestApi(t)
		local := NewLocalCreditHolder(api, t.Name())
		ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
		req := local.Request(ctx, "mqtt", 3)
		lateReq := local.Request(ctx, "mqtt", 3)
		grant, err := api.IssueReplayQuota(ctx, ceiling, req)
		require.NoError(t, err)
		lateGrant, err := api.IssueReplayQuota(ctx, ceiling, lateReq)
		require.NoError(t, err)

		time.Sleep(quotaTestLeaseTTL - time.Millisecond)
		credits := local.Accept(grant)
		require.True(t, credits.Spend(ctx, "mqtt", 1), "the lease is usable just before expiry")
		retry, err := api.IssueReplayQuota(ctx, ceiling, req)
		require.NoError(t, err)
		require.Same(t, credits, local.Accept(retry))

		time.Sleep(time.Millisecond)
		require.False(t, credits.Spend(ctx, "mqtt", 1), "a duplicate reply cannot extend the original lease")
		require.Zero(t, credits.Remaining())
		require.False(t, local.Accept(lateGrant).Spend(ctx, "mqtt", 1), "a first reply at expiry cannot start a fresh lease")
		require.EqualValues(t, 1, credits.Stop())
		require.EqualValues(t, 6, quotaAccount(t, api, ctx).Reserved, "expiry alone cannot reclaim grants")
	})
}

func TestReplayQuotaAsyncFailoverCannotRegrantLostCredits(t *testing.T) {
	for _, intactAccount := range []bool{true, false} {
		name := "account lost with its first grant"
		if intactAccount {
			name = "account survives but grant is lost"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				api, ctx := newQuotaTestApi(t)
				clock := fakeQuotaClock(t, time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
				epoch := fakeQuotaEpoch(t)
				ceiling := quotaWithFixedAuthority(ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100})
				var before ReplayQuotaAccount
				if intactAccount {
					require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
						_, err := DebitLiveQuota(ctx, tx, ceiling, 0)
						return err
					}))
					before = quotaAccount(t, api, ctx)
				}
				local := NewLocalCreditHolder(api, t.Name())
				req := local.Request(ctx, "mqtt", 100)
				acknowledged, err := api.IssueReplayQuota(ctx, ceiling, req)
				require.NoError(t, err)
				require.EqualValues(t, 100, acknowledged.Tokens)
				credits := local.Accept(acknowledged)
				db := api.RDB.DB(ctx)
				require.NoError(t, db.Where("id = ?", acknowledged.ID).Delete(&ReplayQuotaReservation{}).Error)
				if intactAccount {
					require.NoError(t, db.Save(&before).Error)
				} else {
					require.NoError(t, db.Where("tenant_id = ?", acknowledged.TenantId).Delete(&ReplayQuotaAccount{}).Error)
				}

				*epoch = "00000002/test"
				time.Sleep(10 * time.Millisecond)
				*clock = clock.Add(10 * time.Millisecond)
				require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
					_, err := DebitLiveQuota(ctx, tx, ceiling, 0)
					return err
				}))

				// The old holder can spend a full burst just before expiry. Measure a
				// sliding window from that spend, rather than from reservation time.
				advance := quotaTestLeaseTTL - 11*time.Millisecond
				time.Sleep(advance)
				*clock = clock.Add(advance)
				start := time.Now()
				require.True(t, credits.Spend(ctx, "mqtt", acknowledged.Tokens))
				admitted := acknowledged.Tokens
				admitReplay := func(n int) {
					var allowed bool
					require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
						var err error
						allowed, err = DebitReplayQuota(ctx, tx, ceiling, n)
						return err
					}))
					if allowed {
						admitted += int64(n)
					}
				}
				admitLive := func(n int64) {
					req := local.Request(ctx, "mqtt", n)
					grant, err := api.IssueReplayQuota(ctx, ceiling, req)
					if errors.Is(err, ErrReplayQuotaExhausted) {
						local.CancelRequest(req)
						return
					}
					require.NoError(t, err)
					require.True(t, local.Accept(grant).Spend(ctx, "mqtt", grant.Tokens))
					admitted += grant.Tokens
				}
				checkBound := func() {
					bound := float64(ceiling.Burst) + ceiling.RatePerSecond*time.Since(start).Seconds()
					require.LessOrEqual(t, float64(admitted), bound, "live and replay exceeded B + R × elapsed across promotion")
				}
				admitReplay(5)
				admitLive(5)
				checkBound()

				time.Sleep(211 * time.Millisecond)
				*clock = clock.Add(211 * time.Millisecond)
				admitReplay(5)
				admitLive(5)
				require.EqualValues(t, 110, admitted, "live and replay both resume from newly earned quota")
				checkBound()
			})
		})
	}
}

func TestReplayQuotaPromotionClosesReplicatedReservations(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	clock := fakeQuotaClock(t, time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
	epoch := fakeQuotaEpoch(t)
	ceiling := quotaWithFixedAuthority(ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100})
	req := ReplayQuotaIssue{RequestID: "replicated", Holder: "live/1", Scope: "mqtt", Tokens: 100}
	open, err := api.IssueReplayQuota(ctx, ceiling, req)
	require.NoError(t, err)

	*epoch = "00000002/test"
	*clock = clock.Add(-3 * time.Second)
	closed, err := api.IssueReplayQuota(ctx, ceiling, req)
	require.NoError(t, err)
	require.Equal(t, open.ID, closed.ID)
	require.Equal(t, ReplayQuotaClosed, closed.State)
	require.NotNil(t, closed.CloseReason)
	require.Equal(t, ReplayQuotaEpochEnded, *closed.CloseReason)
	require.Zero(t, quotaAccount(t, api, ctx).Reserved)
	require.Zero(t, quotaAccount(t, api, ctx).Free)

	req.RequestID = "reissued"
	*clock = clock.Add(quotaTestLeaseTTL - time.Millisecond)
	_, err = api.IssueReplayQuota(ctx, ceiling, req)
	require.ErrorIs(t, err, ErrReplayQuotaExhausted, "issuance is held for a full TTL on the new primary")
	*clock = clock.Add(101 * time.Millisecond)
	reissued, err := api.IssueReplayQuota(ctx, ceiling, req)
	require.NoError(t, err)
	require.Equal(t, open.Generation+1, reissued.Generation)
	require.Equal(t, *epoch, reissued.Epoch)
	require.EqualValues(t, 10, reissued.Tokens, "only the time after the hold earns credit")
}

func TestReplayQuotaForwardClockStepAddsAtMostOneBurst(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	clock := fakeQuotaClock(t, time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
	epoch := *fakeQuotaEpoch(t)
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
	debit := func(n int) bool {
		var allowed bool
		require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
			var err error
			allowed, err = DebitLiveQuota(ctx, tx, ceiling, n)
			return err
		}))
		return allowed
	}
	require.True(t, debit(100))
	generation := quotaAccount(t, api, ctx).Generation

	// Only 10 ms elapses. The same primary's wall clock steps forward three seconds.
	elapsed := 10 * time.Millisecond
	*clock = clock.Add(3*time.Second + elapsed)
	require.True(t, debit(100), "the step can refill one burst")
	bound := float64(ceiling.Burst) + ceiling.RatePerSecond*elapsed.Seconds()
	// Two bursts have already been admitted. A third debit exceeding the remaining
	// allowance would add more than B to the ordinary bound.
	above := int(bound) + ceiling.Burst - 200 + 1
	require.False(t, debit(above), "one step must add at most B to B + R × elapsed")
	account := quotaAccount(t, api, ctx)
	require.Equal(t, epoch, account.Epoch)
	require.Equal(t, generation, account.Generation)
}

func TestReplayQuotaPromotionRequiresCurrentCeilingAfterLostDecrease(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	clock := fakeQuotaClock(t, time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC))
	epoch := fakeQuotaEpoch(t)
	stale := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
	current := ReplayQuotaCeiling{Version: 2}
	issue := func(ceiling ReplayQuotaCeiling, id string) error {
		_, err := api.IssueReplayQuota(ctx, ceiling, ReplayQuotaIssue{
			RequestID: id, Holder: "live/1", Scope: "mqtt", Tokens: 1,
		})
		return err
	}

	require.NoError(t, issue(stale, "before"))
	before := quotaAccount(t, api, ctx)
	require.ErrorIs(t, issue(current, "hard-stop"), ErrReplayQuotaExhausted)
	require.Equal(t, current.Version, quotaAccount(t, api, ctx).CeilingVersion)
	// Promotion loses the commit that recorded the hard stop in the quota DB.
	// The tier authority retains version 2 and the lagging replica retains version 1.
	require.NoError(t, api.RDB.DB(ctx).Save(&before).Error)
	*epoch = "00000002/test"
	require.ErrorIs(t, issue(stale, "first-on-promoted-primary"), ErrReplayQuotaExhausted)
	account := quotaAccount(t, api, ctx)
	require.Equal(t, *epoch, account.Epoch)
	require.Zero(t, account.CeilingVersion)
	require.Zero(t, account.RatePerSecond)
	require.Zero(t, account.Burst)
	require.False(t, account.Draining())

	*clock = clock.Add(quotaTestLeaseTTL + time.Second)
	require.ErrorIs(t, issue(stale, "stale-after-hold"), ErrReplayQuotaExhausted)
	debit := func(ceiling ReplayQuotaCeiling) {
		t.Helper()
		require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
			live, err := DebitLiveQuota(ctx, tx, ceiling, 1)
			require.NoError(t, err)
			require.False(t, live)
			replay, err := DebitReplayQuota(ctx, tx, ceiling, 1)
			require.NoError(t, err)
			require.False(t, replay)
			return nil
		}))
	}
	debit(stale)
	require.Zero(t, quotaAccount(t, api, ctx).CeilingVersion)

	staleWithAuthority := stale.WithAuthority(func(ctx context.Context) ReplayQuotaCeiling {
		tenant, _ := core.TenantFromContext(ctx)
		require.Equal(t, before.TenantId, tenant)
		return current
	})
	require.ErrorIs(t, issue(staleWithAuthority, "authoritative-hard-stop"), ErrReplayQuotaExhausted)
	require.Equal(t, current.Version, quotaAccount(t, api, ctx).CeilingVersion)
	*clock = clock.Add(time.Second)
	debit(stale)
	require.ErrorIs(t, issue(stale, "cannot-reopen-hard-stop"), ErrReplayQuotaExhausted)

	// An authoritative increase can resume issuance. The tenant earns credits at the
	// new rate only after the increase is installed.
	allowed := ReplayQuotaCeiling{Version: 3, RatePerSecond: 100, Burst: 100}
	require.ErrorIs(t, issue(allowed, "raise-ceiling"), ErrReplayQuotaExhausted)
	*clock = clock.Add(time.Second)
	require.NoError(t, issue(allowed, "resume"))
}

func TestLocalCreditsRefuseWrongTenant(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	local := NewLocalCreditHolder(api, t.Name())
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
	other := core.WithTenant(t.Context(), "other")
	req := local.Request(ctx, "mqtt", 2)
	wrong, err := api.IssueReplayQuota(other, ceiling, req)
	require.NoError(t, err)
	require.Zero(t, local.Accept(wrong).Remaining(), "reply belongs to another tenant")

	right, err := api.IssueReplayQuota(ctx, ceiling, req)
	require.NoError(t, err)
	credits := local.Accept(right)
	require.False(t, credits.Spend(other, "mqtt", 1))
	require.False(t, credits.Spend(ctx, "http", 1))
	require.False(t, credits.Spend(t.Context(), "mqtt", 1))
	require.True(t, credits.Spend(ctx, "mqtt", 2), "a refused spend leaves the balance intact")
}

func TestLocalCreditsRefuseWrongReplyScope(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	local := NewLocalCreditHolder(api, t.Name())
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
	req := local.Request(ctx, "mqtt", 1)
	req.Scope = "http"
	wrong, err := api.IssueReplayQuota(ctx, ceiling, req)
	require.NoError(t, err)
	require.Zero(t, local.Accept(wrong).Remaining(), "reply belongs to another source scope")
}

// readReplayDebitTime captures the refill instant on this transaction's connection.
// The rig publishes a sample at that instant only after the debit commits.
func readReplayDebitTime(ctx context.Context, tx *gorm.DB) (time.Time, error) {
	var account ReplayQuotaAccount
	err := tx.WithContext(ctx).Select("refill_at").Take(&account).Error
	return account.RefillAt, err
}

func TestReplayAdmissionUsesDebitTimeAcrossSlowCommit(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	start := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	clock := fakeQuotaClock(t, start)
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
	var admittedAt time.Time
	require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
		admitted, err := DebitReplayQuota(ctx, tx, ceiling, 90)
		require.NoError(t, err)
		require.True(t, admitted)
		admittedAt, err = readReplayDebitTime(ctx, tx)
		*clock = clock.Add(time.Second)
		return err
	}))
	require.True(t, start.Equal(admittedAt), "record the debit when it refilled, even if commit is delayed")
	require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
		admitted, err := DebitLiveQuota(ctx, tx, ceiling, 100)
		require.NoError(t, err)
		require.True(t, admitted)
		return nil
	}))
	require.LessOrEqual(t, 190.0, float64(ceiling.Burst)+ceiling.RatePerSecond*clock.Sub(admittedAt).Seconds())
}

func waitQuotaRigBurst(ctx context.Context, phase func() string) error {
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		switch phase() {
		case "burst":
			return nil
		case "done":
			return errors.New("wait for idle peer's burst: burst window closed")
		}
		select {
		case <-ctx.Done():
			return errors.New("wait for idle peer's burst: " + ctx.Err().Error())
		case <-tick.C:
		}
	}
}

func TestQuotaRigReportsMissedBurstStep(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	err := waitQuotaRigBurst(ctx, func() string { return "done" })
	require.EqualError(t, err, "wait for idle peer's burst: burst window closed")
}
