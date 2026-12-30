// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOutcomeTagPrecedesFixedLookup(t *testing.T) {
	api, token, digest, ctx := requestedReview(t, sqliteStorage(t))
	_, err := api.RequestIntentActivation(ctx, token, 1, "outcome:"+digest, person, false)
	require.ErrorIs(t, err, ErrSeamUnserved)
	api.OutcomePreview = true
	_, err = api.RevokeIntentApproval(ctx, token, "outcome:"+digest, person)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	got, err := api.IntentApproval(ctx, token, 1, digest)
	require.NoError(t, err)
	require.Equal(t, "REQUESTED", got.State)
}

func TestMalformedFixedRequestUnchanged(t *testing.T) {
	api, token, _, ctx := requestedReview(t, sqliteStorage(t))
	_, err := api.RequestIntentActivation(ctx, token, 1, "sha256:short", person, false)
	require.Equal(t, "an exact evidence digest is required", wantCode(t, err, CodePromotionDigestMismatch).Message)
}

func TestOutcomeRequestChecksDigestAndReplaysWithdrawal(t *testing.T) {
	api, f, _, a, _ := pendingOutcome(t)
	ctx, tag := tenantCtx(tenantA), "outcome:"+a.Digest
	require.NoError(t, api.RDB.DB(ctx).Where("digest = ?", a.Digest).Delete(&OutcomeApproval{}).Error)
	request := func(d, actor string) (IntentPromotion, error) {
		return api.RequestIntentActivation(ctx, "a", 1, d, actor, false)
	}
	_, err := request("outcome:"+promotionDigest(nil), person)
	wantCode(t, err, CodePromotionDigestMismatch)
	_, err = api.OutcomeReview(ctx, a.Digest)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	first, err := request(tag, "writer")
	require.NoError(t, err)
	require.Equal(t, tag, first.Digest)
	require.Equal(t, "REQUESTED", first.State)
	require.EqualValues(t, 1, first.Round)
	require.EqualValues(t, 1, first.Evidence.Subject.Version)
	_, err = api.RequestIntentActivation(ctx, "a", 1, tag, person, true)
	require.Error(t, err)
	vote, err := api.ApproveIntentActivation(reviewContext(tenantA, "voter", f.now), "a", 1, tag, 1)
	require.NoError(t, err)
	require.Equal(t, "APPROVED", vote.State)
	require.Equal(t, []string{"voter"}, vote.Reviewers)
	again, err := request(tag, person)
	require.NoError(t, err)
	require.Equal(t, vote, again)
	sender := &offerFeed{reviewFeed: api.Seam.(reviewFeed), accept: true}
	api.Seam = sender
	terms, err := api.PrepareIntentExecution(ctx, "a", 1, tag)
	require.NoError(t, err)
	require.Equal(t, "OFFERED", terms.State)
	require.NotEmpty(t, terms.TermsDigest)
	require.Equal(t, a.Digest, sender.got.ReviewDigest)
	api.OutcomePreview = false
	_, err = request(tag, person)
	require.ErrorIs(t, err, ErrSeamUnserved)
	_, err = api.ApproveIntentActivation(ctx, "a", 1, tag, 1)
	require.ErrorIs(t, err, ErrSeamUnserved)
	_, err = api.PrepareIntentExecution(ctx, "a", 1, tag)
	require.ErrorIs(t, err, ErrSeamUnserved)
	withdrawn, err := api.RevokeIntentApproval(ctx, "a", tag, person)
	require.NoError(t, err)
	require.Equal(t, a.Digest, sender.revoked)
	require.Equal(t, "REVOKED", withdrawn.State)
	api.OutcomePreview = true
	f.now = f.now.Add(time.Minute)
	require.NoError(t, api.tickOutcomes(ctx))
	again, err = request(tag, person)
	require.NoError(t, err)
	require.Equal(t, withdrawn, again)
	require.Equal(t, "writer", again.RequestedBy)
	require.Equal(t, vote.Reviewers, again.Reviewers)
}

func TestOutcomeVoteRequiresIndependentRecentSigner(t *testing.T) {
	api, f, _, a, _ := pendingOutcome(t)
	vote := func(who string, at time.Time) error {
		_, err := api.ApproveIntentActivation(reviewContext(tenantA, who, at), "a", 1, "outcome:"+a.Digest, 1)
		return err
	}
	wantCode(t, vote("requester", f.now), CodeIndependentReview)
	wantCode(t, vote(person, f.now), CodeIndependentReview)
	require.True(t, wantCode(t, vote("voter", f.now.Add(-2*time.Hour)), CodeInvalidStanding).StepUpRequired)
	api.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error {
		f.now = f.now.Add(time.Minute)
		return nil
	})
	wantCode(t, vote("voter", f.now.Add(-59*time.Minute-time.Second)), CodeInvalidStanding)
	require.NoError(t, vote("voter", f.now))
}

func TestOutcomeReceiptBindsTenantTokenAndVersion(t *testing.T) {
	api, _, _, a, _ := pendingOutcome(t)
	ctx, tag := tenantCtx(tenantA), "outcome:"+a.Digest
	_, err := api.RequestIntentActivation(ctx, "a", 2, tag, person, false)
	require.Error(t, err)
	_, err = api.PrepareIntentExecution(ctx, "a", 0, tag)
	wantCode(t, err, CodeVersionMismatch)
	_, err = api.ApproveIntentActivation(ctx, "other", 1, tag, 1)
	wantCode(t, err, CodeVersionMismatch)
	_, err = api.RevokeIntentApproval(ctx, "other", tag, person)
	require.Error(t, err)
	saved, err := api.OutcomeReview(ctx, a.Digest)
	require.NoError(t, err)
	require.Nil(t, saved.RevokedAt)
	// Even a local row pointing at another tenant's frozen evidence is unusable.
	other := tenantCtx(tenantB)
	_, err = api.RevokeIntentApproval(other, "a", tag, person)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	a.TenantId = tenantB
	require.NoError(t, api.RDB.DB(other).Create(&a).Error)
	_, err = api.RequestIntentActivation(other, "a", 1, tag, person, false)
	wantCode(t, err, CodeStaleEvidence)
}

func TestOutcomeDeclineOnlyPending(t *testing.T) {
	api, f, _, a, _ := pendingOutcome(t)
	ctx, tag := reviewContext(tenantA, "reviewer", f.now), "outcome:"+a.Digest
	decline := func() (IntentPromotion, error) { return api.DeclineOutcomeReview(ctx, "a", 1, tag, 1) }
	api.OutcomePreview = false
	_, err := decline()
	require.ErrorIs(t, err, ErrSeamUnserved)
	api.OutcomePreview = true
	_, err = api.DeclineOutcomeReview(ctx, "a", 1, a.Digest, 1)
	require.Error(t, err)
	_, err = api.DeclineOutcomeReview(ctx, "a", 1, tag, 2)
	wantCode(t, err, CodeReviewRoundMismatch)
	_, err = api.DeclineOutcomeReview(reviewContext(tenantA, person, f.now), "a", 1, tag, 1)
	wantCode(t, err, CodeIndependentReview)
	got, err := decline()
	require.NoError(t, err)
	require.Equal(t, "REVOKED", got.State)
	require.Empty(t, got.Reviewers)
	row, err := api.OutcomeReview(ctx, a.Digest)
	require.NoError(t, err)
	require.Equal(t, new("reviewer"), row.RevokedBy)
	require.Contains(t, row.Reviews, `"Refused":true`)
	_, err = decline()
	require.Error(t, err)
}

func TestOutcomeCannotDeclineApproved(t *testing.T) {
	api, f, _, sender, _ := approvedOutcome(t)
	tag := "outcome:" + sender.got.ReviewDigest
	_, err := api.DeclineOutcomeReview(reviewContext(tenantA, "other", f.now), "a", 1, tag, 1)
	wantCode(t, err, CodeReviewClosed)
	require.Empty(t, sender.revoked)
}
