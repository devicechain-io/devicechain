// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

// executorFake is device-management's side: it lists permits and records what it was sent.
type executorFake struct {
	outcome OutcomePermit
	replies []wave
	missing error
	permits []ExecutionPermit
	err     error
	reads   int
	offers  []ExecutionOffer
	waves   []wave
	// budget is how many calls of one pass get an answer. 0 is no limit.
	budget    int
	sick      map[string]bool
	withdrawn [][]string
	lost      error  // the acknowledgment of a withdrawal
	listed    func() // runs once the permits were read
	// The owner's standing now: qualified, unless lost, unknown or unreachable.
	ownerLost, ownerUnknown bool
	ownerErr                error
	owners                  []string // whom each call asked about
}

func (f *executorFake) Standing(_ context.Context, principal string) (StandingAnswer, error) {
	f.owners = append(f.owners, principal)
	if f.ownerUnknown || f.ownerErr != nil {
		return StandingAnswer{}, f.ownerErr
	}
	return StandingAnswer{Qualifies: ptr(!f.ownerLost)}, nil
}

type wave struct{ permit, stop string }

func (f *executorFake) OutcomePermits(context.Context, string) ([]OutcomePermit, string, error) {
	if f.outcome.PermitID == "" {
		return nil, "", f.missing
	}
	return []OutcomePermit{f.outcome}, "", f.missing
}

func (f *executorFake) ConfirmOutcomePermit(_ context.Context, p OutcomePermit, reason string) error {
	f.replies = append(f.replies, wave{p.PermitID, reason})
	return f.lost
}

func (f *executorFake) Permits(context.Context) ([]ExecutionPermit, error) {
	f.reads++
	if listed := f.listed; listed != nil {
		f.listed = nil
		listed()
	}
	return f.permits, f.err
}

func (f *executorFake) OfferExecution(_ context.Context, o ExecutionOffer) (*ExecutionState, error) {
	f.offers = append(f.offers, o)
	return &ExecutionState{State: "OFFERED", TermsDigest: "terms"}, nil
}

func (f *executorFake) RunWave(_ context.Context, permit, stop string) (string, error) {
	if f.budget > 0 && len(f.waves) >= f.budget {
		return "", context.DeadlineExceeded
	}
	f.waves = append(f.waves, wave{permit, stop})
	if f.sick[permit] {
		return "", errors.New("a reviewer's standing timed out")
	}
	return "", nil
}

func (f *executorFake) WithdrawPermits(_ context.Context, permits []string) error {
	f.withdrawn = append(f.withdrawn, permits)
	return f.lost
}

type executionRig struct {
	*rig
	exec      *executorFake
	at        time.Time
	digest    string
	qualified error
}

// approvedRig is an intent whose version 1 one reviewer approved, with a permit open in device-management.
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
	r.exec.permits = []ExecutionPermit{{ID: "4", Token: r.in.Token, ApprovalDigest: r.digest, ApprovalRound: 1}}
	return r
}

func (r *executionRig) approve() {
	r.t.Helper()
	got, err := r.api.ApproveIntentActivation(reviewContext(tenantA, "reviewer@example.test", r.at), r.in.Token, 1, r.digest, 1)
	require.NoError(r.t, err)
	require.Equal(r.t, "APPROVED", got.State)
}

// confirm runs one pass and returns what device-management was told.
func (r *executionRig) confirm() []wave {
	r.t.Helper()
	r.exec.waves = nil
	require.NoError(r.t, r.api.ConfirmPermits(context.Background()))
	return r.exec.waves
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
	require.Equal(t, []PromotionReviewer{{"reviewer@example.test", "identity-1"}}, o.Reviewers)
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

func TestAnApprovalThatStandsIsConfirmed(t *testing.T) {
	r := approvedRig(t)
	r.approve()
	require.Equal(t, []wave{{"4", ""}}, r.confirm())
}

// Every pass asks about each permit's owner once, whatever the last evaluation stored.
func TestTheOwnersStandingIsAskedAtEveryConfirmation(t *testing.T) {
	for _, stored := range []string{"true", "false", "NULL"} {
		r := approvedRig(t)
		r.approve()
		require.NoError(t, r.st.raw("UPDATE intent_runtime SET owner_qualifies = "+stored+" WHERE intent_id = ?", r.id))
		require.Equal(t, []wave{{"4", ""}}, r.confirm())
		require.Equal(t, []string{r.in.Owner}, r.exec.owners)
		r.exec.ownerLost = true
		require.Equal(t, []wave{{"4", permitWithdrawn}}, r.confirm())
		require.Equal(t, []string{r.in.Owner, r.in.Owner}, r.exec.owners)
	}
}

func TestAnApprovalThatNoLongerStandsIsReported(t *testing.T) {
	set := func(sql string) func(*testing.T, *executionRig) {
		return func(t *testing.T, r *executionRig) { require.NoError(t, r.st.raw(sql, r.id)) }
	}
	codes := map[string]string{"suspended": permitSuspended, "retired": permitRetired, "another plan": permitPlanChanged}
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
		"retired":         set("UPDATE intents SET lifecycle = 'RETIRED' WHERE id = ?"),
		"another plan":    set("UPDATE intent_runtime SET last_plan_id = last_plan_id + 1 WHERE intent_id = ?"),
		"owner lost":      func(_ *testing.T, r *executionRig) { r.exec.ownerLost = true }, // the last evaluation said yes
		"another round":   func(_ *testing.T, r *executionRig) { r.exec.permits[0].ApprovalRound = 2 },
		"another digest": func(_ *testing.T, r *executionRig) {
			r.exec.permits[0].ApprovalDigest = promotionDigest([]byte("another"))
		},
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
			want := codes[name]
			if want == "" {
				want = permitWithdrawn
			}
			require.Equal(t, []wave{{"4", want}}, r.confirm())
		})
	}
}

// publishAnother replaces the intent's published version with one that sets another value.
func publishAnother(r *executionRig) error {
	ctx := tenantCtx(tenantA)
	in, err := findIntent(r.api.RDB.DB(ctx), tenantA, r.in.Token)
	if err != nil {
		return err
	}
	if in, err = r.api.ReplaceDraft(ctx, in.Token, string(doc(spec{value: "77"})), in.DraftDigest.String, person); err != nil {
		return err
	}
	_, err = r.api.Publish(ctx, in.Token, in.DraftDigest.String, person)
	return err
}

// A person's suspend, retire, revoke or new version reaches device-management before it returns, and only for the
// permit it ends.
func TestSuspendRetireAndRevokeAreToldAtOnce(t *testing.T) {
	ctx := tenantCtx(tenantA)
	for name, tc := range map[string]struct {
		act  func(*executionRig) error
		want string
	}{
		"suspend": {func(r *executionRig) error { _, err := r.api.Suspend(ctx, r.in.Token, nil, person); return err }, permitSuspended},
		"retire":  {func(r *executionRig) error { _, err := r.api.Retire(ctx, r.in.Token, person); return err }, permitRetired},
		"revoke": {func(r *executionRig) error {
			_, err := r.api.RevokeIntentApproval(ctx, r.in.Token, r.digest, person)
			return err
		}, permitWithdrawn},
		"publish": {func(r *executionRig) error { return publishAnother(r) }, permitWithdrawn},
		"roll back": {func(r *executionRig) error {
			r.api.Execution = nil // the publish itself goes unsaid
			err := publishAnother(r)
			r.api.Execution = r.exec
			if err == nil {
				_, err = r.api.Rollback(ctx, r.in.Token, 1, person)
			}
			return err
		}, permitWithdrawn},
	} {
		t.Run(name, func(t *testing.T) {
			r := approvedRig(t)
			r.approve()
			r.exec.permits = append(r.exec.permits, ExecutionPermit{ID: "5", Token: "another", ApprovalDigest: r.digest})
			require.NoError(t, tc.act(r))
			require.Equal(t, []wave{{"4", tc.want}}, r.exec.waves)
		})
	}
	t.Run("unreachable", func(t *testing.T) {
		r := approvedRig(t)
		r.exec.err = errors.New("unreachable")
		_, err := r.api.Suspend(ctx, r.in.Token, nil, person)
		require.NoError(t, err, "the person's own act stands")
	})
	t.Run("a tenant that never opted in does not wait", func(t *testing.T) {
		r := newRig(t, sqliteStorage(t), mixedFleet(), "quiet", spec{})
		exec := &executorFake{}
		r.api.Execution = exec
		_, err := r.api.Suspend(ctx, r.in.Token, nil, person)
		require.NoError(t, err)
		require.Zero(t, exec.reads)
	})
	t.Run("a revoked approval that is not the permit's", func(t *testing.T) {
		r := approvedRig(t)
		r.approve()
		r.api.stopActing(ctx, tenantA, r.in.Token)
		require.Empty(t, r.exec.waves, "nothing to stop, and a person's request makes no bulk change")
	})
}

func TestAnUnknownStandingConfirmsAndStopsNothing(t *testing.T) {
	t.Run("a tenant that never opted in is not even asked about", func(t *testing.T) {
		r := newRig(t, sqliteStorage(t), mixedFleet(), "quiet", spec{})
		exec := &executorFake{}
		r.api.Execution = exec
		require.NoError(t, r.api.ConfirmPermits(context.Background()))
		require.Zero(t, exec.reads)
	})
	r := approvedRig(t)
	r.approve()
	r.exec.ownerUnknown = true
	require.Error(t, r.api.ConfirmPermits(context.Background()))
	r.exec.ownerUnknown, r.exec.ownerErr = false, errors.New("unreachable")
	require.Error(t, r.api.ConfirmPermits(context.Background()))
	require.Empty(t, r.exec.waves, "the last evaluation's yes is not an answer")
	r.exec.ownerErr = nil

	r.exec.err = errors.New("unreachable")
	require.Error(t, r.api.ConfirmPermits(context.Background()))
	r.exec.err = ErrSeamUnserved
	require.NoError(t, r.api.ConfirmPermits(context.Background()), "an older device-management has no permits")
}

// Turning review off withdraws every open permit at once, and says so when that is not confirmed.
func TestTurningReviewOffWithdrawsEveryPermit(t *testing.T) {
	ctx := tenantCtx(tenantA)
	rig := func(t *testing.T) (*executionRig, []string) {
		r := approvedRig(t)
		r.approve()
		var ids []string
		for i := range 26 {
			id := strconv.Itoa(100 + i)
			r.exec.permits = append(r.exec.permits, ExecutionPermit{ID: id, Token: "quiet" + id})
		}
		slices.Reverse(r.exec.permits) // the running one is last
		for _, p := range r.exec.permits {
			ids = append(ids, p.ID)
		}
		return r, ids
	}
	off := func(r *executionRig) error {
		_, err := r.api.SetIntentActuationPolicy(ctx, false, person)
		return err
	}
	enabled := func(r *executionRig) bool {
		policy, err := r.api.IntentActuationPolicy(ctx)
		require.NoError(r.t, err)
		return policy.Enabled
	}
	t.Run("in one call", func(t *testing.T) {
		r, ids := rig(t)
		require.NoError(t, off(r))
		require.Equal(t, [][]string{ids}, r.exec.withdrawn)
		require.Empty(t, r.exec.waves)
		require.Equal(t, 1, r.exec.reads)
	})
	t.Run("a lost answer is said, and repeating works", func(t *testing.T) {
		r, ids := rig(t)
		r.exec.lost = errors.New("connection reset")
		wantCode(t, off(r), CodeWithdrawalUnconfirmed)
		require.False(t, enabled(r), "review itself is off")
		r.exec.lost = nil
		require.NoError(t, off(r))
		require.Equal(t, [][]string{ids, ids}, r.exec.withdrawn)
	})
	for name, err := range map[string]error{"unreachable": errors.New("unreachable"), "an older pod answered": ErrSeamUnserved} {
		t.Run(name, func(t *testing.T) {
			r, _ := rig(t)
			r.exec.err = err
			wantCode(t, off(r), CodeWithdrawalUnconfirmed)
			require.False(t, enabled(r))
		})
	}
	t.Run("no device-management on this pod", func(t *testing.T) {
		r, _ := rig(t)
		r.api.Execution = nil
		wantCode(t, off(r), CodeWithdrawalUnconfirmed)
	})
	t.Run("turned on again meanwhile", func(t *testing.T) {
		r, _ := rig(t)
		r.exec.listed = func() {
			_, err := r.api.SetIntentActuationPolicy(ctx, true, person)
			require.NoError(t, err)
		}
		wantCode(t, off(r), CodeWithdrawalUnconfirmed)
		require.Empty(t, r.exec.withdrawn, "a permit of the new opt-in may be on the list")
	})
	t.Run("nothing open", func(t *testing.T) {
		r, _ := rig(t)
		r.exec.permits = nil
		require.NoError(t, off(r))
		require.Empty(t, r.exec.withdrawn)
	})
}

// 23 permits whose check times out every time use up the pass. The healthy one behind them is still
// confirmed within as many passes as there are permits.
func TestAPermitBehindFailingOnesIsConfirmed(t *testing.T) {
	r := approvedRig(t)
	r.approve()
	healthy := r.exec.permits[0]
	r.exec.permits, r.exec.sick, r.exec.budget = nil, map[string]bool{}, 22
	for i := range 23 {
		sick := healthy
		sick.ID = strconv.Itoa(100 + i)
		r.exec.sick[sick.ID] = true
		r.exec.permits = append(r.exec.permits, sick)
	}
	r.exec.permits = append(r.exec.permits, healthy)
	first := map[string]bool{}
	confirmed := 0
	for range len(r.exec.permits) {
		r.exec.waves = nil
		require.Error(t, r.api.ConfirmPermits(context.Background()))
		first[r.exec.waves[0].permit] = true
		if slices.Contains(r.exec.waves, wave{healthy.ID, ""}) {
			confirmed++
		}
	}
	require.Len(t, first, len(r.exec.permits), "every permit comes first once")
	require.Equal(t, r.exec.budget, confirmed)
}

// Passes that start a multiple of the permit count apart, in minutes, still move on by one each.
func TestSlowPassesReachEveryPermit(t *testing.T) {
	r := approvedRig(t)
	r.approve()
	r.exec.budget = 2
	for _, id := range []string{"5", "6"} {
		next := r.exec.permits[0]
		next.ID = id
		r.exec.permits = append(r.exec.permits, next)
	}
	reached := map[string]bool{}
	for range 3 {
		r.exec.waves = nil
		require.Error(t, r.api.ConfirmPermits(context.Background()))
		for _, w := range r.exec.waves {
			reached[w.permit] = true
		}
		r.at = r.at.Add(3 * PermitInterval)
	}
	require.Len(t, reached, 3)

	kept := func() (n int) {
		r.api.permitTurns.Range(func(any, any) bool { n++; return true })
		return n
	}
	r.api.permitTurns.Store("deleted", 4)
	require.Error(t, r.api.ConfirmPermits(context.Background()))
	require.Equal(t, 1, kept(), "a deleted tenant's position goes")
	r.exec.permits = nil
	require.NoError(t, r.api.ConfirmPermits(context.Background()))
	require.Zero(t, kept(), "so does that of a tenant with no open permit")
}
