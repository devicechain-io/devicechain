// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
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
	const route = "inbound-events"
	covered := func(activation, generation int64, sequence uint64) bool {
		t.Helper()
		ok, err := ReplaySourceCovered(ctx, api.RDB.DB(ctx), activation, route, generation, sequence)
		require.NoError(t, err)
		return ok
	}
	head := func(generation int64, last uint64) []ReplayCutoff {
		return []ReplayCutoff{{Route: route, Generation: generation, LastSequence: last}}
	}
	require.False(t, covered(1, 7, 101), "nothing is covered before an activation")
	require.Error(t, api.ActivateReplay(ctx, 0, head(7, 100)))
	require.NoError(t, api.ActivateReplay(ctx, 1, head(7, 100)))
	require.ErrorContains(t, api.RDB.Database.Exec(`INSERT INTO replay_cutoffs
		(route, generation, last_sequence, tenant_id) VALUES ('inbound-events', 8, 100, 'acme')`).Error,
		"replay_cutoffs_instance_scope")
	require.False(t, covered(1, 7, 100))
	require.True(t, covered(1, 7, 101))
	require.False(t, covered(1, 8, 101), "a recreated stream has no cutoff yet")
	require.False(t, covered(2, 7, 101), "another activation covers nothing")

	// A second replica or a restart keeps the cutoff and adds only a stream it has not seen.
	require.NoError(t, api.ActivateReplay(ctx, 1, append(head(7, 150), head(8, 5)...)))
	require.True(t, covered(1, 7, 101))
	require.True(t, covered(1, 8, 6))

	// A pod that ran with replay off ends the activation for good; the next one starts later.
	require.NoError(t, api.CloseReplayActivations(ctx))
	require.False(t, covered(1, 7, 151))
	require.ErrorIs(t, api.ActivateReplay(ctx, 1, head(7, 300)), ErrReplayActivationClosed)
	require.NoError(t, api.ActivateReplay(ctx, 2, head(7, 200)))
	require.False(t, covered(2, 7, 151), "an event stored while replay was off is not covered")
	require.True(t, covered(2, 7, 201))
	require.False(t, covered(1, 7, 201))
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
	require.NoError(t, api.ReleaseReplayItem(ctx, *item))
	item, _, err = replica.ClaimReplayItem(ctx)
	require.NoError(t, err)
	require.Nil(t, item)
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

func TestATenantHasOneReplayInFlightAcrossReplicas(t *testing.T) {
	api := newFailedEventsTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&ReplayJob{}, &ReplayItem{}, &ReplayBudget{}))
	ctx := core.WithTenant(context.Background(), "slow")
	_, err := api.SubmitReplay(ctx, ReplayJob{RequestID: "r", Actor: "actor"}, []ReplayItem{
		{FailureID: "one", Status: ReplayPending}, {FailureID: "two", Status: ReplayPending},
	})
	require.NoError(t, err)
	claim := func() *ReplayItem {
		item, _, err := NewApi(api.RDB).ClaimReplayItem(ctx)
		require.NoError(t, err)
		return item
	}
	first := claim()
	require.Equal(t, "one", first.FailureID)
	require.Nil(t, claim(), "another replica must leave the tenant alone")
	// An attempt that ends without an outcome frees the tenant and waits its own turn.
	require.NoError(t, api.ReleaseReplayItem(ctx, *first))
	second := claim()
	require.Equal(t, "two", second.FailureID)
	// A worker that died is waited for only until its claim runs out.
	require.NoError(t, api.RDB.DB(ctx).Model(&ReplayItem{}).Where("job_id = ?", second.JobID).
		Update("claim_until", time.Now().Add(-time.Second)).Error)
	require.NotNil(t, claim())
}

func TestFinishedReplaysAreDeletedAfterTheReceiptRetention(t *testing.T) {
	api := newFailedEventsTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&ReplayJob{}, &ReplayItem{}, &ReplayBudget{}))
	now := time.Now().UTC()
	old := now.Add(-ReplayReceiptRetention - time.Hour)
	ctx := core.WithTenant(context.Background(), "acme")
	for name, job := range map[string]struct {
		at     time.Time
		status string
	}{"finished": {old, ReplayReplayed}, "waiting": {old, ReplayPending}, "recent": {now, ReplayReplayed}, "empty": {old, ""}} {
		require.NoError(t, api.RDB.DB(ctx).Create(&ReplayJob{ID: name, RequestID: name, CreatedAt: job.at}).Error)
		if job.status != "" {
			require.NoError(t, api.RDB.DB(ctx).Create(&ReplayItem{JobID: name, Status: job.status}).Error)
		}
	}
	removed, err := api.PruneReplayJobs(context.Background(), now)
	require.NoError(t, err)
	require.EqualValues(t, 2, removed)
	var jobs, items []string
	require.NoError(t, api.RDB.DB(ctx).Model(&ReplayJob{}).Order("id").Pluck("id", &jobs).Error)
	require.NoError(t, api.RDB.DB(ctx).Model(&ReplayItem{}).Order("job_id").Pluck("job_id", &items).Error)
	require.Equal(t, []string{"recent", "waiting"}, jobs)
	require.Equal(t, jobs, items)
}

func TestItemsThatEndAtOnceCountAgainstTheReplayLimit(t *testing.T) {
	api := newFailedEventsTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&ReplayJob{}, &ReplayItem{}, &ReplayBudget{}))
	ctx := core.WithTenant(context.Background(), "missing")
	_, err := api.SubmitReplay(ctx, ReplayJob{RequestID: "first", Actor: "actor"}, []ReplayItem{{Status: ReplayPending}})
	require.NoError(t, err)
	missing := make([]ReplayItem, MaxReplayItems)
	for i := range missing {
		missing[i].Status = ReplayNotReplayable
	}
	_, err = api.SubmitReplay(ctx, ReplayJob{RequestID: "second", Actor: "actor"}, missing)
	require.ErrorIs(t, err, ErrReplayQueueFull)
}
