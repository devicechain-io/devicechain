// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

// executorFake is device-management's side: it answers state and records what it was sent.
type executorFake struct {
	state  *ExecutionState
	err    error
	reads  int
	offers []ExecutionOffer
	waves  []ExecutionWave
}

func (f *executorFake) Execution(context.Context, string) (*ExecutionState, error) {
	f.reads++
	return f.state, f.err
}

func (f *executorFake) OfferExecution(_ context.Context, o ExecutionOffer) (*ExecutionState, error) {
	f.offers = append(f.offers, o)
	return &ExecutionState{State: "OFFERED", TermsDigest: "terms", ApprovalDigest: o.ApprovalDigest, ApprovalRound: o.ApprovalRound}, nil
}

func (f *executorFake) RunWave(_ context.Context, w ExecutionWave) (string, error) {
	f.waves = append(f.waves, w)
	return "", nil
}

type executionRig struct {
	*rig
	exec      *executorFake
	at        time.Time
	digest    string
	qualified error
}

// approvedRig is an intent whose version 1 one reviewer approved, with device-management saying it acts.
func approvedRig(t *testing.T) *executionRig {
	t.Helper()
	r := &executionRig{rig: newRig(t, sqliteStorage(t), mixedFleet(), "acts", spec{}), exec: &executorFake{}}
	r.at = qualifyPromotion(t, r.rig).Add(time.Microsecond)
	ctx := tenantCtx(tenantA)
	r.api.Now = func() time.Time { return r.at }
	r.api.PromotionInstallation = func() (string, error) { return "installation", nil }
	r.api.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error { return r.qualified })
	r.api.Execution = r.exec
	_, err := r.api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	preview, err := r.api.PreviewIntentActivation(ctx, r.in.Token, 1)
	require.NoError(t, err)
	r.digest = preview.Digest
	_, err = r.api.RequestIntentActivation(ctx, r.in.Token, 1, r.digest, "requester@example.test", false)
	require.NoError(t, err)
	r.exec.state = &ExecutionState{State: executionActive, TermsDigest: "terms", ApprovalDigest: r.digest, ApprovalRound: 1}
	return r
}

func (r *executionRig) approve() {
	r.t.Helper()
	got, err := r.api.ApproveIntentActivation(reviewContext(tenantA, "reviewer@example.test", r.at), r.in.Token, 1, r.digest, 1)
	require.NoError(r.t, err)
	require.Equal(r.t, "APPROVED", got.State)
}

// wave asks for one and returns what device-management was sent, or nil.
func (r *executionRig) wave() *ExecutionWave {
	r.t.Helper()
	r.exec.waves = nil
	_, err := r.api.requestWave(context.Background(), TickCandidate{TenantID: tenantA, IntentID: r.id})
	require.NoError(r.t, err)
	if len(r.exec.waves) == 0 {
		return nil
	}
	require.Len(r.t, r.exec.waves, 1)
	return &r.exec.waves[0]
}

func TestOnlyACurrentApprovalIsHandedOver(t *testing.T) {
	r := approvedRig(t)
	ctx := tenantCtx(tenantA)
	_, err := r.api.PrepareIntentExecution(ctx, r.in.Token, 1, r.digest)
	wantCode(t, err, CodeApprovalNotCurrent)
	require.Empty(t, r.exec.offers)

	r.approve()
	r.qualified = errors.New("a reviewer lost the role")
	_, err = r.api.PrepareIntentExecution(ctx, r.in.Token, 1, r.digest)
	wantCode(t, err, CodeInvalidStanding)
	require.Empty(t, r.exec.offers)

	r.qualified = nil
	require.NoError(t, r.st.raw("UPDATE intent_runtime SET last_plan_id = last_plan_id + 1 WHERE intent_id = ?", r.id))
	_, err = r.api.PrepareIntentExecution(ctx, r.in.Token, 1, r.digest)
	wantCode(t, err, CodeApprovalNotCurrent)
	require.Empty(t, r.exec.offers, "the plan people reviewed is no longer the intent's plan")
	require.NoError(t, r.st.raw("UPDATE intent_runtime SET last_plan_id = last_plan_id - 1 WHERE intent_id = ?", r.id))

	state, err := r.api.PrepareIntentExecution(ctx, r.in.Token, 1, r.digest)
	require.NoError(t, err)
	require.Equal(t, "OFFERED", state.State)
	require.Len(t, r.exec.offers, 1)
	o := r.exec.offers[0]
	require.Equal(t, r.id, o.IntentID)
	require.Equal(t, int32(1), o.Version)
	require.Equal(t, r.in.Epoch, o.Epoch)
	require.Equal(t, r.digest, o.ApprovalDigest)
	require.Equal(t, int32(1), o.ApprovalRound)
	require.Equal(t, r.at.Add(7*24*time.Hour), o.ExpiresAt)
	members, err := intent.DecodeMemberSet(o.Members)
	require.NoError(t, err)
	require.NotEmpty(t, members)
	digest, err := publishedDigestOf(r.api.RDB.DB(ctx), r.in)
	require.NoError(t, err)
	require.Equal(t, digest, o.SpecDigest)

	r.at = r.at.Add(7 * 24 * time.Hour)
	_, err = r.api.PrepareIntentExecution(ctx, r.in.Token, 1, r.digest)
	require.Error(t, err, "the approval ran out")
	require.Len(t, r.exec.offers, 1)
}

func TestAWaveCarriesTheApprovalOfTheExactVersion(t *testing.T) {
	r := approvedRig(t)
	r.approve()
	w := r.wave()
	require.NotNil(t, w)
	require.True(t, w.Standing)
	require.Equal(t, r.digest, w.ApprovalDigest)
	require.Equal(t, int32(1), w.Version)
	require.Equal(t, r.in.Epoch, w.Epoch)
	require.NotEmpty(t, w.SpecDigest)
}

func TestAnApprovalThatNoLongerStandsIsReported(t *testing.T) {
	set := func(sql string) func(*testing.T, *executionRig) {
		return func(t *testing.T, r *executionRig) { require.NoError(t, r.st.raw(sql, r.id)) }
	}
	for name, change := range map[string]func(*testing.T, *executionRig){
		"revoked": func(t *testing.T, r *executionRig) {
			_, err := r.api.RevokeIntentApproval(tenantCtx(tenantA), r.in.Token, r.digest, person)
			require.NoError(t, err)
		},
		"expired": func(_ *testing.T, r *executionRig) { r.at = r.at.Add(7 * 24 * time.Hour) },
		"another opt-in": func(t *testing.T, r *executionRig) {
			for _, on := range []bool{false, true} {
				_, err := r.api.SetIntentActuationPolicy(tenantCtx(tenantA), on, person)
				require.NoError(t, err)
			}
		},
		"opted out": func(t *testing.T, r *executionRig) {
			_, err := r.api.SetIntentActuationPolicy(tenantCtx(tenantA), false, person)
			require.NoError(t, err)
		},
		"another installation": func(_ *testing.T, r *executionRig) {
			r.api.PromotionInstallation = func() (string, error) { return "another", nil }
		},
		"another version": set("UPDATE intents SET published_version = 2 WHERE id = ?"),
		"another epoch":   set("UPDATE intents SET epoch = epoch + 1 WHERE id = ?"),
		"suspended":       set("UPDATE intents SET lifecycle = 'SUSPENDED' WHERE id = ?"),
		"owner lost":      set("UPDATE intent_runtime SET owner_qualifies = false WHERE intent_id = ?"),
		"another round":   func(_ *testing.T, r *executionRig) { r.exec.state.ApprovalRound = 2 },
		"another digest":  func(_ *testing.T, r *executionRig) { r.exec.state.ApprovalDigest = promotionDigest([]byte("another")) },
	} {
		t.Run(name, func(t *testing.T) {
			r := approvedRig(t)
			r.approve()
			if name == "another version" {
				db := r.api.RDB.DB(tenantCtx(tenantA))
				v, err := versionOf(db, tenantA, r.id, 1)
				require.NoError(t, err)
				v.ID, v.Version = 0, 2
				require.NoError(t, db.Create(v).Error)
			}
			change(t, r)
			w := r.wave()
			require.NotNil(t, w, "device-management must hear of it, to stop the intent")
			require.False(t, w.Standing)
		})
	}
}

func TestNoWaveIsAskedForWithoutPermission(t *testing.T) {
	t.Run("a tenant that never opted in is not even asked about", func(t *testing.T) {
		r := newRig(t, sqliteStorage(t), mixedFleet(), "quiet", spec{})
		require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
		exec := &executorFake{state: &ExecutionState{State: executionActive}}
		r.api.Execution = exec
		_, err := r.api.requestWave(context.Background(), TickCandidate{TenantID: tenantA, IntentID: r.id})
		require.NoError(t, err)
		require.Zero(t, exec.reads)
		require.Empty(t, exec.waves)
	})
	r := approvedRig(t)
	r.approve()
	for _, state := range []*ExecutionState{nil, {State: "OFFERED"}, {State: "STOPPED"}} {
		r.exec.state = state
		require.Nil(t, r.wave())
	}
	r.exec.state = &ExecutionState{State: executionActive, ApprovalDigest: r.digest, ApprovalRound: 1}
	require.NoError(t, r.st.raw("UPDATE intent_runtime SET owner_qualifies = NULL WHERE intent_id = ?", r.id))
	require.Nil(t, r.wave(), "an unknown owner standing asks for nothing")

	r.exec.err = errors.New("unreachable")
	_, err := r.api.requestWave(context.Background(), TickCandidate{TenantID: tenantA, IntentID: r.id})
	require.Error(t, err)
}

func TestOnlyACompletedEvaluationAsksForAWave(t *testing.T) {
	require.True(t, waveDue(Evaluation{Outcome: intent.OutcomeRecorded}, nil))
	require.True(t, waveDue(Evaluation{Outcome: intent.OutcomeUnchanged}, nil))
	require.False(t, waveDue(Evaluation{Outcome: intent.OutcomeRecorded}, errors.New("no")))
	require.False(t, waveDue(Evaluation{Outcome: intent.OutcomeDependencyFailure}, nil))
	require.False(t, waveDue(Evaluation{Outcome: intent.OutcomeRecorded, Result: CompleteResult{Parked: true}}, nil))
	require.False(t, waveDue(Evaluation{Outcome: intent.OutcomeRecorded, Result: CompleteResult{EpochMoved: true}}, nil))
}
