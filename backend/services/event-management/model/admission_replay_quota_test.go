// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Pin the protocol TTL in the fixtures so shortening the hold or lengthening a lease is visible.
const quotaTestLeaseTTL = 5 * time.Second

func TestLocalCreditsSpendDoesNotReadAuthority(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
	local := NewLocalCreditHolder(api, t.Name())
	grant, err := api.IssueReplayQuota(ctx, ceiling, local.Request("mqtt", 2))
	require.NoError(t, err)
	credits := local.Accept(grant)

	reads := 0
	previous := replayQuotaEpoch
	replayQuotaEpoch = func(db *gorm.DB) (string, error) {
		reads++
		return grant.Epoch, nil
	}
	t.Cleanup(func() { replayQuotaEpoch = previous })
	require.True(t, credits.Spend(ctx, 1))
	require.True(t, credits.Spend(ctx, 1))
	require.Zero(t, reads, "spending cannot read the quota authority")
}

func TestLocalCreditsLeaseExpiresWithoutExtendingOnLateReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api, ctx := newQuotaTestApi(t)
		local := NewLocalCreditHolder(api, t.Name())
		ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
		req := local.Request("mqtt", 3)
		lateReq := local.Request("mqtt", 3)
		grant, err := api.IssueReplayQuota(ctx, ceiling, req)
		require.NoError(t, err)
		lateGrant, err := api.IssueReplayQuota(ctx, ceiling, lateReq)
		require.NoError(t, err)

		time.Sleep(quotaTestLeaseTTL - time.Millisecond)
		credits := local.Accept(grant)
		require.True(t, credits.Spend(ctx, 1), "the lease is usable just before expiry")
		retry, err := api.IssueReplayQuota(ctx, ceiling, req)
		require.NoError(t, err)
		require.Same(t, credits, local.Accept(retry))

		time.Sleep(time.Millisecond)
		require.False(t, credits.Spend(ctx, 1), "a duplicate reply cannot extend the original lease")
		require.Zero(t, credits.Remaining())
		require.False(t, local.Accept(lateGrant).Spend(ctx, 1), "a first reply at expiry cannot start a fresh lease")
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
				ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
				var before ReplayQuotaAccount
				if intactAccount {
					require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
						_, err := DebitLiveQuota(ctx, tx, ceiling, 0)
						return err
					}))
					before = quotaAccount(t, api, ctx)
				}
				local := NewLocalCreditHolder(api, t.Name())
				req := local.Request("mqtt", 100)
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
				require.True(t, credits.Spend(ctx, acknowledged.Tokens))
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
					req := local.Request("mqtt", n)
					grant, err := api.IssueReplayQuota(ctx, ceiling, req)
					if errors.Is(err, ErrReplayQuotaExhausted) {
						local.CancelRequest(req)
						return
					}
					require.NoError(t, err)
					require.True(t, local.Accept(grant).Spend(ctx, grant.Tokens))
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
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 100, Burst: 100}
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
