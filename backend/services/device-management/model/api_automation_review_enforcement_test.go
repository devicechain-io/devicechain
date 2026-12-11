// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type fakePrincipalStanding struct {
	denied  bool
	err     error
	calls   int
	missing bool
	// incarnations is each principal's current identity incarnation; a principal not named
	// holds "inc:"+principal.
	incarnations map[string]string
	// approvals counts ApproverIncarnation calls and asked records the sign-ins they named;
	// bound counts PrincipalIncarnationStanding calls and boundAsked what they asked.
	approvals  int
	asked      []PrincipalSession
	bound      int
	boundAsked [][]PrincipalIncarnation
	// onAsk, when set, runs inside each ApproverIncarnation call, after the answer is chosen.
	onAsk func()
	// ended names sign-ins that have ended: like user-management, the checker answers that
	// such a sign-in no longer qualifies, whatever the principal's current incarnation.
	ended map[string]bool
}

func (f *fakePrincipalStanding) current(principal string) string {
	if v, ok := f.incarnations[principal]; ok {
		return v
	}
	return "inc:" + principal
}

func (f *fakePrincipalStanding) ApproverIncarnation(ctx context.Context, who PrincipalSession, authorities []string) (string, error) {
	f.approvals++
	f.asked = append(f.asked, who)
	if f.err != nil {
		return "", f.err
	}
	if f.denied || who.Sid == "" || f.ended[who.Sid] || strings.Join(authorities, ",") != "device:write,event:read" {
		return "", nil
	}
	current := f.current(who.Principal)
	if f.onAsk != nil {
		f.onAsk()
	}
	return current, nil
}

func (f *fakePrincipalStanding) PrincipalIncarnationStanding(ctx context.Context, pairs []PrincipalIncarnation, authorities []string) (map[PrincipalIncarnation]bool, error) {
	f.bound++
	f.boundAsked = append(f.boundAsked, pairs)
	if f.err != nil {
		return nil, f.err
	}
	out := map[PrincipalIncarnation]bool{}
	for _, p := range pairs {
		if !f.missing {
			out[p] = !f.denied && p.Incarnation == f.current(p.Principal)
		}
	}
	return out, nil
}

// emailOnlyStanding answers only the email-bound question, as a checker built before
// approvals were bound to an identity incarnation would.
type emailOnlyStanding struct{ f *fakePrincipalStanding }

func (e emailOnlyStanding) PrincipalStanding(ctx context.Context, principals, authorities []string) (map[string]bool, error) {
	return e.f.PrincipalStanding(ctx, principals, authorities)
}

func (f *fakePrincipalStanding) PrincipalStanding(ctx context.Context, principals, authorities []string) (map[string]bool, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]bool{}
	for _, p := range principals {
		if !f.missing {
			out[p] = !f.denied
		}
	}
	return out, nil
}

func protectReviewRig(t *testing.T, r *automationReviewRig, want ReviewPolicySettings) *AutomationReviewPolicyView {
	t.Helper()
	want.Required = true
	view, applied, err := r.api.SetAutomationReviewPolicy(r.ctx, "profile", want)
	require.NoError(t, err)
	require.True(t, applied)
	r.api.PrincipalStanding = &fakePrincipalStanding{}
	return view
}
func approveRigReview(t *testing.T, r *automationReviewRig, row *AutomationReview, name string) *AutomationReview {
	t.Helper()
	ctx, a := reviewIdentity(name)
	out, err := r.api.ApproveAutomationReview(ctx, a, row.Token, row.ReviewDigest)
	require.NoError(t, err)
	return out
}
func publishRigReview(r *automationReviewRig, row *AutomationReview) (*DeviceProfileVersion, error) {
	return r.api.PublishDeviceProfileReviewed(r.ctx, "profile", nil, nil, "publisher", &row.Token, nil)
}
func withoutReviewMFA(name string) context.Context {
	ctx, _ := reviewIdentity(name)
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.Amr = []string{"pwd"}
	claims.MfaTime = nil
	return auth.WithClaims(ctx, claims)
}

func TestDraftAuthorsInexactBoundaryIncludesEarlierChangedRowWriters(t *testing.T) {
	r := newAutomationReviewRig(t, false)
	r.changeRule(t, "person-a")
	baseline, err := r.api.PublishDeviceProfile(r.ctx, "profile", nil, nil, "publisher")
	require.NoError(t, err)
	require.Nil(t, baseline.AutomationReviewToken)
	ctx, _ := reviewIdentity("person-b")
	require.NoError(t, r.api.RDB.DB(ctx).Model(r.rule).
		Update("definition", datatypes.JSON(`{"metric":"temp_c","threshold":24}`)).Error)
	row := r.run(t)
	var authors []string
	require.NoError(t, json.Unmarshal(row.DraftAuthors, &authors))
	require.Contains(t, authors, "person-a")
	require.Contains(t, authors, "person-b")
}

func TestDraftAuthorsInexactBoundaryKeepsBoundForUnchangedRows(t *testing.T) {
	r := newAutomationReviewRig(t, false)
	r.changeRule(t, "person-a")
	other := &DetectionRule{DeviceProfileId: r.profile.ID, Enabled: true,
		Definition: datatypes.JSON(`{"metric":"temp_c","threshold":27}`)}
	other.Token = "r2"
	require.NoError(t, r.api.RDB.DB(r.ctx).Create(other).Error)
	baseline, err := r.api.PublishDeviceProfile(r.ctx, "profile", nil, nil, "publisher")
	require.NoError(t, err)
	require.Nil(t, baseline.AutomationReviewToken)
	ctx, _ := reviewIdentity("person-b")
	require.NoError(t, r.api.RDB.DB(ctx).Model(other).
		Update("definition", datatypes.JSON(`{"metric":"temp_c","threshold":24}`)).Error)
	row := r.run(t)
	var authors []string
	require.NoError(t, json.Unmarshal(row.DraftAuthors, &authors))
	require.Contains(t, authors, "person-b")
	require.NotContains(t, authors, "person-a")
}

func TestDraftAuthorsReviewedBaselineIncludesEarlierChangedRowWriters(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	protectReviewRig(t, r, DefaultReviewPolicySettings())
	r.changeRule(t, "person-a")
	approved := approveRigReview(t, r, r.run(t), "reviewer")
	baseline, err := publishRigReview(r, approved)
	require.NoError(t, err)
	require.NotNil(t, baseline.AutomationReviewToken)
	ctx, _ := reviewIdentity("person-b")
	require.NoError(t, r.api.RDB.DB(ctx).Model(r.rule).
		Update("definition", datatypes.JSON(`{"metric":"temp_c","threshold":24}`)).Error)
	in := reviewRunInput()
	in.RequestId = "after-reviewed-publish"
	_, person := reviewIdentity("creator")
	row, err := r.api.RunAutomationReview(r.ctx, person, in)
	require.NoError(t, err)
	var authors []string
	require.NoError(t, json.Unmarshal(row.DraftAuthors, &authors))
	require.Contains(t, authors, "person-b")
	require.Contains(t, authors, "person-a")
}

func TestPublishUnprotectedIgnoresReviewToken(t *testing.T) {
	r := newAutomationReviewRig(t, false)
	_, err := r.api.PublishDeviceProfile(r.ctx, "profile", nil, nil, "publisher")
	require.NoError(t, err)
	bogus := "missing"
	version, err := r.api.PublishDeviceProfileReviewed(r.ctx, "profile", nil, nil, "publisher", &bogus, nil)
	require.NoError(t, err)
	require.Nil(t, version.AutomationReviewToken)
}

func TestProtectedPublishConsumesReview(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	protectReviewRig(t, r, DefaultReviewPolicySettings())
	_, err := r.api.PublishDeviceProfile(r.ctx, "profile", nil, nil, "publisher")
	reviewErrorCode(t, err, "REVIEW_REQUIRED")
	r.changeRule(t, "author")
	row := approveRigReview(t, r, r.run(t), "reviewer")
	version, err := publishRigReview(r, row)
	require.NoError(t, err)
	require.NotNil(t, version.AutomationReviewToken)
	require.Equal(t, row.Token, *version.AutomationReviewToken)
	stored, err := r.api.AutomationReviewByToken(r.ctx, row.Token)
	require.NoError(t, err)
	require.Equal(t, ReviewStateConsumed, stored.State)
	require.Equal(t, version.Version, *stored.ConsumedVersion)
	require.Nil(t, stored.ConsumedTxid)
	_, err = publishRigReview(r, row)
	reviewErrorCode(t, err, "REVIEW_ALREADY_USED")
}

func TestProtectedPublishRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		prepare    func(*testing.T, *automationReviewRig, *AutomationReview)
	}{
		{"draft", "REVIEW_STALE_DRAFT_CHANGED", func(t *testing.T, r *automationReviewRig, row *AutomationReview) {
			r.rule.Definition = datatypes.JSON(`{"metric":"temp_c","threshold":24}`)
			require.NoError(t, r.api.RDB.DB(r.ctx).Save(r.rule).Error)
		}},
		{"policy count", "REVIEW_STALE_POLICY_CHANGED", func(t *testing.T, r *automationReviewRig, row *AutomationReview) {
			want := DefaultReviewPolicySettings()
			want.Required = true
			want.RequiredApprovals = 2
			_, applied, err := r.api.SetAutomationReviewPolicy(r.ctx, "profile", want)
			require.NoError(t, err)
			require.True(t, applied)
		}},
		{"policy ttl", "REVIEW_EXPIRED", func(t *testing.T, r *automationReviewRig, row *AutomationReview) {
			at := reviewNow().Add(-1000 * time.Second)
			require.NoError(t, r.api.RDB.DB(r.ctx).Model(row).Update("approved_at", at).Error)
			want := DefaultReviewPolicySettings()
			want.Required = true
			want.ApprovalTtlSeconds = 900
			_, _, err := r.api.SetAutomationReviewPolicy(r.ctx, "profile", want)
			require.NoError(t, err)
		}},
		{"standing false", "APPROVER_NO_LONGER_QUALIFIES", func(t *testing.T, r *automationReviewRig, row *AutomationReview) {
			r.api.PrincipalStanding = &fakePrincipalStanding{denied: true}
		}},
		{"standing error", "REVIEW_UNAVAILABLE", func(t *testing.T, r *automationReviewRig, row *AutomationReview) {
			r.api.PrincipalStanding = &fakePrincipalStanding{err: errors.New("down")}
		}},
		{"standing nil", "REVIEW_UNAVAILABLE", func(t *testing.T, r *automationReviewRig, row *AutomationReview) { r.api.PrincipalStanding = nil }},
		{"standing missing", "REVIEW_UNAVAILABLE", func(t *testing.T, r *automationReviewRig, row *AutomationReview) {
			r.api.PrincipalStanding = &fakePrincipalStanding{missing: true}
		}},
		// The approver's sessions were all ended (password reset, disable, delete and re-create of
		// the email, revoke): the approval no longer counts, though the email still qualifies.
		{"approver incarnation rotated", "APPROVER_NO_LONGER_QUALIFIES", func(t *testing.T, r *automationReviewRig, row *AutomationReview) {
			r.api.PrincipalStanding = &fakePrincipalStanding{incarnations: map[string]string{"reviewer": "inc:reviewer-again"}}
		}},
		// An approval bound to an incarnation is never checked by email alone.
		{"standing cannot check an incarnation", "REVIEW_UNAVAILABLE", func(t *testing.T, r *automationReviewRig, row *AutomationReview) {
			r.api.PrincipalStanding = emailOnlyStanding{&fakePrincipalStanding{}}
		}},
		{"wrong profile", "REVIEW_WRONG_PROFILE", func(t *testing.T, r *automationReviewRig, row *AutomationReview) {
			require.NoError(t, r.api.RDB.DB(r.ctx).Model(row).Update("device_profile_id", r.profile.ID+999).Error)
		}},
		{"missing", "REVIEW_NOT_FOUND", func(t *testing.T, r *automationReviewRig, row *AutomationReview) { row.Token = "absent" }},
		{"digest", "DIGEST_MISMATCH", func(t *testing.T, r *automationReviewRig, row *AutomationReview) {
			require.NoError(t, r.api.RDB.DB(r.ctx).Model(row).Update("review_digest", "corrupt").Error)
		}},
		{"rollback baseline", "REVIEW_STALE_BASELINE_CHANGED", func(t *testing.T, r *automationReviewRig, row *AutomationReview) {
			reason := "restore known settings"
			_, err := r.api.RollbackDeviceProfileWithReason(r.ctx, "profile", 1, &reason)
			require.NoError(t, err)
		}},
		{"publish baseline", "REVIEW_STALE_BASELINE_CHANGED", func(t *testing.T, r *automationReviewRig, row *AutomationReview) {
			_, creator := reviewIdentity("creator")
			input := reviewRunInput()
			input.RequestId = "second"
			second, err := r.api.RunAutomationReview(r.ctx, creator, input)
			require.NoError(t, err)
			second = approveRigReview(t, r, second, "reviewer")
			_, err = publishRigReview(r, second)
			require.NoError(t, err)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAutomationReviewRig(t, true)
			protectReviewRig(t, r, DefaultReviewPolicySettings())
			r.changeRule(t, "author")
			row := approveRigReview(t, r, r.run(t), "reviewer")
			tc.prepare(t, r, row)
			_, err := publishRigReview(r, row)
			reviewErrorCode(t, err, tc.code)
		})
	}
}

func TestProtectedPublishRequiresApprovedOutcome(t *testing.T) {
	for _, outcome := range []string{ReviewOutcomeFailed, ReviewOutcomeInconclusive, ReviewOutcomePassed} {
		t.Run(outcome, func(t *testing.T) {
			r := newAutomationReviewRig(t, true)
			protectReviewRig(t, r, DefaultReviewPolicySettings())
			r.changeRule(t, "author")
			row := r.run(t)
			state := ReviewStateApproved
			if outcome == ReviewOutcomePassed {
				state = ReviewStateRan
			}
			require.NoError(t, r.api.RDB.DB(r.ctx).Model(row).Updates(map[string]any{"outcome": outcome, "state": state}).Error)
			_, err := publishRigReview(r, row)
			reviewErrorCode(t, err, "REVIEW_NOT_APPROVED")
		})
	}
}

func TestProtectionEligibilityRuleInputs(t *testing.T) {
	for _, tc := range []struct {
		name, definition, reason string
	}{
		{"anchors CEL", `{"cel":"anchors [0]"}`, "correlates by relationship anchors"},
		{"anchors CEL key", `{"anchors [0]":false}`, "correlates by relationship anchors"},
		{"anchor type", `{"anchorType":"area"}`, "correlates by relationship anchors"},
		{"non-string anchor type", `{"anchorType":false}`, "correlates by relationship anchors"},
		{"null anchor type", `{"anchorType":null}`, "correlates by relationship anchors"},
		{"anchors key", `{"anchors":[]}`, "correlates by relationship anchors"},
		{"geo CEL", `{"cel":"geo.latitude > 1"}`, "reads geofence position"},
		{"geo key", `{"geo":null}`, "reads geofence position"},
		{"inFence CEL", `{"cel":"inFence('zone')"}`, "reads geofence position"},
		{"geofence key", `{"geofence":null}`, "reads geofence position"},
		{"fence key", `{"fence":null}`, "reads geofence position"},
		{"fence token key", `{"fenceToken":null}`, "reads geofence position"},
		{"inFence key", `{"inFence":null}`, "reads geofence position"},
		{"nested anchor", `{"actions":[{"guard":"anchors[0]"}]}`, "correlates by relationship anchors"},
		{"nested position", `{"actions":[{"guard":"geo.latitude > 1"}]}`, "reads geofence position"},
		{"plain metric threshold", `{"metric":"temp_c","threshold":26}`, ""},
		{"empty anchor type", `{"metric":"temp_c","threshold":26,"anchorType":""}`, ""},
		{"whole word matching", `{"metric":"temp_c","threshold":26,"note":"geography inFences myanchors[0]"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAutomationReviewRig(t, true)
			r.rule.Enabled = true
			r.rule.Definition = datatypes.JSON(tc.definition)
			require.NoError(t, r.api.RDB.DB(r.ctx).Save(r.rule).Error)
			// Seed the historical active definition without parsing it as an executable rule.
			raw, err := r.api.buildProfileSnapshot(r.ctx, r.profile.ID)
			require.NoError(t, err)
			require.NoError(t, r.api.RDB.DB(r.ctx).Model(&DeviceProfileVersion{}).
				Where("device_profile_id = ? AND version = ?", r.profile.ID, 1).Update("snapshot", raw).Error)
			want := DefaultReviewPolicySettings()
			want.Required = true
			_, applied, err := r.api.SetAutomationReviewPolicy(r.ctx, "profile", want)
			if tc.reason == "" {
				require.NoError(t, err)
				require.True(t, applied)
			} else {
				reviewErrorCode(t, err, "PROTECTION_INELIGIBLE")
				require.Contains(t, err.Error(), "rule r1 "+tc.reason)
			}
		})
	}
}

func TestProtectionEligibility(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(*testing.T, *automationReviewRig)
	}{
		{"attribute", func(t *testing.T, r *automationReviewRig) {
			r.rule.Definition = datatypes.JSON(`{"thresholdAttr":"limit"}`)
		}},
		{"nested cel attribute", func(t *testing.T, r *automationReviewRig) {
			r.rule.Definition = datatypes.JSON(`{"actions":[{"cel":"attr.limit > 3"}]}`)
		}},
		{"group", func(t *testing.T, r *automationReviewRig) {
			token := "group"
			version := int32(1)
			r.rule.EntityGroupToken = &token
			r.rule.EntityGroupVersion = &version
		}},
		{"constant metric", func(t *testing.T, r *automationReviewRig) {
			metric := &MetricDefinition{DeviceProfileId: r.profile.ID, MetricKey: "calc", DataType: "DOUBLE", Expression: sql.NullString{String: "device.gain * 2.0", Valid: true}, TokenReference: rdb.TokenReference{Token: "calc"}}
			require.NoError(t, r.api.RDB.DB(r.ctx).Create(metric).Error)
			r.rule.Definition = datatypes.JSON(`{"metric":"calc"}`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAutomationReviewRig(t, true)
			tc.prepare(t, r)
			// Install a historical active snapshot directly: eligibility is checked on that
			// version, even when the current publisher would reject an invalid formula.
			require.NoError(t, r.api.RDB.DB(r.ctx).Save(r.rule).Error)
			raw, err := r.api.buildProfileSnapshot(r.ctx, r.profile.ID)
			require.NoError(t, err)
			require.NoError(t, r.api.RDB.DB(r.ctx).Model(&DeviceProfileVersion{}).Where("device_profile_id = ? AND version = ?", r.profile.ID, 1).Update("snapshot", raw).Error)
			want := DefaultReviewPolicySettings()
			want.Required = true
			_, _, err = r.api.SetAutomationReviewPolicy(r.ctx, "profile", want)
			reviewErrorCode(t, err, "PROTECTION_INELIGIBLE")
			require.Contains(t, err.Error(), "r1")
		})
	}
	r := newAutomationReviewRig(t, false)
	want := DefaultReviewPolicySettings()
	want.Required = true
	_, _, err := r.api.SetAutomationReviewPolicy(r.ctx, "profile", want)
	reviewErrorCode(t, err, "PROFILE_NOT_PUBLISHED")
	want.RequiredApprovals = 3
	_, _, err = r.api.SetAutomationReviewPolicy(r.ctx, "profile", want)
	reviewErrorCode(t, err, "INVALID_POLICY")
}

func TestReviewPolicyTighteningAndLoosening(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	view := protectReviewRig(t, r, DefaultReviewPolicySettings())
	require.EqualValues(t, 1, view.Stored.Revision)
	want := view.Effective
	want.RequiredApprovals = 2
	view, applied, err := r.api.SetAutomationReviewPolicy(r.ctx, "profile", want)
	require.NoError(t, err)
	require.True(t, applied)
	require.EqualValues(t, 2, view.Stored.Revision)
	want.Required = false
	view, applied, err = r.api.SetAutomationReviewPolicy(r.ctx, "profile", want)
	require.NoError(t, err)
	require.False(t, applied)
	require.True(t, view.Effective.Required)
	require.NotNil(t, view.Pending)
	require.False(t, view.Pending.EffectiveAt.Valid)
	token := view.Pending.Token
	_, err = r.api.ApproveAutomationReviewPolicyChange(r.ctx, token)
	reviewErrorCode(t, err, actiongate.CodeSelfApproval)
	_, err = r.api.ApproveAutomationReviewPolicyChange(withoutReviewMFA("second"), token)
	reviewErrorCode(t, err, actiongate.CodeMfaRequired)
	ctx, _ := reviewIdentity("second")
	view, err = r.api.ApproveAutomationReviewPolicyChange(ctx, token)
	require.NoError(t, err)
	require.False(t, view.Effective.Required)
	require.Nil(t, view.Pending)
	require.EqualValues(t, 3, view.Stored.Revision)
	var change AutomationReviewPolicyChange
	require.NoError(t, r.api.RDB.DB(ctx).Where("token = ?", token).First(&change).Error)
	require.Equal(t, "APPLIED", change.State)
	require.Equal(t, "second", change.DecidedBy.String)
	_, err = r.api.CancelAutomationReviewPolicyChange(ctx, token)
	reviewErrorCode(t, err, "POLICY_CHANGE_NOT_PENDING")
}

func TestReviewPolicyCancelSupersedeAndDelay(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	settings := DefaultReviewPolicySettings()
	settings.AllowSelfApproval = true
	protectReviewRig(t, r, settings)
	want := settings
	want.Required = false
	before := reviewNow().UTC()
	view, applied, err := r.api.SetAutomationReviewPolicy(r.ctx, "profile", want)
	require.NoError(t, err)
	require.False(t, applied)
	pending := view.Pending
	require.True(t, pending.EffectiveAt.Valid)
	require.WithinDuration(t, before.Add(24*time.Hour), pending.EffectiveAt.Time, time.Second)
	require.True(t, effectivePolicy(view.Stored, pending, pending.EffectiveAt.Time.Add(-time.Nanosecond)).Required)
	require.False(t, effectivePolicy(view.Stored, pending, pending.EffectiveAt.Time).Required)
	view, err = r.api.CancelAutomationReviewPolicyChange(withoutReviewMFA("creator"), pending.Token)
	require.NoError(t, err)
	require.Nil(t, view.Pending)
	require.True(t, view.Effective.Required)
	view, _, err = r.api.SetAutomationReviewPolicy(r.ctx, "profile", want)
	require.NoError(t, err)
	first := view.Pending.Token
	view, _, err = r.api.SetAutomationReviewPolicy(r.ctx, "profile", want)
	require.NoError(t, err)
	require.NotEqual(t, first, view.Pending.Token)
	var superseded AutomationReviewPolicyChange
	require.NoError(t, r.api.RDB.DB(r.ctx).Where("token = ?", first).First(&superseded).Error)
	require.Equal(t, "SUPERSEDED", superseded.State)
	now := reviewNow
	reviewNow = func() time.Time { return view.Pending.EffectiveAt.Time }
	t.Cleanup(func() { reviewNow = now })
	effective, err := r.api.AutomationReviewPolicyFor(r.ctx, "profile")
	require.NoError(t, err)
	require.False(t, effective.Effective.Required)
	// A locked path materializes the delay, attributing it to the proposer.
	_, err = r.api.PublishDeviceProfile(r.ctx, "profile", nil, nil, "publisher")
	require.NoError(t, err)
	stored, err := r.api.AutomationReviewPolicyFor(r.ctx, "profile")
	require.NoError(t, err)
	require.Nil(t, stored.Pending)
	require.False(t, stored.Stored.Required)
	var change AutomationReviewPolicyChange
	require.NoError(t, r.api.RDB.DB(r.ctx).Where("token = ?", view.Pending.Token).First(&change).Error)
	require.Equal(t, "delay", change.DecidedBy.String)
}

func TestReviewApprovalUsesPolicy(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	settings := DefaultReviewPolicySettings()
	settings.RequiredApprovals = 2
	protectReviewRig(t, r, settings)
	r.changeRule(t, "author")
	row := r.run(t)
	first := approveRigReview(t, r, row, "first")
	require.Equal(t, ReviewStateRan, first.State)
	require.Equal(t, 2, first.RequiredApprovals)
	second := approveRigReview(t, r, first, "second")
	require.Equal(t, ReviewStateApproved, second.State)
	require.EqualValues(t, 1, *second.ApprovedPolicyRevision)
	require.WithinDuration(t, second.ApprovedAt.Add(24*time.Hour), *second.ExpiresAt, time.Millisecond)
}
func TestReviewApprovalAllowsSelfAndUsesStepUpAge(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	settings := DefaultReviewPolicySettings()
	settings.AllowSelfApproval = true
	settings.StepUpMaxAgeSeconds = 60
	protectReviewRig(t, r, settings)
	row := r.run(t)
	ctx, a := reviewIdentity("creator")
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.MfaTime.Time = time.Now().Add(-2 * time.Minute)
	_, err := r.api.ApproveAutomationReview(ctx, a, row.Token, row.ReviewDigest)
	reviewErrorCode(t, err, actiongate.CodeStepUpRequired)
	approved := approveRigReview(t, r, row, "creator")
	require.Equal(t, ReviewStateApproved, approved.State)
}

func TestProtectedRollbackBreakGlass(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	protectReviewRig(t, r, DefaultReviewPolicySettings())
	_, err := r.api.RollbackDeviceProfile(r.ctx, "profile", 1)
	reviewErrorCode(t, err, "BREAK_GLASS_REASON_REQUIRED")
	reason := "restore safe settings"
	_, err = r.api.RollbackDeviceProfileWithReason(withoutReviewMFA("operator"), "profile", 1, &reason)
	reviewErrorCode(t, err, actiongate.CodeMfaRequired)
	ctx, _ := reviewIdentity("operator")
	profile, err := r.api.RollbackDeviceProfileWithReason(ctx, "profile", 1, &reason)
	require.NoError(t, err)
	require.EqualValues(t, 1, profile.ActiveVersion.Int32)
	var rows []AutomationReviewBreakGlass
	require.NoError(t, r.api.RDB.DB(ctx).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "operator", rows[0].Actor)
	require.Equal(t, reason, rows[0].Reason)
	require.Equal(t, "ROLLBACK", rows[0].Action)
	require.Equal(t, "1", rows[0].Target)
}

func TestBindingBreakGlass(t *testing.T) {
	for _, protected := range []bool{false, true} {
		t.Run(map[bool]string{false: "unprotected", true: "protected"}[protected], func(t *testing.T) {
			r := newAutomationReviewRig(t, true)
			_, err := r.api.CreateDeviceType(r.ctx, &DeviceTypeCreateRequest{Token: "bound", ProfileToken: &r.profile.Token})
			require.NoError(t, err)
			_, err = r.api.CreateDeviceType(r.ctx, &DeviceTypeCreateRequest{Token: "other"})
			require.NoError(t, err)
			_, err = r.api.CreateDevice(r.ctx, &DeviceCreateRequest{Token: "device", DeviceTypeToken: "bound"})
			require.NoError(t, err)
			if protected {
				protectReviewRig(t, r, DefaultReviewPolicySettings())
			}
			move := &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("other")}
			repoint := &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalString{Set: true}}
			var reason *string
			if protected {
				_, err = r.api.UpdateDevice(r.ctx, "device", move)
				reviewErrorCode(t, err, "BREAK_GLASS_REASON_REQUIRED")
				_, err = r.api.UpdateDeviceType(r.ctx, "bound", repoint)
				reviewErrorCode(t, err, "BREAK_GLASS_REASON_REQUIRED")
				text := "emergency maintenance"
				reason = &text
				_, err = r.api.UpdateDeviceWithBreakGlass(withoutReviewMFA("operator"), "device", move, reason)
				reviewErrorCode(t, err, actiongate.CodeMfaRequired)
				_, err = r.api.UpdateDeviceTypeWithBreakGlass(withoutReviewMFA("operator"), "bound", repoint, reason)
				reviewErrorCode(t, err, actiongate.CodeMfaRequired)
			}
			_, err = r.api.UpdateDeviceWithBreakGlass(r.ctx, "device", move, reason)
			require.NoError(t, err)
			_, err = r.api.UpdateDeviceTypeWithBreakGlass(r.ctx, "bound", repoint, reason)
			require.NoError(t, err)

			if protected {
				attach := &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("profile")}
				_, err = r.api.UpdateDeviceType(r.ctx, "bound", attach)
				reviewErrorCode(t, err, "BREAK_GLASS_REASON_REQUIRED")
				text := "restore reviewed binding"
				_, err = r.api.UpdateDeviceTypeWithBreakGlass(r.ctx, "bound", attach, &text)
				require.NoError(t, err)
				// Provisioning and moving into a protected type do not need break-glass.
				_, err = r.api.CreateDevice(r.ctx, &DeviceCreateRequest{Token: "new-device", DeviceTypeToken: "bound"})
				require.NoError(t, err)
				_, err = r.api.UpdateDevice(r.ctx, "device", &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("bound")})
				require.NoError(t, err)
			}
			var rows []AutomationReviewBreakGlass
			require.NoError(t, r.api.RDB.DB(r.ctx).Order("id").Find(&rows).Error)
			if protected {
				require.Len(t, rows, 3)
				require.Equal(t, "MOVE_DEVICE", rows[0].Action)
				require.Equal(t, "REPOINT_TYPE", rows[1].Action)
			} else {
				require.Empty(t, rows)
			}
		})
	}
}

func TestDeleteReviewProtectionAndRetention(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	protectReviewRig(t, r, DefaultReviewPolicySettings())
	_, err := r.api.DeleteDeviceProfile(r.ctx, "profile")
	reviewErrorCode(t, err, "PROFILE_PROTECTED")
	row := approveRigReview(t, r, r.run(t), "reviewer")
	_, err = publishRigReview(r, row)
	require.NoError(t, err)
	input := reviewRunInput()
	input.RequestId = "pending-review"
	_, creator := reviewIdentity("creator")
	pending, err := r.api.RunAutomationReview(r.ctx, creator, input)
	require.NoError(t, err)

	reason := "restore baseline"
	_, err = r.api.RollbackDeviceProfileWithReason(r.ctx, "profile", 1, &reason)
	require.NoError(t, err)
	want := DefaultReviewPolicySettings()
	view, _, err := r.api.SetAutomationReviewPolicy(r.ctx, "profile", want)
	require.NoError(t, err)
	ctx, _ := reviewIdentity("second")
	_, err = r.api.ApproveAutomationReviewPolicyChange(ctx, view.Pending.Token)
	require.NoError(t, err)
	deleted, err := r.api.DeleteDeviceProfile(r.ctx, "profile")
	require.NoError(t, err)
	require.True(t, deleted)
	retained, err := r.api.AutomationReviewByToken(r.ctx, row.Token)
	require.NoError(t, err)
	require.Equal(t, ReviewStateConsumed, retained.State)
	var history int64
	require.NoError(t, r.api.RDB.DB(r.ctx).Model(&AutomationReviewBreakGlass{}).Count(&history).Error)
	require.EqualValues(t, 1, history)
	_, err = r.api.AutomationReviewByToken(r.ctx, pending.Token)
	require.Error(t, err)
	for _, model := range []any{&AutomationReviewPolicy{}, &AutomationReviewPolicyChange{}} {
		var count int64
		require.NoError(t, r.api.RDB.DB(r.ctx).Model(model).Count(&count).Error)
		require.Zero(t, count)
	}
}

func TestMapAutomationReviewGuard(t *testing.T) {
	for _, tc := range []struct{ state, code string }{{"DCR01", "REVIEW_REQUIRED"}, {"DCR02", "PROFILE_PROTECTED"}} {
		err := mapAutomationReviewGuard(&pgconn.PgError{Code: tc.state, Message: tc.code + ": plain message"})
		reviewErrorCode(t, err, tc.code)
		require.Contains(t, err.Error(), "plain message")
		require.False(t, strings.Contains(err.Error(), "ADR-"))
	}
}

func TestUnprotectedRollbackNeedsNoReason(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	_, err := r.api.RollbackDeviceProfile(r.ctx, "profile", 1)
	require.NoError(t, err)
	var count int64
	require.NoError(t, r.api.RDB.DB(r.ctx).Model(&AutomationReviewBreakGlass{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestProtectedPublishRejectsIneligibleDraft(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	protectReviewRig(t, r, DefaultReviewPolicySettings())
	r.rule.Definition = datatypes.JSON(`{"thresholdAttr":"limit","metric":"temp_c"}`)
	require.NoError(t, r.api.RDB.DB(r.ctx).Save(r.rule).Error)
	row := approveRigReview(t, r, r.run(t), "reviewer")
	_, err := publishRigReview(r, row)
	reviewErrorCode(t, err, "PROTECTION_INELIGIBLE")
	require.Zero(t, r.api.PrincipalStanding.(*fakePrincipalStanding).calls)
}

func TestPolicyDoesNotRequireEventRead(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	ctx, _ := reviewIdentity("operator")
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.Authorities = []string{string(auth.DeviceWrite)}
	ctx = auth.WithClaims(ctx, claims)
	want := DefaultReviewPolicySettings()
	want.Required = true
	_, applied, err := r.api.SetAutomationReviewPolicy(ctx, "profile", want)
	require.NoError(t, err)
	require.True(t, applied)
	reason := "restore safe settings"
	_, err = r.api.RollbackDeviceProfileWithReason(ctx, "profile", 1, &reason)
	require.NoError(t, err)
}

func TestProtectedPublishStoredExpiryWinsOverLaterLoosening(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	settings := DefaultReviewPolicySettings()
	settings.ApprovalTtlSeconds = 3600
	view := protectReviewRig(t, r, settings)
	r.changeRule(t, "author")
	row := approveRigReview(t, r, r.run(t), "reviewer")
	require.NotNil(t, row.ApprovedAt)
	require.NotNil(t, row.ExpiresAt)
	require.WithinDuration(t, row.ApprovedAt.Add(time.Hour), *row.ExpiresAt, time.Millisecond)

	want := view.Effective
	want.ApprovalTtlSeconds = 7 * 24 * 3600
	view, applied, err := r.api.SetAutomationReviewPolicy(r.ctx, "profile", want)
	require.NoError(t, err)
	require.False(t, applied)
	require.NotNil(t, view.Pending)
	ctx, _ := reviewIdentity("second")
	view, err = r.api.ApproveAutomationReviewPolicyChange(ctx, view.Pending.Token)
	require.NoError(t, err)
	require.Nil(t, view.Pending)
	require.Equal(t, want, view.Effective)

	now := row.ApprovedAt.Add(2 * time.Hour)
	require.True(t, now.Before(row.ApprovedAt.Add(time.Duration(view.Effective.ApprovalTtlSeconds)*time.Second)))
	oldNow := reviewNow
	reviewNow = func() time.Time { return now }
	t.Cleanup(func() { reviewNow = oldNow })
	var before, after int64
	db := r.api.RDB.DB(r.ctx)
	require.NoError(t, db.Model(&DeviceProfileVersion{}).Where("device_profile_id = ?", r.profile.ID).Count(&before).Error)
	_, err = publishRigReview(r, row)
	reviewErrorCode(t, err, "REVIEW_EXPIRED")
	require.NoError(t, db.Model(&DeviceProfileVersion{}).Where("device_profile_id = ?", r.profile.ID).Count(&after).Error)
	require.Equal(t, before, after)
}

func TestProtectedPublishRefusesWhenValidatedBytesDifferFromApproved(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	protectReviewRig(t, r, DefaultReviewPolicySettings())
	r.changeRule(t, "author")
	row := approveRigReview(t, r, r.run(t), "reviewer")
	approvedDefinition := string(r.rule.Definition)
	r.rule.Definition = datatypes.JSON(`{"metric":"temp_c","threshold":24}`)
	require.NoError(t, r.api.RDB.DB(r.ctx).Save(r.rule).Error)

	var before, after int64
	db := r.api.RDB.Database
	require.NoError(t, r.api.RDB.DB(r.ctx).Model(&DeviceProfileVersion{}).Where("device_profile_id = ?", r.profile.ID).Count(&before).Error)
	armed, restored := false, false
	// The detection_rules read is the last child read in the pre-transaction
	// snapshot build. Arm only after it completes, so neither the initial token
	// lookup nor that snapshot's device_profiles read can trigger the restore.
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:review_snapshot_read", func(tx *gorm.DB) {
		if tx.Statement.Table == "detection_rules" && !restored {
			armed = true
		}
	}))
	defer func() { require.NoError(t, db.Callback().Query().Remove("test:review_snapshot_read")) }()
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:review_restore_draft", func(tx *gorm.DB) {
		if !armed || restored || tx.Statement.Table != "device_profiles" {
			return
		}
		// This is the in-transaction profile lock, after the gates saw draft E.
		// Restore D without changing bookkeeping, so the rebuilt digest matches
		// the approval and only the first frozen-draft check can refuse E.
		restored = true
		tx.AddError(tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE detection_rules SET definition = ? WHERE id = ?", approvedDefinition, r.rule.ID).Error)
	}))
	defer func() { require.NoError(t, db.Callback().Query().Remove("test:review_restore_draft")) }()

	_, err := publishRigReview(r, row)
	require.True(t, restored, "the draft must be restored after the pre-transaction snapshot was read")
	reviewErrorCode(t, err, "REVIEW_STALE_DRAFT_CHANGED")
	require.NoError(t, r.api.RDB.DB(r.ctx).Model(&DeviceProfileVersion{}).Where("device_profile_id = ?", r.profile.ID).Count(&after).Error)
	require.Equal(t, before, after)
}

func TestProtectedPublishLosesToAConcurrentReject(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	protectReviewRig(t, r, DefaultReviewPolicySettings())
	r.changeRule(t, "author")
	row := approveRigReview(t, r, r.run(t), "reviewer")
	var before, after int64
	db := r.api.RDB.Database
	require.NoError(t, r.api.RDB.DB(r.ctx).Model(&DeviceProfileVersion{}).Where("device_profile_id = ?", r.profile.ID).Count(&before).Error)
	rejected := false
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:review_consume_reject", func(tx *gorm.DB) {
		if rejected || tx.Statement.Table != "automation_reviews" {
			return
		}
		set, ok := tx.Statement.Dest.(map[string]any)
		if !ok || set["state"] != ReviewStateConsumed {
			return
		}
		rejected = true
		// SQLite cannot run a second writer while this transaction holds its
		// read locks. Simulate the committed reject on this connection, then
		// start the losing publish's transaction again: its rollback must not
		// undo the reject. No publish writes have happened at this point.
		// Raw SQL bypasses Update callbacks, avoiding recursion.
		raw := tx.Session(&gorm.Session{NewDB: true})
		if err := raw.Exec("UPDATE automation_reviews SET state = ?, revision = revision + 1 WHERE id = ?", ReviewStateRejected, row.ID).Error; err != nil {
			tx.AddError(err)
			return
		}
		if err := raw.Exec("COMMIT").Error; err != nil {
			tx.AddError(err)
			return
		}
		tx.AddError(raw.Exec("BEGIN").Error)
	}))
	defer func() { require.NoError(t, db.Callback().Update().Remove("test:review_consume_reject")) }()

	_, err := publishRigReview(r, row)
	require.True(t, rejected, "the competing reject must run at the consume CAS")
	reviewErrorCode(t, err, "REVIEW_ALREADY_USED")
	require.NoError(t, r.api.RDB.DB(r.ctx).Model(&DeviceProfileVersion{}).Where("device_profile_id = ?", r.profile.ID).Count(&after).Error)
	require.Equal(t, before, after)
	stored, err := r.api.AutomationReviewByToken(r.ctx, row.Token)
	require.NoError(t, err)
	require.Equal(t, ReviewStateRejected, stored.State)
	require.Equal(t, row.Revision+1, stored.Revision)
	require.Nil(t, stored.ConsumedVersion)
}

func TestBreakGlassRollbackRefusesIneligibleVersion(t *testing.T) {
	r := newAutomationReviewRig(t, false)
	r.rule.Enabled = true
	r.rule.Definition = datatypes.JSON(`{"metric":"temp_c","thresholdAttr":"limit"}`)
	require.NoError(t, r.api.RDB.DB(r.ctx).Save(r.rule).Error)
	bad, err := r.api.PublishDeviceProfile(r.ctx, "profile", nil, nil, "publisher")
	require.NoError(t, err)
	r.rule.Definition = datatypes.JSON(`{"metric":"temp_c","threshold":26}`)
	require.NoError(t, r.api.RDB.DB(r.ctx).Save(r.rule).Error)
	good, err := r.api.PublishDeviceProfile(r.ctx, "profile", nil, nil, "publisher")
	require.NoError(t, err)
	protectReviewRig(t, r, DefaultReviewPolicySettings())
	var before, after int64
	db := r.api.RDB.DB(r.ctx)
	require.NoError(t, db.Model(&DeviceProfileVersion{}).Where("device_profile_id = ?", r.profile.ID).Count(&before).Error)
	reason := "restore previous settings during incident"
	ctx, _ := reviewIdentity("operator")
	_, err = r.api.RollbackDeviceProfileWithReason(ctx, "profile", bad.Version, &reason)
	reviewErrorCode(t, err, "PROTECTION_INELIGIBLE")
	var profile DeviceProfile
	require.NoError(t, db.First(&profile, r.profile.ID).Error)
	require.True(t, profile.ActiveVersion.Valid)
	require.Equal(t, good.Version, profile.ActiveVersion.Int32)
	require.NoError(t, db.Model(&DeviceProfileVersion{}).Where("device_profile_id = ?", r.profile.ID).Count(&after).Error)
	require.Equal(t, before, after)
	var breakGlassCount int64
	require.NoError(t, db.Model(&AutomationReviewBreakGlass{}).Where("device_profile_id = ?", r.profile.ID).Count(&breakGlassCount).Error)
	require.Zero(t, breakGlassCount)
}

func TestEveryLooseningDimensionIsPending(t *testing.T) {
	for _, tc := range []struct {
		name     string
		stricter func(*ReviewPolicySettings)
		looser   func(*ReviewPolicySettings)
	}{
		{"approvals", func(p *ReviewPolicySettings) { p.RequiredApprovals = 2 }, func(p *ReviewPolicySettings) { p.RequiredApprovals = 1 }},
		{"self approval", func(p *ReviewPolicySettings) { p.AllowSelfApproval = false }, func(p *ReviewPolicySettings) { p.AllowSelfApproval = true }},
		{"approval TTL", func(p *ReviewPolicySettings) { p.ApprovalTtlSeconds = 3600 }, func(p *ReviewPolicySettings) { p.ApprovalTtlSeconds = 604800 }},
		{"step-up age", func(p *ReviewPolicySettings) { p.StepUpMaxAgeSeconds = 60 }, func(p *ReviewPolicySettings) { p.StepUpMaxAgeSeconds = 3600 }},
		{"unprotect", func(p *ReviewPolicySettings) { p.Required = true }, func(p *ReviewPolicySettings) { p.Required = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			strict := DefaultReviewPolicySettings()
			strict.Required = true
			tc.stricter(&strict)
			loose := strict
			tc.looser(&loose)
			t.Run("loosening", func(t *testing.T) {
				r := newAutomationReviewRig(t, true)
				original := protectReviewRig(t, r, strict)
				view, applied, err := r.api.SetAutomationReviewPolicy(r.ctx, "profile", loose)
				require.NoError(t, err)
				require.False(t, applied)
				require.NotNil(t, view.Pending)
				require.Equal(t, "PENDING", view.Pending.State)
				require.Equal(t, strict, view.Effective)
				require.Equal(t, strict, view.Stored.Settings())
				require.Equal(t, original.Stored.Revision, view.Stored.Revision)
				stored, err := r.api.AutomationReviewPolicyFor(r.ctx, "profile")
				require.NoError(t, err)
				require.NotNil(t, stored.Pending)
				require.Equal(t, view.Pending.Token, stored.Pending.Token)
				require.Equal(t, "PENDING", stored.Pending.State)
				require.Equal(t, strict, stored.Effective)
				require.Equal(t, strict, stored.Stored.Settings())
			})
			if tc.name == "unprotect" {
				return // Enabling protection is already exercised by protectReviewRig.
			}
			t.Run("tightening", func(t *testing.T) {
				r := newAutomationReviewRig(t, true)
				original := protectReviewRig(t, r, loose)
				view, applied, err := r.api.SetAutomationReviewPolicy(r.ctx, "profile", strict)
				require.NoError(t, err)
				require.True(t, applied)
				require.Nil(t, view.Pending)
				require.Equal(t, strict, view.Effective)
				require.Equal(t, strict, view.Stored.Settings())
				require.Equal(t, original.Stored.Revision+1, view.Stored.Revision)
				stored, err := r.api.AutomationReviewPolicyFor(r.ctx, "profile")
				require.NoError(t, err)
				require.Nil(t, stored.Pending)
				require.Equal(t, strict, stored.Effective)
				require.Equal(t, strict, stored.Stored.Settings())
			})
		})
	}
}

// A self-approval counted while the policy allowed it stops counting once the policy forbids
// it: the publish re-tallies the approvals under the policy in force, not the one at approval.
func TestProtectedPublishRetalliesSelfApprovalUnderTheCurrentPolicy(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	settings := DefaultReviewPolicySettings()
	settings.AllowSelfApproval = true
	protectReviewRig(t, r, settings)
	row := r.run(t)
	approved := approveRigReview(t, r, row, "creator")
	require.Equal(t, ReviewStateApproved, approved.State)
	settings.AllowSelfApproval = false
	view := protectReviewRig(t, r, settings)
	require.False(t, view.Effective.AllowSelfApproval)
	var before, after int64
	require.NoError(t, r.api.RDB.DB(r.ctx).Model(&DeviceProfileVersion{}).Count(&before).Error)
	_, err := publishRigReview(r, approved)
	reviewErrorCode(t, err, "REVIEW_STALE_POLICY_CHANGED")
	require.NoError(t, r.api.RDB.DB(r.ctx).Model(&DeviceProfileVersion{}).Count(&after).Error)
	require.Equal(t, before, after)
}

func storedReviewApprovals(t *testing.T, r *automationReviewRig, token string) []ReviewApproval {
	t.Helper()
	stored, err := r.api.AutomationReviewByToken(r.ctx, token)
	require.NoError(t, err)
	var approvals []ReviewApproval
	require.NoError(t, json.Unmarshal(stored.Approvals, &approvals))
	return approvals
}

// An approval records the incarnation of the identity that approved, asked about the sign-in
// the approval was made through and the authorities a publish later requires.
func TestReviewApprovalRecordsTheApproverIncarnation(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	// Two approvals required, so the review is still pending when the same person approves again.
	settings := DefaultReviewPolicySettings()
	settings.RequiredApprovals = 2
	protectReviewRig(t, r, settings)
	r.changeRule(t, "author")
	row := approveRigReview(t, r, r.run(t), "reviewer")
	standing := r.api.PrincipalStanding.(*fakePrincipalStanding)
	require.Equal(t, []PrincipalSession{{Principal: "reviewer", Sid: "sid-reviewer"}}, standing.asked)
	approvals := storedReviewApprovals(t, r, row.Token)
	require.Len(t, approvals, 1)
	require.Equal(t, "reviewer", approvals[0].Sub)
	require.Equal(t, "inc:reviewer", approvals[0].Incarnation)
	// Approving again is answered from the stored approval once the approver is confirmed as the
	// incarnation that made it.
	again := approveRigReview(t, r, row, "reviewer")
	require.Equal(t, row.Token, again.Token)
	require.Equal(t, 2, standing.approvals)
	require.Len(t, storedReviewApprovals(t, r, row.Token), 1)
}

// 🔴 A token that names no sign-in is refused even when its principal already approved: the
// duplicate answer is success, and success is not what a sid-less token is owed.
func TestReviewApprovalRetryWithoutSignInIsRefused(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	settings := DefaultReviewPolicySettings()
	settings.RequiredApprovals = 2
	protectReviewRig(t, r, settings)
	r.changeRule(t, "author")
	row := approveRigReview(t, r, r.run(t), "reviewer")
	require.Equal(t, row.Token, approveRigReview(t, r, row, "reviewer").Token,
		"control: a retry through a sign-in is answered from the stored approval")

	ctx, a := reviewIdentity("reviewer")
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.SessionID = ""
	_, err := r.api.ApproveAutomationReview(auth.WithClaims(ctx, claims), a, row.Token, row.ReviewDigest)
	reviewErrorCode(t, err, "NOT_A_PERSON")
	require.Len(t, storedReviewApprovals(t, r, row.Token), 1, "the stored approval is unchanged")
}

// An approval that cannot be bound to the approver's identity is not recorded.
func TestReviewApprovalRefusedWhenItCannotBeBound(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		prepare    func(*automationReviewRig) context.Context
	}{
		{"standing not wired", "REVIEW_UNAVAILABLE", func(r *automationReviewRig) context.Context {
			r.api.PrincipalStanding = nil
			return nil
		}},
		{"standing answers only by email", "REVIEW_UNAVAILABLE", func(r *automationReviewRig) context.Context {
			r.api.PrincipalStanding = emailOnlyStanding{&fakePrincipalStanding{}}
			return nil
		}},
		{"standing unanswerable", "REVIEW_UNAVAILABLE", func(r *automationReviewRig) context.Context {
			r.api.PrincipalStanding = &fakePrincipalStanding{err: errors.New("user-management down")}
			return nil
		}},
		{"approver does not qualify", "APPROVER_NO_LONGER_QUALIFIES", func(r *automationReviewRig) context.Context {
			r.api.PrincipalStanding = &fakePrincipalStanding{denied: true}
			return nil
		}},
		{"token names no sign-in", "NOT_A_PERSON", func(r *automationReviewRig) context.Context {
			ctx, _ := reviewIdentity("reviewer")
			claims, _ := auth.ClaimsFromContext(ctx)
			claims.SessionID = ""
			return auth.WithClaims(ctx, claims)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAutomationReviewRig(t, true)
			protectReviewRig(t, r, DefaultReviewPolicySettings())
			r.changeRule(t, "author")
			row := r.run(t)
			ctx := tc.prepare(r)
			if ctx == nil {
				ctx, _ = reviewIdentity("reviewer")
			}
			_, a := reviewIdentity("reviewer")
			_, err := r.api.ApproveAutomationReview(ctx, a, row.Token, row.ReviewDigest)
			reviewErrorCode(t, err, tc.code)
			require.Empty(t, storedReviewApprovals(t, r, row.Token), "a refused approval recorded nothing")
		})
	}
}

// 🔴 THE RULING. An approval is bound to the approver's identity, not to the sign-in it was made
// through: the approver signing out does not withdraw it. Publish asks about the incarnation
// recorded at approval and never the email alone.
func TestProtectedPublishChecksTheRecordedIncarnation(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	protectReviewRig(t, r, DefaultReviewPolicySettings())
	r.changeRule(t, "author")
	row := approveRigReview(t, r, r.run(t), "reviewer")
	// The approver has since signed out: the sign-in no longer exists, the incarnation is unchanged.
	standing := &fakePrincipalStanding{}
	r.api.PrincipalStanding = standing
	_, err := publishRigReview(r, row)
	require.NoError(t, err)
	require.Equal(t, [][]PrincipalIncarnation{{{Principal: "reviewer", Incarnation: "inc:reviewer"}}}, standing.boundAsked)
	require.Zero(t, standing.calls, "an incarnation-bound approval was checked by email")
}

// v115ReviewApproval freezes the stored fields of v1.15.0's ReviewApproval.
type v115ReviewApproval struct {
	actiongate.Approval
	PolicyRevision int    `json:"policyRevision"`
	Incarnation    string `json:"incarnation,omitempty"`
}

func TestV115ReviewApprovalRollingCompatibility(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	protectReviewRig(t, r, DefaultReviewPolicySettings())
	r.changeRule(t, "author")
	approved := approveRigReview(t, r, r.run(t), "reviewer")

	var stored []v115ReviewApproval
	require.NoError(t, json.Unmarshal(approved.Approvals, &stored))
	require.Len(t, stored, 1)
	require.Equal(t, "reviewer", stored[0].Sub)
	require.Equal(t, "inc:reviewer", stored[0].Incarnation)
	require.NotZero(t, stored[0].At)
	require.Contains(t, stored[0].Amr, auth.AmrMFA)
	require.NotNil(t, stored[0].MfaTime)

	raw, err := actiongate.Canonical(stored)
	require.NoError(t, err)
	require.NoError(t, r.api.RDB.DB(r.ctx).Model(approved).Update("approvals", datatypes.JSON(raw)).Error)
	standing := &fakePrincipalStanding{}
	r.api.PrincipalStanding = standing
	_, err = publishRigReview(r, approved)
	require.NoError(t, err)
	require.Equal(t, [][]PrincipalIncarnation{{{Principal: "reviewer", Incarnation: "inc:reviewer"}}}, standing.boundAsked)
	require.Zero(t, standing.calls)
}

func TestPendingV114ApprovalCanStillQualifyAfterSevenDays(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	settings := DefaultReviewPolicySettings()
	settings.RequiredApprovals = 2
	settings.ApprovalTtlSeconds = 7 * 24 * 60 * 60
	view := protectReviewRig(t, r, settings)
	r.changeRule(t, "author")
	row := r.run(t)

	// A v1.14 pod wrote just the first approval. Its age exceeds even the longest
	// approval TTL, which starts only when the second approver makes the review approved.
	at := reviewNow().UTC().Add(-8 * 24 * time.Hour)
	mfa := at.Add(-time.Minute)
	_, first := reviewIdentity("first")
	raw, err := actiongate.Canonical([]v115ReviewApproval{{
		Approval:       actiongate.Approval{Sub: first.Principal, Amr: first.Amr, MfaTime: &mfa, At: at},
		PolicyRevision: int(view.Stored.Revision),
	}})
	require.NoError(t, err)
	require.NoError(t, r.api.RDB.DB(r.ctx).Model(row).Update("approvals", datatypes.JSON(raw)).Error)

	row = approveRigReview(t, r, row, "second")
	require.Equal(t, ReviewStateApproved, row.State)
	require.NotNil(t, row.ApprovedAt)
	require.NotNil(t, row.ExpiresAt)
	require.WithinDuration(t, reviewNow(), *row.ApprovedAt, time.Minute)
	require.Equal(t, 7*24*time.Hour, row.ExpiresAt.Sub(*row.ApprovedAt))
	approvals := storedReviewApprovals(t, r, row.Token)
	require.Len(t, approvals, 2)
	require.Equal(t, "first", approvals[0].Sub)
	require.Empty(t, approvals[0].Incarnation, "the later writer carried the old approval forward")
	require.Equal(t, "inc:second", approvals[1].Incarnation)

	standing := &fakePrincipalStanding{}
	r.api.PrincipalStanding = standing
	_, err = publishRigReview(r, row)
	require.NoError(t, err)
	require.Equal(t, 1, standing.calls)
	require.Equal(t, [][]PrincipalIncarnation{{{Principal: "second", Incarnation: "inc:second"}}}, standing.boundAsked)
}

// 🔴 APPROVALS RECORDED WITHOUT AN INCARNATION KEEP TODAY'S CHECK. An approval made before this
// release, or through an older device-management pod during the rolling upgrade, carries none;
// it is checked by email, exactly as before, and only it is.
func TestProtectedPublishKeepsEmailStandingForApprovalsWithoutAnIncarnation(t *testing.T) {
	strip := func(t *testing.T, r *automationReviewRig, row *AutomationReview, subs ...string) {
		t.Helper()
		approvals := storedReviewApprovals(t, r, row.Token)
		for i := range approvals {
			if slices.Contains(subs, approvals[i].Sub) {
				approvals[i].Incarnation = ""
			}
		}
		raw, err := actiongate.Canonical(approvals)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "inc:"+subs[0])
		require.NoError(t, r.api.RDB.DB(r.ctx).Model(&AutomationReview{}).Where("token = ?", row.Token).Update("approvals", datatypes.JSON(raw)).Error)
	}
	t.Run("email qualifies", func(t *testing.T) {
		r := newAutomationReviewRig(t, true)
		protectReviewRig(t, r, DefaultReviewPolicySettings())
		r.changeRule(t, "author")
		row := approveRigReview(t, r, r.run(t), "reviewer")
		strip(t, r, row, "reviewer")
		standing := &fakePrincipalStanding{}
		// A checker that answers only by email is enough for such an approval.
		r.api.PrincipalStanding = emailOnlyStanding{standing}
		_, err := publishRigReview(r, row)
		require.NoError(t, err)
		require.Equal(t, 1, standing.calls)
		require.Zero(t, standing.bound)
	})
	t.Run("email no longer qualifies", func(t *testing.T) {
		r := newAutomationReviewRig(t, true)
		protectReviewRig(t, r, DefaultReviewPolicySettings())
		r.changeRule(t, "author")
		row := approveRigReview(t, r, r.run(t), "reviewer")
		strip(t, r, row, "reviewer")
		r.api.PrincipalStanding = &fakePrincipalStanding{denied: true}
		_, err := publishRigReview(r, row)
		reviewErrorCode(t, err, "APPROVER_NO_LONGER_QUALIFIES")
	})
	t.Run("one of each", func(t *testing.T) {
		r := newAutomationReviewRig(t, true)
		settings := DefaultReviewPolicySettings()
		settings.RequiredApprovals = 2
		protectReviewRig(t, r, settings)
		r.changeRule(t, "author")
		row := approveRigReview(t, r, approveRigReview(t, r, r.run(t), "first"), "second")
		strip(t, r, row, "first")
		standing := &fakePrincipalStanding{}
		r.api.PrincipalStanding = standing
		_, err := publishRigReview(r, row)
		require.NoError(t, err)
		require.Equal(t, 1, standing.calls, "the approval without an incarnation is checked by email")
		require.Equal(t, [][]PrincipalIncarnation{{{Principal: "second", Incarnation: "inc:second"}}}, standing.boundAsked)
	})
}

// 🔴 A retry by a principal who already approved is answered from the stored approval only when
// it was made by the identity incarnation approving NOW. Otherwise (the email deleted and
// re-created, a password or second-factor reset, a disable, or an approval recorded before
// approvals were bound) the stored approval would fail every publish, yet the retry was told it
// succeeded and the review could only be approved past it. The retry replaces it with the
// current incarnation's own approval instead, and an approver who no longer qualifies is refused.
func TestReviewApprovalRetryRebindsAStaleApproval(t *testing.T) {
	for _, tc := range []struct {
		name   string
		before func(t *testing.T, r *automationReviewRig, row *AutomationReview)
	}{
		{"incarnation rotated", func(t *testing.T, r *automationReviewRig, row *AutomationReview) {
			r.api.PrincipalStanding.(*fakePrincipalStanding).incarnations = map[string]string{"reviewer": "inc:reviewer-again"}
		}},
		{"recorded unbound", func(t *testing.T, r *automationReviewRig, row *AutomationReview) {
			approvals := storedReviewApprovals(t, r, row.Token)
			approvals[0].Incarnation = ""
			raw, err := json.Marshal(approvals)
			require.NoError(t, err)
			require.NoError(t, r.api.RDB.DB(r.ctx).Model(&AutomationReview{}).Where("token = ?", row.Token).Update("approvals", datatypes.JSON(raw)).Error)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAutomationReviewRig(t, true)
			settings := DefaultReviewPolicySettings()
			settings.RequiredApprovals = 2
			protectReviewRig(t, r, settings)
			r.changeRule(t, "author")
			row := approveRigReview(t, r, r.run(t), "reviewer")
			tc.before(t, r, row)
			want := r.api.PrincipalStanding.(*fakePrincipalStanding).current("reviewer")

			approveRigReview(t, r, row, "reviewer")
			approvals := storedReviewApprovals(t, r, row.Token)
			require.Len(t, approvals, 1, "a retry is still one approval per person")
			require.Equal(t, want, approvals[0].Incarnation, "the retry did not bind the approval to the approver now")

			approved := approveRigReview(t, r, row, "second")
			require.Equal(t, ReviewStateApproved, approved.State)
			_, err := publishRigReview(r, approved)
			require.NoError(t, err, "the review was wedged on the stale approval")
		})
	}
	t.Run("approver no longer qualifies", func(t *testing.T) {
		r := newAutomationReviewRig(t, true)
		settings := DefaultReviewPolicySettings()
		settings.RequiredApprovals = 2
		protectReviewRig(t, r, settings)
		r.changeRule(t, "author")
		row := approveRigReview(t, r, r.run(t), "reviewer")
		r.api.PrincipalStanding.(*fakePrincipalStanding).denied = true
		ctx, a := reviewIdentity("reviewer")
		_, err := r.api.ApproveAutomationReview(ctx, a, row.Token, row.ReviewDigest)
		reviewErrorCode(t, err, "APPROVER_NO_LONGER_QUALIFIES")
		approvals := storedReviewApprovals(t, r, row.Token)
		require.Len(t, approvals, 1)
		require.Equal(t, "inc:reviewer", approvals[0].Incarnation, "a refused retry changed the stored approval")
	})
}

// 🔴 A retry that loses the compare-and-set reloads the review and asks for the approver's
// incarnation AGAIN. Here, while the first request is in flight, the reviewer's sessions are
// all ended (a rotation) and the reviewer approves again through a NEW sign-in. The first
// request's retry is then asked about a sign-in that has ended: it is refused, and the fresh
// approval stands. An answer cached from before the race would have overwritten it with an
// incarnation that fails every publish.
func TestReviewApprovalRetryAsksAgainAfterLosingTheRace(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	settings := DefaultReviewPolicySettings()
	settings.RequiredApprovals = 2
	protectReviewRig(t, r, settings)
	r.changeRule(t, "author")
	row := approveRigReview(t, r, r.run(t), "reviewer")
	standing := r.api.PrincipalStanding.(*fakePrincipalStanding)
	standing.incarnations = map[string]string{"reviewer": "inc:reviewer-2"}

	raced := false
	standing.onAsk = func() {
		if raced {
			return
		}
		raced = true
		// Answered "inc:reviewer-2"; before the write, the incarnation rotates, ending the
		// sign-in this request came through, and the reviewer approves through a new one.
		standing.incarnations = map[string]string{"reviewer": "inc:reviewer-3"}
		standing.ended = map[string]bool{"sid-reviewer": true}
		ctx, a := reviewIdentity("reviewer")
		claims, _ := auth.ClaimsFromContext(ctx)
		claims.SessionID = "sid-reviewer-new"
		a.Sid = "sid-reviewer-new"
		_, err := r.api.ApproveAutomationReview(auth.WithClaims(ctx, claims), a, row.Token, row.ReviewDigest)
		require.NoError(t, err)
	}
	ctx, a := reviewIdentity("reviewer")
	_, err := r.api.ApproveAutomationReview(ctx, a, row.Token, row.ReviewDigest)
	require.True(t, raced)
	reviewErrorCode(t, err, "APPROVER_NO_LONGER_QUALIFIES")
	approvals := storedReviewApprovals(t, r, row.Token)
	require.Len(t, approvals, 1)
	require.Equal(t, "inc:reviewer-3", approvals[0].Incarnation, "the fresh approval did not stand")
}
