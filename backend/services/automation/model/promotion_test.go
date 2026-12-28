// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type promotionStandingFunc func(context.Context, []PromotionSession) error

func (f promotionStandingFunc) CheckIntentReviewers(ctx context.Context, sessions []PromotionSession) ([]PromotionReviewer, error) {
	var out []PromotionReviewer
	for i, session := range sessions {
		out = append(out, PromotionReviewer{session.Principal, fmt.Sprintf("identity-%d", i+1)})
	}
	return out, f(ctx, sessions)
}

func reviewContext(tenant, username string, at time.Time) context.Context {
	return auth.WithClaims(tenantCtx(tenant), &auth.Claims{
		Tenant: tenant, Username: username, TokenType: auth.TokenTypeAccess, SessionID: auth.SessionID(username + "-session"),
		Amr: []string{auth.AmrOTP}, MfaTime: jwt.NewNumericDate(at),
	})
}

func qualifyPromotion(t *testing.T, r *rig) time.Time {
	t.Helper()
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	plan := r.plans()[0]
	start := plan.EvaluatedAt.Add(-25 * time.Hour)
	require.NoError(t, r.st.raw("UPDATE intents SET created_at = ?, shadow_since = ? WHERE id = ?", start, start, r.id))
	require.NoError(t, r.st.raw("UPDATE intent_plans SET evaluated_at = ? WHERE id = ?", start.Add(time.Minute), plan.ID))
	return r.runtime().ObservedAt.Time
}

func promotionWorkflow(t *testing.T, st storage) {
	const requester = "requester@example.test"
	const reviewer = "reviewer@example.test"
	const reviewer2 = "reviewer2@example.test"
	r := newRig(t, st, newFleet(lampsFrom(1, approval.RolloutTwoPersonOver+1, "10")...), "review", spec{})
	api, token, ctx := r.api, r.in.Token, tenantCtx(tenantA)
	installation := "first-installation"
	api.PromotionInstallation = func() (string, error) { return installation, nil }
	policy, err := api.IntentActuationPolicy(ctx)
	require.NoError(t, err)
	require.False(t, policy.Enabled)
	_, err = api.PreviewIntentActivation(ctx, token, 1)
	wantCode(t, err, CodeActuationOff)
	_, err = api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	_, err = api.PreviewIntentActivation(ctx, token, 1)
	wantCode(t, err, CodeShadowDwell)
	observed := qualifyPromotion(t, r)
	const owner = "author@example.test"
	require.NoError(t, st.raw("UPDATE intents SET owner = ? WHERE id = ?", owner, r.id))
	// Everything below must use only stored observations and the reviewer standing reader.
	deviceCalls := len(r.fleet.calls)

	_, err = api.PreviewIntentActivation(ctx, token, 2)
	wantCode(t, err, CodeVersionMismatch)
	_, err = api.PreviewIntentActivation(tenantCtx(tenantB), token, 1)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.NoError(t, st.raw("UPDATE intent_runtime SET observed_at = ? WHERE intent_id = ?", observed.Add(-10*time.Minute), r.id))
	_, err = api.PreviewIntentActivation(ctx, token, 1)
	wantCode(t, err, CodeStaleEvidence)
	require.NoError(t, st.raw("UPDATE intent_runtime SET observed_at = ?, status_epoch = NULL WHERE intent_id = ?", observed, r.id))
	_, err = api.PreviewIntentActivation(ctx, token, 1)
	wantCode(t, err, CodeStaleEvidence)
	require.NoError(t, st.raw("UPDATE intent_runtime SET status_epoch = ? WHERE intent_id = ?", r.in.Epoch, r.id))
	require.NoError(t, st.raw("UPDATE intent_runtime SET observed_at = ?, owner_qualifies = NULL WHERE intent_id = ?", observed, r.id))
	_, err = api.PreviewIntentActivation(ctx, token, 1)
	wantCode(t, err, CodeInvalidStanding)
	require.NoError(t, st.raw("UPDATE intent_runtime SET owner_qualifies = ? WHERE intent_id = ?", true, r.id))
	require.NoError(t, st.raw("UPDATE intent_prune_queue SET journal_from = ? WHERE intent_id = ?", observed, r.id))
	_, err = api.PreviewIntentActivation(ctx, token, 1)
	wantCode(t, err, CodeStaleEvidence)
	require.NoError(t, st.raw("UPDATE intent_prune_queue SET journal_from = NULL WHERE intent_id = ?", r.id))

	preview, err := api.PreviewIntentActivation(ctx, token, 1)
	require.NoError(t, err)
	require.Equal(t, owner, preview.Evidence.Subject.Owner)
	require.Equal(t, person, preview.Evidence.Subject.Publisher)
	require.Equal(t, int32(2), preview.Evidence.Subject.RequiredApprovals)
	require.Equal(t, int32(approval.RolloutTwoPersonOver+1), preview.Evidence.Subject.CohortSize)
	require.Equal(t, 24*time.Hour, preview.Evidence.Report.To.Sub(preview.Evidence.Report.From))
	_, err = api.RequestIntentActivation(ctx, token, 1, promotionDigest([]byte("different report")), requester, false)
	wantCode(t, err, CodePromotionDigestMismatch)
	request, err := api.RequestIntentActivation(ctx, token, 1, preview.Digest, requester, false)
	require.NoError(t, err)
	require.Equal(t, "REQUESTED", request.State)
	read, err := api.IntentApproval(ctx, token, 1, request.Digest)
	require.NoError(t, err)
	require.Equal(t, preview.Evidence, read.Evidence)
	_, err = api.IntentApproval(tenantCtx(tenantB), token, 1, request.Digest)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.RevokeIntentApproval(tenantCtx(tenantB), token, request.Digest, person)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.IntentApproval(ctx, "other-intent", 1, request.Digest)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	rc := reviewContext(tenantA, reviewer, observed)
	_, err = api.ApproveIntentActivation(ctx, token, 1, request.Digest, 1)
	wantCode(t, err, CodeInvalidStanding)
	_, err = api.ApproveIntentActivation(rc, token, 1, request.Digest, 1)
	wantCode(t, err, CodeInvalidStanding)
	checked := 0
	var askedIn []string
	api.PromotionStanding = promotionStandingFunc(func(ctx context.Context, sessions []PromotionSession) error {
		checked = len(sessions)
		tenant, _ := core.TenantFromContext(ctx)
		askedIn = append(askedIn, tenant)
		return nil
	})
	_, err = api.ApproveIntentActivation(reviewContext(tenantA, reviewer, observed.Add(-2*time.Hour)), token, 1, request.Digest, 1)
	wantCode(t, err, CodeInvalidStanding)
	require.Zero(t, checked, "stale step-up must be refused before calling user-management")
	// The service token sent to user-management carries no tenant, so the tenant it asks in is
	// the reviewer's own signed tenant claim. A tenant-B sign-in presented in tenant A's request
	// must be refused before the standing call, never answered in either tenant.
	crossed, _ := auth.ClaimsFromContext(reviewContext(tenantB, reviewer, observed))
	_, err = api.ApproveIntentActivation(auth.WithClaims(tenantCtx(tenantA), crossed), token, 1, request.Digest, 1)
	wantCode(t, err, CodeInvalidStanding)
	require.Zero(t, checked, "a sign-in for another tenant must be refused before calling user-management")
	_, err = api.ApproveIntentActivation(reviewContext(tenantB, reviewer, observed), token, 1, request.Digest, 1)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.ApproveIntentActivation(rc, token, 2, request.Digest, 1)
	wantCode(t, err, CodeVersionMismatch)
	_, err = api.ApproveIntentActivation(rc, token, 1, request.Digest, 2)
	wantCode(t, err, CodeReviewRoundMismatch)
	_, err = api.ApproveIntentActivation(reviewContext(tenantA, requester, observed), token, 1, request.Digest, 1)
	wantCode(t, err, CodeIndependentReview)
	_, err = api.ApproveIntentActivation(reviewContext(tenantA, owner, observed), token, 1, request.Digest, 1)
	wantCode(t, err, CodeIndependentReview)
	_, err = api.ApproveIntentActivation(reviewContext(tenantA, person, observed), token, 1, request.Digest, 1)
	wantCode(t, err, CodeIndependentReview)
	api.Execution = &executorFake{}
	_, err = api.SetIntentActuationPolicy(ctx, false, person)
	require.NoError(t, err)
	_, err = api.ApproveIntentActivation(rc, token, 1, request.Digest, 1)
	wantCode(t, err, CodeActuationOff)

	_, err = api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	_, err = api.ApproveIntentActivation(rc, token, 1, request.Digest, 1)
	wantCode(t, err, CodeStaleEvidence)
	preview, err = api.PreviewIntentActivation(ctx, token, 1)
	require.NoError(t, err)
	require.NotEqual(t, request.Digest, preview.Digest)
	request, err = api.RequestIntentActivation(ctx, token, 1, preview.Digest, requester, false)
	require.NoError(t, err)

	first, err := api.ApproveIntentActivation(rc, token, 1, request.Digest, 1)
	require.NoError(t, err)
	require.Equal(t, 1, checked)
	require.NotEmpty(t, askedIn)
	for _, tenant := range askedIn {
		require.Equal(t, tenantA, tenant, "standing is asked only in the reviewer's own tenant")
	}
	require.Equal(t, "REQUESTED", first.State)
	require.Nil(t, first.ExpiresAt)
	require.Equal(t, []string{reviewer}, first.Reviewers)
	_, err = api.ApproveIntentActivation(rc, token, 1, request.Digest, 1)
	wantCode(t, err, CodeIndependentReview)

	api.PromotionStanding = promotionStandingFunc(func(_ context.Context, sessions []PromotionSession) error {
		require.Len(t, sessions, 2)
		return errors.New("the first reviewer has lost standing")
	})
	rc2 := reviewContext(tenantA, reviewer2, observed)
	_, err = api.ApproveIntentActivation(rc2, token, 1, request.Digest, 1)
	wantCode(t, err, CodeInvalidStanding)
	api.PromotionStanding = promotionStandingFunc(func(_ context.Context, sessions []PromotionSession) error {
		require.Equal(t, []PromotionSession{{Principal: reviewer2, Sid: reviewer2 + "-session"}, {Principal: reviewer, Sid: reviewer + "-session"}}, sessions)
		return nil
	})
	approved, err := api.ApproveIntentActivation(rc2, token, 1, request.Digest, 1)
	require.NoError(t, err)
	require.Equal(t, "APPROVED", approved.State)
	require.NotNil(t, approved.ExpiresAt)
	require.WithinDuration(t, time.Now().Add(7*24*time.Hour), *approved.ExpiresAt, time.Minute)
	readInstallation := api.PromotionInstallation
	api.PromotionInstallation = func() (string, error) { return "", errors.New("credential read failed") }
	_, err = api.IntentApproval(ctx, token, 1, request.Digest)
	wantCode(t, err, CodeDependencyUnavailable)
	api.PromotionInstallation = readInstallation
	recovered, err := api.IntentApproval(ctx, token, 1, request.Digest)
	require.NoError(t, err)
	require.Equal(t, "APPROVED", recovered.State)

	installation = "re-enabled-installation"
	policy, err = api.IntentActuationPolicy(ctx)
	require.NoError(t, err)
	require.False(t, policy.Enabled, "a re-enabled automation area needs a new tenant opt-in")
	_, err = api.PreviewIntentActivation(ctx, token, 1)
	wantCode(t, err, CodeActuationOff)
	revoked, err := api.RevokeIntentApproval(ctx, token, request.Digest, person)
	require.NoError(t, err)
	require.Equal(t, "REVOKED", revoked.State)
	_, err = api.ApproveIntentActivation(rc2, token, 1, request.Digest, 1)
	wantCode(t, err, CodeReviewClosed)
	_, err = api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	_, err = api.RequestIntentActivation(ctx, token, 1, request.Digest, requester, true)
	wantCode(t, err, CodeStaleEvidence)

	fresh, err := api.PreviewIntentActivation(ctx, token, 1)
	require.NoError(t, err)
	pending, err := api.RequestIntentActivation(ctx, token, 1, fresh.Digest, requester, false)
	require.NoError(t, err)
	_, err = api.RevokeIntentApproval(ctx, token, pending.Digest, person)
	require.NoError(t, err)
	_, err = api.ApproveIntentActivation(rc, token, 1, pending.Digest, 1)
	wantCode(t, err, CodeReviewClosed)

	current := reread(t, api, tenantA, token)
	require.Equal(t, string(intent.LifecycleShadow), current.Lifecycle)
	require.Equal(t, r.in.PublishedVersion, current.PublishedVersion)
	require.Equal(t, r.in.Epoch, current.Epoch)
	require.Len(t, r.fleet.calls, deviceCalls, "promotion must never call any device seam")
	require.Len(t, r.plans(), 1, "review never queues or changes an evaluation")
}

func TestPromotionIncludesFinalObservation(t *testing.T) {
	st := sqliteStorage(t)
	r := newRig(t, st, mixedFleet(), "last-minute", spec{})
	observed := minutes(59).Add(59 * time.Second)
	r.api.Now = func() time.Time { return observed }
	r.api.PromotionInstallation = func() (string, error) { return "installation", nil }
	ctx := tenantCtx(tenantA)
	_, err := r.api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	start := observed.Add(-26 * time.Hour)
	require.NoError(t, st.raw("UPDATE intents SET created_at = ?, shadow_since = ? WHERE id = ?", start, start, r.id))
	r.api.Now = func() time.Time { return observed.Add(time.Second) }
	preview, err := r.api.PreviewIntentActivation(ctx, r.in.Token, 1)
	require.NoError(t, err)
	report := preview.Evidence.Report
	require.Equal(t, observed.Add(time.Microsecond), report.To)
	require.Equal(t, promotionDwell, report.To.Sub(report.From))
	require.EqualValues(t, 1, report.PlansRecorded)
	require.Equal(t, []CodeCount{{Code: OwnerStandingQualifies, Count: 1}}, report.OwnerStandingChanges)
}

func TestPromotionRechecksAfterStanding(t *testing.T) {
	for _, tc := range []struct{ change, code string }{
		{"completion", CodeStaleEvidence},
		{"opt out", CodeActuationOff},
		{"suspend", CodeNotInState},
	} {
		t.Run(tc.change, func(t *testing.T) {
			st := sqliteStorage(t)
			r := newRig(t, st, mixedFleet(), "in-flight", spec{})
			api, ctx, token := r.api, tenantCtx(tenantA), r.in.Token
			api.PromotionInstallation = func() (string, error) { return "installation", nil }
			_, err := api.SetIntentActuationPolicy(ctx, true, person)
			require.NoError(t, err)
			at := qualifyPromotion(t, r)
			preview, err := api.PreviewIntentActivation(ctx, token, 1)
			require.NoError(t, err)
			request, err := api.RequestIntentActivation(ctx, token, 1, preview.Digest, person, false)
			require.NoError(t, err)
			// Commit a concurrent change while approval is outside the write transaction.
			api.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error {
				switch tc.change {
				case "completion":
					_, err := api.CompleteEvaluation(ctx, r.claim(), outcome(intent.OutcomeDiscarded))
					require.NoError(t, err)
				case "opt out":
					api.Execution = &executorFake{}
					_, err := api.SetIntentActuationPolicy(ctx, false, person)
					require.NoError(t, err)
				case "suspend":
					_, err := api.Suspend(ctx, token, nil, person)
					require.NoError(t, err)
				}
				return nil
			})
			_, err = api.ApproveIntentActivation(reviewContext(tenantA, "reviewer@example.test", at), token, 1, request.Digest, request.Round)
			wantCode(t, err, tc.code)
			saved, err := api.IntentApproval(ctx, token, 1, request.Digest)
			require.NoError(t, err)
			require.Empty(t, saved.Reviewers)
		})
	}
}

func TestPromotionRenewsOnlyTheSameSubject(t *testing.T) {
	st := sqliteStorage(t)
	r := newRig(t, st, mixedFleet(), "renew", spec{})
	at := qualifyPromotion(t, r).Add(time.Microsecond)
	api, ctx := r.api, tenantCtx(tenantA)
	api.Now = func() time.Time { return at }
	api.PromotionInstallation = func() (string, error) { return "installation", nil }
	api.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error { return nil })
	_, err := api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	preview, err := api.PreviewIntentActivation(ctx, r.in.Token, 1)
	require.NoError(t, err)
	require.Equal(t, int32(1), preview.Evidence.Subject.RequiredApprovals)
	const requester = "requester@example.test"
	const reviewer = "reviewer@example.test"
	request, err := api.RequestIntentActivation(ctx, r.in.Token, 1, preview.Digest, requester, false)
	require.NoError(t, err)
	approved, err := api.ApproveIntentActivation(reviewContext(tenantA, reviewer, at), r.in.Token, 1, request.Digest, 1)
	require.NoError(t, err)
	require.Equal(t, "APPROVED", approved.State)
	require.Equal(t, at.Add(7*24*time.Hour), *approved.ExpiresAt)
	_, err = api.RequestIntentActivation(ctx, r.in.Token, 1, request.Digest, requester, true)
	wantCode(t, err, CodeReviewClosed)

	at = at.Add(7 * 24 * time.Hour)
	require.NoError(t, st.raw("UPDATE intent_runtime SET observed_at = ? WHERE intent_id = ?", at, r.id))
	read, err := api.IntentApproval(ctx, r.in.Token, 1, request.Digest)
	require.NoError(t, err)
	require.Equal(t, "EXPIRED", read.State)
	renewed, err := api.RequestIntentActivation(ctx, r.in.Token, 1, request.Digest, requester, true)
	require.NoError(t, err)
	require.Equal(t, request.Digest, renewed.Digest)
	require.Equal(t, int32(2), renewed.Round)
	require.Empty(t, renewed.Reviewers)
	require.Nil(t, renewed.ExpiresAt)
	_, err = api.ApproveIntentActivation(reviewContext(tenantA, reviewer, at), r.in.Token, 1, request.Digest, 1)
	wantCode(t, err, CodeReviewRoundMismatch)
	_, err = api.ApproveIntentActivation(reviewContext(tenantA, reviewer, at), r.in.Token, 1, request.Digest, 2)
	require.NoError(t, err)

	// A successfully completed observation with a changed cohort cannot renew the old digest.
	at = at.Add(7 * 24 * time.Hour)
	plan := r.plans()[0]
	members, err := intent.EncodeMemberSet([]int64{1, 2, 3, 4, 9})
	require.NoError(t, err)
	require.NoError(t, st.raw("UPDATE intent_runtime SET observed_at = ?, last_member_ids = ? WHERE intent_id = ?", at, members, r.id))
	_, err = api.RequestIntentActivation(ctx, r.in.Token, 1, request.Digest, requester, true)
	wantCode(t, err, CodeStaleEvidence)

	// Keep the original evidence current and move to the absolute lifetime ceiling.
	at = at.Add(71 * 24 * time.Hour)
	require.NoError(t, st.raw("UPDATE intent_runtime SET observed_at = ?, last_member_ids = ?, last_plan_id = ? WHERE intent_id = ?",
		at, preview.Evidence.Subject.Members, plan.ID, r.id))
	_, err = api.RequestIntentActivation(ctx, r.in.Token, 1, request.Digest, requester, true)
	wantCode(t, err, CodeReviewClosed)

	var row promotionRow
	require.NoError(t, api.RDB.DB(ctx).Where("tenant_id = ? AND digest = ?", tenantA, request.Digest).Take(&row).Error)
	var rounds []promotionRound
	require.NoError(t, json.Unmarshal([]byte(row.Reviews), &rounds))
	require.Len(t, rounds, 2)
	require.Equal(t, approved.Reviewers[0], rounds[1].Votes[0].Principal)
}

func TestPromotionExcludesAllDraftWriters(t *testing.T) {
	st := sqliteStorage(t)
	r := newRig(t, st, mixedFleet(), "draft-writers", spec{})
	api, ctx, token := r.api, tenantCtx(tenantA), r.in.Token
	const first = "first-writer@example.test"
	const last = "last-writer@example.test"
	draft, err := api.ReplaceDraft(ctx, token, string(doc(spec{value: "41"})), r.in.DraftDigest.String, first)
	require.NoError(t, err)
	draft, err = api.ReplaceDraft(ctx, token, string(doc(spec{value: "42"})), draft.DraftDigest.String, last)
	require.NoError(t, err)
	r.in, err = api.Publish(ctx, token, draft.DraftDigest.String, "publisher@example.test")
	require.NoError(t, err)
	api.PromotionInstallation = func() (string, error) { return "installation", nil }
	api.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error { return nil })
	_, err = api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	at := qualifyPromotion(t, r)
	preview, err := api.PreviewIntentActivation(ctx, token, 2)
	require.NoError(t, err)
	request, err := api.RequestIntentActivation(ctx, token, 2, preview.Digest, "requester@example.test", false)
	require.NoError(t, err)
	for _, author := range []string{first, last} {
		_, err = api.ApproveIntentActivation(reviewContext(tenantA, author, at), token, 2, request.Digest, 1)
		wantCode(t, err, CodeIndependentReview)
	}
	saved, err := api.IntentApproval(ctx, token, 2, request.Digest)
	require.NoError(t, err)
	require.Empty(t, saved.Reviewers)
	_, err = api.ApproveIntentActivation(reviewContext(tenantA, "independent@example.test", at), token, 2, request.Digest, 1)
	require.NoError(t, err)
}

func TestPromotionRefusesReturningPlan(t *testing.T) {
	st := sqliteStorage(t)
	r := newRig(t, st, mixedFleet(), "returning-plan", spec{})
	api, ctx, token := r.api, tenantCtx(tenantA), r.in.Token
	api.PromotionInstallation = func() (string, error) { return "installation", nil }
	api.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error { return nil })
	_, err := api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	at := qualifyPromotion(t, r)
	preview, err := api.PreviewIntentActivation(ctx, token, 1)
	require.NoError(t, err)
	request, err := api.RequestIntentActivation(ctx, token, 1, preview.Digest, person, false)
	require.NoError(t, err)
	original := r.runtime().LastPlanId
	require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
	require.Equal(t, original, r.runtime().LastPlanId)
	r.fleet.set(func(f *fleet) { f.lamps = lampsFrom(11, 5, "10") })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	r.fleet.set(func(f *fleet) { f.lamps = mixedFleet().lamps })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	require.NotEqual(t, original, r.runtime().LastPlanId)
	current, err := api.PreviewIntentActivation(ctx, token, 1)
	require.NoError(t, err)
	require.Equal(t, preview.Evidence.Subject.ObservationDigest, current.Evidence.Subject.ObservationDigest)
	require.Equal(t, preview.Evidence.Subject.PlanDigest, current.Evidence.Subject.PlanDigest)
	_, err = api.ApproveIntentActivation(reviewContext(tenantA, "reviewer@example.test", at), token, 1, request.Digest, 1)
	wantCode(t, err, CodeStaleEvidence)
	_, err = api.RequestIntentActivation(ctx, token, 1, request.Digest, person, true)
	wantCode(t, err, CodeStaleEvidence)
}

func TestPromotionRecordsWhenStandingWasChecked(t *testing.T) {
	st := sqliteStorage(t)
	r := newRig(t, st, mixedFleet(), "standing-time", spec{})
	api, ctx, token := r.api, tenantCtx(tenantA), r.in.Token
	at := qualifyPromotion(t, r).Add(time.Microsecond)
	var afterCheck bool
	var elapsed time.Duration
	api.Now = func() time.Time {
		now := at.Add(elapsed)
		if afterCheck {
			elapsed += time.Second
		}
		return now
	}
	api.PromotionInstallation = func() (string, error) { return "installation", nil }
	api.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error {
		afterCheck = true
		return nil
	})
	_, err := api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	preview, err := api.PreviewIntentActivation(ctx, token, 1)
	require.NoError(t, err)
	request, err := api.RequestIntentActivation(ctx, token, 1, preview.Digest, person, false)
	require.NoError(t, err)
	_, err = api.ApproveIntentActivation(reviewContext(tenantA, "reviewer@example.test", at), token, 1, request.Digest, 1)
	require.NoError(t, err)
	row, _, rounds, err := loadPromotion(api.RDB.DB(ctx), tenantA, token, request.Digest)
	require.NoError(t, err)
	var history []struct {
		Votes []struct{ StandingCheckedAt time.Time }
	}
	require.NoError(t, json.Unmarshal([]byte(row.Reviews), &history))
	require.Len(t, history, 1)
	require.Len(t, history[0].Votes, 1)
	require.True(t, at.Equal(history[0].Votes[0].StandingCheckedAt))
	require.True(t, rounds[0].Votes[0].At.After(history[0].Votes[0].StandingCheckedAt))
}

func TestPromotionKeepsApprovalVisibleDuringRenewal(t *testing.T) {
	st := sqliteStorage(t)
	r := newRig(t, st, mixedFleet(), "renewal-overlap", spec{})
	api, ctx, token := r.api, tenantCtx(tenantA), r.in.Token
	at := qualifyPromotion(t, r).Add(time.Microsecond)
	api.Now = func() time.Time { return at }
	api.PromotionInstallation = func() (string, error) { return "installation", nil }
	api.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error { return nil })
	_, err := api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	preview, err := api.PreviewIntentActivation(ctx, token, 1)
	require.NoError(t, err)
	request, err := api.RequestIntentActivation(ctx, token, 1, preview.Digest, person, false)
	require.NoError(t, err)
	approved, err := api.ApproveIntentActivation(reviewContext(tenantA, "reviewer@example.test", at), token, 1, request.Digest, 1)
	require.NoError(t, err)
	at = at.Add(6 * 24 * time.Hour)
	require.NoError(t, st.raw("UPDATE intent_runtime SET observed_at = ? WHERE intent_id = ?", at, r.id))
	pending, err := api.RequestIntentActivation(ctx, token, 1, request.Digest, person, true)
	require.NoError(t, err)
	assertPrior := func(receipt IntentPromotion, expected *time.Time) {
		t.Helper()
		data, err := json.Marshal(receipt)
		require.NoError(t, err)
		var actual struct {
			PriorApproval *struct {
				Round     int32
				ExpiresAt time.Time
				Reviewers []string
			}
		}
		require.NoError(t, json.Unmarshal(data, &actual))
		if expected == nil {
			require.Nil(t, actual.PriorApproval)
			return
		}
		require.NotNil(t, actual.PriorApproval)
		require.EqualValues(t, 1, actual.PriorApproval.Round)
		require.Equal(t, *expected, actual.PriorApproval.ExpiresAt)
		require.Equal(t, approved.Reviewers, actual.PriorApproval.Reviewers)
	}
	require.Equal(t, "REQUESTED", pending.State)
	require.EqualValues(t, 2, pending.Round)
	assertPrior(pending, approved.ExpiresAt)
	read, err := api.IntentApproval(ctx, token, 1, request.Digest)
	require.NoError(t, err)
	assertPrior(read, approved.ExpiresAt)

	_, err = api.Suspend(ctx, token, nil, person)
	require.NoError(t, err)
	read, err = api.IntentApproval(ctx, token, 1, request.Digest)
	require.NoError(t, err)
	require.Equal(t, "EXPIRED", read.State)
	assertPrior(read, nil)
	revoked, err := api.RevokeIntentApproval(ctx, token, request.Digest, person)
	require.NoError(t, err)
	require.Equal(t, "REVOKED", revoked.State)
	assertPrior(revoked, nil)
}

func TestPromotionRevokingALiveRenewalEndsTheEarlierApprovalToo(t *testing.T) {
	st := sqliteStorage(t)
	r := newRig(t, st, mixedFleet(), "renewal-revoke", spec{})
	api, ctx, token := r.api, tenantCtx(tenantA), r.in.Token
	at := qualifyPromotion(t, r).Add(time.Microsecond)
	api.Now = func() time.Time { return at }
	api.PromotionInstallation = func() (string, error) { return "installation", nil }
	api.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error { return nil })
	_, err := api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	preview, err := api.PreviewIntentActivation(ctx, token, 1)
	require.NoError(t, err)
	request, err := api.RequestIntentActivation(ctx, token, 1, preview.Digest, person, false)
	require.NoError(t, err)
	_, err = api.ApproveIntentActivation(reviewContext(tenantA, "reviewer@example.test", at), token, 1, request.Digest, 1)
	require.NoError(t, err)
	at = at.Add(6 * 24 * time.Hour)
	require.NoError(t, st.raw("UPDATE intent_runtime SET observed_at = ? WHERE intent_id = ?", at, r.id))
	pending, err := api.RequestIntentActivation(ctx, token, 1, request.Digest, person, true)
	require.NoError(t, err)
	require.Equal(t, "REQUESTED", pending.State)
	require.NotNil(t, pending.PriorApproval, "the earlier approval is still in effect beside the renewal")
	revoked, err := api.RevokeIntentApproval(ctx, token, request.Digest, person)
	require.NoError(t, err)
	require.Equal(t, "REVOKED", revoked.State)
	require.Nil(t, revoked.PriorApproval, "revoking the live renewal ends the earlier approval too")
	read, err := api.IntentApproval(ctx, token, 1, request.Digest)
	require.NoError(t, err)
	require.Equal(t, "REVOKED", read.State)
	require.Nil(t, read.PriorApproval)
}

func TestPromotionRejectsLegacyDraftAuthorship(t *testing.T) {
	promotionRejectsLegacyDraftAuthorship(t, sqliteStorage(t))
}

func promotionRejectsLegacyDraftAuthorship(t *testing.T, st storage) {
	t.Helper()
	r := newRig(t, st, mixedFleet(), "legacy-authorship", spec{})
	api, ctx, token := r.api, tenantCtx(tenantA), r.in.Token
	api.PromotionInstallation = func() (string, error) { return "installation", nil }
	_, err := api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	draft, err := api.ReplaceDraft(ctx, token, string(doc(spec{value: "41"})), r.in.DraftDigest.String, person)
	require.NoError(t, err)
	// The old pod's SQL omits draft_authors. Returning to the original digest
	// would fool a comparison of the two digest values at publication.
	for _, next := range []struct{ spec, digest string }{
		{r.in.DraftSpec.String, r.in.DraftDigest.String},
		{draft.DraftSpec.String, draft.DraftDigest.String},
	} {
		require.NoError(t, st.raw("UPDATE intents SET draft_spec = ?, draft_digest = ? WHERE id = ?", next.spec, next.digest, r.id))
	}
	r.in, err = api.Publish(ctx, token, draft.DraftDigest.String, person)
	require.NoError(t, err)
	qualifyPromotion(t, r)
	_, err = api.PreviewIntentActivation(ctx, token, 2)
	wantCode(t, err, CodeUnknownAuthors)

	// The publication closes that draft history. An attributable draft after
	// that boundary can be reviewed after it is published and observed.
	draft, err = api.ReplaceDraft(ctx, token, string(doc(spec{value: "42"})), r.in.DraftDigest.String, person)
	require.NoError(t, err)
	r.in, err = api.Publish(ctx, token, draft.DraftDigest.String, person)
	require.NoError(t, err)
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	rt := r.runtime()
	require.NoError(t, st.raw("UPDATE intents SET shadow_since = ? WHERE id = ?", rt.ObservedAt.Time.Add(-25*time.Hour), r.id))
	_, err = api.PreviewIntentActivation(ctx, token, 3)
	require.NoError(t, err)
}
