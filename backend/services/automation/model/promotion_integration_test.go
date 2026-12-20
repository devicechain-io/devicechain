// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

func TestConcurrentPromotionWritesOnPostgres(t *testing.T) {
	const (
		requester = "requester@example.test"
		alice     = "alice@example.test"
		bob       = "bob@example.test"
		revoker   = "revoker@example.test"
	)
	for _, tc := range []struct {
		name, first, second string
		wantReviewers       []string
	}{
		{"distinct reviewers", alice, bob, []string{alice}},
		{"same reviewer twice", alice, alice, []string{alice}},
		{"competing final votes", alice, "carol@example.test", []string{bob, alice}},
		{"approval precedes revocation", alice, revoker, []string{bob, alice}},
		{"revocation precedes approval", revoker, alice, []string{bob}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := pgStorage(t)
			r := newRig(t, st, newFleet(lampsFrom(1, approval.RolloutTwoPersonOver+1, "10")...), "promotion-race", spec{})
			firstPod, secondPod := r.api, st.api(nil)
			for _, pod := range []*Api{firstPod, secondPod} {
				pod.PromotionInstallation = func() (string, error) { return "installation", nil }
				pod.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error { return nil })
			}
			ctx := core.WithTenant(t.Context(), tenantA)
			_, err := firstPod.SetIntentActuationPolicy(ctx, true, person)
			require.NoError(t, err)
			observed := qualifyPromotion(t, r)
			token := r.in.Token
			preview, err := firstPod.PreviewIntentActivation(ctx, token, 1)
			require.NoError(t, err)
			require.EqualValues(t, 2, preview.Evidence.Subject.RequiredApprovals)
			request, err := firstPod.RequestIntentActivation(ctx, token, 1, preview.Digest, requester, false)
			require.NoError(t, err)

			write := func(pod *Api, actor string) (IntentPromotion, error) {
				if actor == revoker {
					return pod.RevokeIntentApproval(ctx, token, request.Digest, actor)
				}
				return pod.ApproveIntentActivation(reviewContext(tenantA, actor, observed), token, 1, request.Digest, request.Round)
			}
			revoked := tc.first == revoker || tc.second == revoker
			if revoked || len(tc.wantReviewers) == 2 {
				// Alice's vote in these cases would reach quorum.
				seed, err := write(firstPod, bob)
				require.NoError(t, err)
				require.Equal(t, string(approval.StateRequested), seed.State)
				require.Equal(t, []string{bob}, seed.Reviewers)
				require.Nil(t, seed.ExpiresAt)
			}

			type result struct {
				receipt IntentPromotion
				err     error
			}
			var workers sync.WaitGroup
			defer workers.Wait()
			blocker := firstPod.RDB.Database.WithContext(ctx).Begin()
			require.NoError(t, blocker.Error)
			defer blocker.Rollback()
			require.NoError(t, blocker.Exec(`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`, lockKey(tenantA)).Error)

			// Queue both runtime-role writes before either can commit. In the two-approval
			// cases both have already read the same history and checked reviewer standing.
			// The queue also lets us exercise both orders of approval versus revocation.
			queue := func(pod *Api, actor string, wantWaiters int) <-chan result {
				done := make(chan result, 1)
				workers.Add(1)
				go func() {
					defer workers.Done()
					receipt, err := write(pod, actor)
					done <- result{receipt, err}
				}()
				require.Eventually(t, func() bool {
					var waiting int
					err := blocker.Raw(`SELECT count(*) FROM pg_locks
						WHERE locktype = 'advisory' AND NOT granted
						  AND pg_backend_pid() = ANY(pg_blocking_pids(pid))`).Scan(&waiting).Error
					return err == nil && waiting == wantWaiters
				}, 2*time.Second, 10*time.Millisecond, "%s did not reach the tenant lock queue", actor)
				return done
			}
			firstDone := queue(firstPod, tc.first, 1)
			secondDone := queue(secondPod, tc.second, 2)
			require.NoError(t, blocker.Rollback().Error)
			first, second := <-firstDone, <-secondDone
			require.NoError(t, first.err)
			if tc.second == revoker {
				require.NoError(t, second.err)
			} else {
				wantCode(t, second.err, CodeConflict)
				require.Zero(t, second.receipt)
			}

			row, evidence, rounds, err := loadPromotion(secondPod.RDB.DB(ctx), tenantA, token, request.Digest)
			require.NoError(t, err)
			require.Equal(t, request.Evidence, evidence)
			require.Len(t, rounds, 1)
			round := rounds[0]
			require.Equal(t, request.RequestedBy, round.RequestedBy)
			require.Equal(t, request.RequestedAt, round.RequestedAt)
			require.Equal(t, request.ReviewBy, round.ReviewBy)
			require.Len(t, round.Votes, len(tc.wantReviewers))
			for i, actor := range tc.wantReviewers {
				vote := round.Votes[i]
				require.Equal(t, PromotionSession{Principal: actor, Sid: actor + "-session"}, vote.PromotionSession)
				require.True(t, vote.StepUpAt.Equal(observed.Truncate(time.Second)))
				require.False(t, vote.At.Before(round.RequestedAt))
				require.True(t, vote.At.Before(round.ReviewBy))
				if i > 0 {
					require.False(t, vote.At.Before(round.Votes[i-1].At), "votes must be stored in write order")
				}
			}

			want := request
			want.Reviewers = tc.wantReviewers
			checked := round.Votes[len(round.Votes)-1].StandingCheckedAt
			require.False(t, checked.IsZero())
			want.StandingCheckedAt = &checked
			if len(tc.wantReviewers) == 2 {
				require.NotNil(t, round.ExpiresAt)
				require.True(t, round.ExpiresAt.Equal(round.Votes[1].At.Add(promotionLife)))
				want.State = string(approval.StateApproved)
				want.ExpiresAt = round.ExpiresAt
				require.Equal(t, want, first.receipt)
			} else {
				require.Nil(t, round.ExpiresAt)
			}
			if revoked {
				require.NotNil(t, row.RevokedBy)
				require.Equal(t, revoker, *row.RevokedBy)
				require.NotNil(t, row.RevokedAt)
				require.False(t, row.RevokedAt.Before(round.Votes[len(round.Votes)-1].At))
				at := row.RevokedAt.UTC()
				want.RevokedAt = &at
				want.State = string(approval.StateRevoked)
			} else {
				require.Nil(t, row.RevokedBy)
				require.Nil(t, row.RevokedAt)
			}
			final, err := secondPod.IntentApproval(ctx, token, 1, request.Digest)
			require.NoError(t, err)
			if revoked {
				require.NotNil(t, final.RevokedAt)
				require.True(t, want.RevokedAt.Equal(*final.RevokedAt))
				at := final.RevokedAt.UTC()
				final.RevokedAt = &at
			}
			require.Equal(t, want, final)
			if tc.second == revoker {
				require.Equal(t, want, second.receipt)
			} else {
				require.Equal(t, want, first.receipt)
			}
			current := reread(t, firstPod, tenantA, token)
			require.Equal(t, string(intent.LifecycleShadow), current.Lifecycle)
			require.Equal(t, r.in.Epoch, current.Epoch)
			require.Equal(t, r.in.PublishedVersion, current.PublishedVersion)
		})
	}
}

func TestPromotionWaitsForCompleteEvaluationOnPostgres(t *testing.T) {
	st := pgStorage(t)
	r := newRig(t, st, mixedFleet(), "completion-race", spec{})
	writer := st.api(nil)
	writer.PromotionInstallation = func() (string, error) { return "installation", nil }
	writer.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error { return nil })
	ctx, token := tenantCtx(tenantA), r.in.Token
	_, err := writer.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	at := qualifyPromotion(t, r)
	preview, err := writer.PreviewIntentActivation(ctx, token, 1)
	require.NoError(t, err)
	request, err := writer.RequestIntentActivation(ctx, token, 1, preview.Digest, person, false)
	require.NoError(t, err)

	// Hold the actual completion after its runtime update, before commit. The
	// approval holds the tenant advisory lock but must also wait for that row.
	claim := r.claim()
	updated, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	var workers sync.WaitGroup
	defer workers.Wait()
	defer resume()
	r.api.tick.beforeCommit = func(*Claim) error {
		close(updated)
		<-release
		return nil
	}
	completed, voted := make(chan error, 1), make(chan error, 1)
	workers.Go(func() {
		_, err := r.api.CompleteEvaluation(ctx, claim, outcome(intent.OutcomeDiscarded))
		completed <- err
	})
	select {
	case <-updated:
	case err := <-completed:
		t.Fatalf("completion did not reach commit: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("completion did not reach commit")
	}
	workers.Go(func() {
		_, err := writer.ApproveIntentActivation(reviewContext(tenantA, "reviewer@example.test", at), token, 1, request.Digest, request.Round)
		voted <- err
	})
	require.Eventually(t, func() bool {
		var waiting bool
		err := writer.RDB.Database.Raw(`SELECT EXISTS (
			SELECT 1 FROM pg_locks AS held JOIN pg_locks AS pending USING (pid)
			WHERE held.database = (SELECT oid FROM pg_database WHERE datname = current_database())
			  AND held.locktype = 'advisory' AND held.granted
			  AND pending.locktype = 'transactionid' AND NOT pending.granted)`).Scan(&waiting).Error
		return err == nil && waiting
	}, 2*time.Second, 10*time.Millisecond, "approval did not wait on the completion")
	resume()
	require.NoError(t, <-completed)
	wantCode(t, <-voted, CodeStaleEvidence)
	saved, err := writer.IntentApproval(ctx, token, 1, request.Digest)
	require.NoError(t, err)
	require.Empty(t, saved.Reviewers)
}

func TestPromotionRejectsLegacyDraftAuthorshipOnPostgres(t *testing.T) {
	promotionRejectsLegacyDraftAuthorship(t, pgStorage(t))
}

func TestAnOlderPodsPublishEndsTheDraftWindowOnPostgres(t *testing.T) {
	olderPublishEndsTheDraftWindow(t, pgStorage(t))
}
