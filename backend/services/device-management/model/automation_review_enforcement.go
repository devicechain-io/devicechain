// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type PrincipalStandingChecker interface {
	PrincipalStanding(context.Context, []string, []string) (map[string]bool, error)
}

// PrincipalSession is a person named by sign-in name together with the sign-in (the token's
// "sid" claim) the asking token descends from.
type PrincipalSession struct {
	Principal string
	Sid       string
}

// PrincipalSessionStandingChecker is PrincipalStandingChecker bound to a sign-in: a pair
// qualifies only while that sign-in is open, was started under the identity's current
// incarnation, and the membership qualifies. An empty sid never qualifies.
type PrincipalSessionStandingChecker interface {
	PrincipalSessionStanding(context.Context, []PrincipalSession, []string) (map[PrincipalSession]bool, error)
}

// PrincipalIncarnation names a person by sign-in name and the identity incarnation recorded for
// them at approval: an opaque value user-management derives from the identity's session epoch.
type PrincipalIncarnation struct {
	Principal   string
	Incarnation string
}

// ReviewStandingChecker binds an automation-review approval to the IDENTITY that approved,
// rather than to the email (which a delete and re-create hands to someone else) or to the
// sign-in (which ends when the approver signs out, and an approval must outlive that).
//
// ApproverIncarnation asks about the sign-in an approval is made through and returns the
// incarnation of the identity holding it, or "" when that sign-in does not qualify.
// PrincipalIncarnationStanding later asks whether each recorded incarnation still qualifies:
// the identity holding the email is still that incarnation (no delete and re-create, password
// or second-factor set or reset, disable, or "sign out everywhere" since) and its membership
// still holds the authorities.
type ReviewStandingChecker interface {
	ApproverIncarnation(context.Context, PrincipalSession, []string) (string, error)
	PrincipalIncarnationStanding(context.Context, []PrincipalIncarnation, []string) (map[PrincipalIncarnation]bool, error)
}

// reviewStandingAuthorities are what an approver must hold, at approval and again at publish.
var reviewStandingAuthorities = []string{"device:write", "event:read"}

// reviewApprover is one approver counted towards a protected publish, with the identity
// incarnation recorded at approval ("" for an approval recorded without one).
type reviewApprover struct {
	Sub         string
	Incarnation string
}

func mapAutomationReviewGuard(err error) error {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return err
	}
	code := ""
	const reviewRequired, profileProtected = "DCR01", "DCR02"
	switch rdb.SQLState(pg) {
	case reviewRequired:
		code = "REVIEW_REQUIRED"
	case profileProtected:
		code = "PROFILE_PROTECTED"
	default:
		return err
	}
	message := pg.Message
	if _, after, ok := strings.Cut(message, ": "); ok {
		message = after
	}
	return reviewRefusal(code, message)
}

func qualifyingReviewApprovers(r *AutomationReview, p ReviewPolicySettings) ([]reviewApprover, error) {
	var authors []string
	var approvals []ReviewApproval
	if err := json.Unmarshal(r.DraftAuthors, &authors); err != nil || authors == nil {
		return nil, reviewRefusal("REVIEW_UNAVAILABLE", "review authors are unreadable")
	}
	if err := json.Unmarshal(r.Approvals, &approvals); err != nil || approvals == nil {
		return nil, reviewRefusal("REVIEW_UNAVAILABLE", "review approvals are unreadable")
	}
	// One approver per person; an approval is recorded once per person, so the first counted
	// one is the only one.
	distinct := map[string]reviewApprover{}
	for _, a := range approvals {
		if a.Sub == "" || !p.AllowSelfApproval && (a.Sub == r.CreatedBy || slices.Contains(authors, a.Sub)) {
			continue
		}
		if _, seen := distinct[a.Sub]; seen {
			continue
		}
		if auth.StepUpFreshAt(a.Amr, a.MfaTime, auth.StepUp{MaxAge: time.Duration(p.StepUpMaxAgeSeconds) * time.Second}, a.At) {
			distinct[a.Sub] = reviewApprover{Sub: a.Sub, Incarnation: a.Incarnation}
		}
	}
	out := make([]reviewApprover, 0, len(distinct))
	for _, approver := range distinct {
		out = append(out, approver)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Sub < out[j].Sub })
	return out, nil
}

// checkReviewStanding confirms every counted approver still qualifies, each by the binding
// its approval recorded:
//
//   - an approval that recorded an identity incarnation is asked about that incarnation, never
//     the email alone, so it outlives the approver signing out but not a delete and re-create of
//     the email, a password or second-factor reset, a disable or a "sign out everywhere";
//   - 🔴 an approval recorded WITHOUT one keeps the email-bound check it has always had. That is
//     every approval made by v1.14 or carried forward from it. A pending review does not
//     expire, and v1.15 can retain a v1.14 approval when an additional approval starts the
//     review's expiry window. Retiring this check requires draining those pending reviews
//     as well as any unexpired approved reviews that still depend on the old binding.
func (api *Api) checkReviewStanding(ctx context.Context, approvers []reviewApprover) error {
	return api.checkStandingOf(ctx, approvers, reviewStandingAuthorities)
}

func (api *Api) checkStandingOf(ctx context.Context, approvers []reviewApprover, authorities []string) error {
	if api.PrincipalStanding == nil {
		return reviewRefusal("REVIEW_UNAVAILABLE", "approver standing is unavailable")
	}
	var byEmail []string
	var bound []PrincipalIncarnation
	for _, a := range approvers {
		if a.Incarnation == "" {
			byEmail = append(byEmail, a.Sub)
		} else {
			bound = append(bound, PrincipalIncarnation{Principal: a.Sub, Incarnation: a.Incarnation})
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	qualifies := map[string]bool{}
	if len(byEmail) > 0 {
		standing, err := api.PrincipalStanding.PrincipalStanding(ctx, byEmail, authorities)
		if err != nil || ctx.Err() != nil || len(standing) != len(byEmail) {
			return reviewRefusal("REVIEW_UNAVAILABLE", "approver standing is unavailable")
		}
		for _, sub := range byEmail {
			ok, answered := standing[sub]
			if !answered {
				return reviewRefusal("REVIEW_UNAVAILABLE", "approver standing is incomplete")
			}
			qualifies[sub] = ok
		}
	}
	if len(bound) > 0 {
		checker, ok := api.PrincipalStanding.(ReviewStandingChecker)
		if !ok {
			return reviewRefusal("REVIEW_UNAVAILABLE", "approver standing is unavailable")
		}
		standing, err := checker.PrincipalIncarnationStanding(ctx, bound, authorities)
		if err != nil || ctx.Err() != nil || len(standing) != len(bound) {
			return reviewRefusal("REVIEW_UNAVAILABLE", "approver standing is unavailable")
		}
		for _, p := range bound {
			ok, answered := standing[p]
			if !answered {
				return reviewRefusal("REVIEW_UNAVAILABLE", "approver standing is incomplete")
			}
			qualifies[p.Principal] = ok
		}
	}
	for _, a := range approvers {
		if !qualifies[a.Sub] {
			return reviewRefusal("APPROVER_NO_LONGER_QUALIFIES", fmt.Sprintf("approver %s no longer qualifies", a.Sub))
		}
	}
	return nil
}

// approverIncarnation is the identity incarnation an approval records: the approver's sign-in
// must qualify now, and user-management names the identity holding it. Every failure refuses
// the approval rather than recording one without a binding.
func (api *Api) approverIncarnation(ctx context.Context, approver actiongate.Approver) (string, error) {
	if approver.Sid == "" {
		return "", actiongate.Refusal("NOT_A_PERSON", "automation reviews require a person's own session", true)
	}
	checker, ok := api.PrincipalStanding.(ReviewStandingChecker)
	if !ok {
		return "", reviewRefusal("REVIEW_UNAVAILABLE", "approver standing is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	incarnation, err := checker.ApproverIncarnation(ctx, PrincipalSession{Principal: approver.Principal, Sid: approver.Sid}, reviewStandingAuthorities)
	if err != nil || ctx.Err() != nil {
		return "", reviewRefusal("REVIEW_UNAVAILABLE", "approver standing is unavailable")
	}
	if incarnation == "" {
		return "", reviewRefusal("APPROVER_NO_LONGER_QUALIFIES", fmt.Sprintf("approver %s no longer qualifies", approver.Principal))
	}
	return incarnation, nil
}

func (api *Api) checkProtectedPublish(ctx context.Context, tx *gorm.DB, profile *DeviceProfile, token *string, snapshot datatypes.JSON, p ReviewPolicySettings, now time.Time) (*AutomationReview, error) {
	if token == nil || *token == "" {
		return nil, reviewRefusal("REVIEW_REQUIRED", "this device profile requires an approved automation review to publish")
	}
	var r AutomationReview
	// Lock the review under the profile lock to serialize consumption and rejection.
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token = ?", *token).First(&r).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, reviewRefusal("REVIEW_NOT_FOUND", "the automation review was not found")
		}
		return nil, err
	}
	if r.DeviceProfileId != profile.ID {
		return nil, reviewRefusal("REVIEW_WRONG_PROFILE", "the automation review belongs to another device profile")
	}
	if r.State == ReviewStateConsumed {
		return nil, reviewRefusal("REVIEW_ALREADY_USED", "the automation review has already been published")
	}
	if r.State != ReviewStateApproved || (r.Outcome != ReviewOutcomePassed && r.Outcome != ReviewOutcomeNoAutomationChange) || (r.Kind != ReviewKindRuleChange && r.Kind != ReviewKindNoAutomationChange) {
		return nil, reviewRefusal("REVIEW_NOT_APPROVED", "the automation review is not approved for publish")
	}
	digest, err := reviewDigestOf(&r, profile.Token)
	if err != nil || !reviewEvidenceVerifies(&r) || !actiongate.DigestEqual(digest, r.ReviewDigest) {
		return nil, reviewRefusal(actiongate.CodeDigestMismatch, "the stored review evidence does not verify")
	}
	// Preserve refusal precedence: approval eligibility and evidence verification
	// must succeed before deriving expiry, just as before expiry-aware reads.
	if effectiveReviewState(&r, p, now) == ReviewStateExpired {
		return nil, reviewRefusal("REVIEW_EXPIRED", "the automation review approval has expired")
	}
	if err = checkFrozenReviewDraft(snapshot, &r); err != nil {
		return nil, err
	}
	snap, err := parseProfileSnapshot(snapshot)
	if err != nil {
		return nil, err
	}
	if err = refuseProtectionIneligible(snap); err != nil {
		return nil, err
	}
	var activations []DeviceProfileActivation
	if err = tx.Where("device_profile_id = ?", profile.ID).Order("id DESC").Limit(1).Find(&activations).Error; err != nil {
		return nil, err
	}
	if len(activations) != 1 || activations[0].ID != r.BaselineActivationId {
		return nil, reviewRefusal("REVIEW_STALE_BASELINE_CHANGED", "the active baseline changed after this review")
	}
	approvers, err := qualifyingReviewApprovers(&r, p)
	if err != nil {
		return nil, err
	}
	if len(approvers) < p.RequiredApprovals {
		return nil, reviewRefusal("REVIEW_STALE_POLICY_CHANGED", "the approvals no longer satisfy the current protection policy")
	}
	if err = api.checkReviewStanding(ctx, approvers); err != nil {
		return nil, err
	}
	return &r, nil
}

func checkFrozenReviewDraft(snapshot datatypes.JSON, r *AutomationReview) error {
	digest, err := SnapshotDigest(snapshot)
	if err != nil {
		return err
	}
	if !actiongate.DigestEqual(digest, r.DraftDigest) {
		return reviewRefusal("REVIEW_STALE_DRAFT_CHANGED", "the draft changed after this review")
	}
	return nil
}

func consumeAutomationReview(tx *gorm.DB, r *AutomationReview, next int32, now time.Time) error {
	set := map[string]any{"state": ReviewStateConsumed, "consumed_version": next, "revision": r.Revision + 1, "updated_at": now}
	if tx.Dialector.Name() == "postgres" {
		set["consumed_txid"] = gorm.Expr("txid_current()")
	}
	res := tx.Model(r).Where("id = ? AND state = ? AND revision = ?", r.ID, ReviewStateApproved, r.Revision).Updates(set)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return reviewRefusal("REVIEW_ALREADY_USED", "the automation review has already been published")
	}
	return nil
}
