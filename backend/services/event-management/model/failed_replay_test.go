// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestReplayReceiptPruningKeepsCoveredReceipts(t *testing.T) {
	api := newFailedEventsTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&ReplayReceipt{}))
	ctx := core.WithTenant(context.Background(), "acme")
	now := time.Now().UTC()
	expiration := now.Add(-ReplayReceiptRetention)
	for source, at := range map[string]time.Time{
		"expired": expiration.Add(-time.Second),
		"covered": expiration.Add(time.Second),
	} {
		claimed, err := ClaimReplayReceipt(ctx, api.RDB.DB(ctx), 7, source, at)
		require.NoError(t, err)
		require.True(t, claimed)
	}
	count, err := api.PruneReplayReceipts(ctx, now)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	covered, err := HasReplayReceipt(ctx, api.RDB.DB(ctx), 7, "covered")
	require.NoError(t, err)
	require.True(t, covered)
}

func TestReplayCoverageStartsStrictlyAfterBrokerCutoff(t *testing.T) {
	api := newFailedEventsTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&ReplayCutoff{}))
	ctx := context.Background()
	cutoff := ReplayCutoff{Route: "inbound-events", Generation: 7, LastSequence: 100}
	require.NoError(t, api.RecordReplayCutoff(ctx, cutoff))
	require.ErrorContains(t, api.RDB.Database.Exec(`INSERT INTO replay_cutoffs
		(route, generation, last_sequence, tenant_id) VALUES ('inbound-events', 8, 100, 'acme')`).Error,
		"replay_cutoffs_instance_scope")
	require.NoError(t, api.RecordReplayCutoff(ctx, ReplayCutoff{Route: cutoff.Route, Generation: 7, LastSequence: 90}))
	for _, tc := range []struct {
		generation int64
		sequence   uint64
		covered    bool
	}{
		{7, 99, false},
		{7, 100, false},
		{7, 101, true},
		{8, 101, false},
	} {
		covered, err := api.ReplaySourceCovered(ctx, cutoff.Route, tc.generation, tc.sequence)
		require.NoError(t, err)
		require.Equal(t, tc.covered, covered)
	}
}

func TestReplaySelectionIsBoundedAndTenantScoped(t *testing.T) {
	api := newFailedEventsTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	foreign := core.WithTenant(context.Background(), "foreign")
	other := fe(foreign, api, 300, t0, 3, "d")
	for seq := int64(1); seq <= 101; seq++ {
		fe(ctx, api, seq, t0, 3, "d")
	}
	criteria := FailedEventSearchCriteria{}
	rows, err := api.SelectReplayFailures(ctx, criteria, nil, nil, 101)
	require.NoError(t, err)
	require.Len(t, rows, 101)
	require.EqualValues(t, 101, rows[0].RecordSeq)
	require.EqualValues(t, 1, rows[100].RecordSeq)

	rows, err = selectReplayFailures(api.RDB.DB(core.WithSystemContext(ctx)), "acme", criteria, nil, []string{other.RowID, "missing"}, 3)
	require.NoError(t, err)
	require.Empty(t, rows, "the selection predicate must also hold on an unscoped SQL handle")
	rows, err = api.SelectReplayFailures(ctx, criteria, nil, []string{other.RowID, "missing"}, 3)
	require.NoError(t, err)
	require.Empty(t, rows)
}

func TestReplayBucketUsesSharedTimeAndTier(t *testing.T) {
	at := time.Unix(1000, 0)
	var bucket ReplayBucket
	for range 10 {
		require.True(t, bucket.Debit(at, 10, 10, 1))
	}
	require.False(t, bucket.Debit(at, 10, 10, 1))
	require.False(t, bucket.Debit(at.Add(99*time.Millisecond), 10, 10, 1))
	require.True(t, bucket.Debit(at.Add(100*time.Millisecond), 10, 10, 1))

	var readings ReplayBucket
	require.True(t, readings.Debit(at, 2, 4, 4))
	require.False(t, readings.Debit(at.Add(time.Second), 2, 4, 3))
	require.True(t, readings.Debit(at.Add(1500*time.Millisecond), 2, 4, 3))
}

func TestReplayReceiptIgnoresChangedContentsAndSurvivesBrokerWindow(t *testing.T) {
	api := newFailedEventsTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&ReplayReceipt{}))
	acme := core.WithTenant(context.Background(), "acme")
	foreign := core.WithTenant(context.Background(), "foreign")
	claim := func(ctx context.Context, incarnation uint64, at time.Time) bool {
		won, err := ClaimReplayReceipt(ctx, api.RDB.DB(ctx), incarnation, "original-coordinate", at)
		require.NoError(t, err)
		return won
	}
	require.True(t, claim(acme, 4, t0))
	require.False(t, claim(acme, 4, t0.Add(601*time.Second)))
	require.True(t, claim(acme, 5, t0))
	require.True(t, claim(foreign, 4, t0))
}

func TestClaimUsesThePersistedTenantBudget(t *testing.T) {
	api := newFailedEventsTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&ReplayJob{}, &ReplayItem{}, &ReplayBudget{}))
	ctx := core.WithTenant(context.Background(), "rate-test")
	_, err := api.SubmitReplay(ctx, ReplayJob{RequestID: "r", Actor: "actor"}, []ReplayItem{
		{FailureID: "one", Status: ReplayPending}, {FailureID: "two", Status: ReplayPending},
	})
	require.NoError(t, err)
	// A fake shared clock that never advances during either replica's attempt.
	require.NoError(t, api.RDB.DB(ctx).Model(&ReplayBudget{}).Where("tenant_id = ?", "rate-test").Updates(map[string]any{
		"attempt_at": time.Now().UTC().Add(time.Hour), "attempt_tokens": 1,
	}).Error)
	replica := NewApi(api.RDB)
	item, _, err := api.ClaimReplayItem(ctx)
	require.NoError(t, err)
	require.NotNil(t, item)
	item, _, err = replica.ClaimReplayItem(ctx)
	require.NoError(t, err)
	require.Nil(t, item)
}

func TestSharedReplayReadingBudgetHonorsTierOverride(t *testing.T) {
	api := newFailedEventsTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&ReplayQuotaAccount{}))
	ctx := core.WithTenant(context.Background(), "reading-tier")
	replica := NewApi(api.RDB)
	debit := func(api *Api) bool {
		var allowed bool
		require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
			var err error
			allowed, err = DebitLiveQuota(ctx, tx, ReplayQuotaCeiling{Version: 1, RatePerSecond: 0.001, Burst: 3}, 3)
			return err
		}))
		return allowed
	}
	require.True(t, debit(api))
	require.False(t, debit(replica))
}

func TestReplayPendingCapAppliesAcrossRequests(t *testing.T) {
	api := newFailedEventsTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&ReplayJob{}, &ReplayItem{}, &ReplayBudget{}))
	ctx := core.WithTenant(context.Background(), "outstanding")
	items := make([]ReplayItem, MaxReplayItems)
	for i := range items {
		items[i].Status = ReplayPending
	}
	_, err := api.SubmitReplay(ctx, ReplayJob{RequestID: "first", Actor: "actor"}, items)
	require.NoError(t, err)
	_, err = NewApi(api.RDB).SubmitReplay(ctx, ReplayJob{RequestID: "second", Actor: "actor"}, items[:1])
	require.ErrorIs(t, err, ErrReplayQueueFull)
}
