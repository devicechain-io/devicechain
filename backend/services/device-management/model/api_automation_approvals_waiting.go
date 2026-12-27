// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// One read looks at no more than this many of the newest pending rows, and builds the live draft of
// no more than this many profiles. Past either bound the answer says Limited.
const (
	waitingRowLimit     = 200
	waitingProfileLimit = 50
)

// unknownIncarnation: user-management did not say which identity is asking.
const unknownIncarnation = "?"

// AutomationReviewWaiting is a change review the caller may approve now.
type AutomationReviewWaiting struct {
	Review            AutomationReview
	ProfileToken      string
	Approvals         int
	RequiredApprovals int
}

// AutomationPolicyChangeWaiting is a protection change the caller may approve now.
type AutomationPolicyChangeWaiting struct {
	Change       AutomationReviewPolicyChange
	ProfileToken string
}

type AutomationApprovalsWaiting struct {
	Reviews       []AutomationReviewWaiting
	PolicyChanges []AutomationPolicyChangeWaiting
	Limited       bool
}

// waitingProfile is what deciding needs to know about one profile, read once per answer.
type waitingProfile struct {
	token string
	view  *AutomationReviewPolicyView
}

// AutomationApprovalsWaiting lists what waits for THIS person across every profile: it applies the
// refusals ApproveAutomationReview and ApproveAutomationReviewPolicyChange make before the second
// factor, so nothing is offered that those would refuse as stale or as the caller's own. It decides
// nothing; both operations check again. Reviews need event:read and are left out without it.
func (api *Api) AutomationApprovalsWaiting(ctx context.Context) (*AutomationApprovalsWaiting, error) {
	person, err := policyPerson(ctx)
	if err != nil {
		return nil, err
	}
	out := &AutomationApprovalsWaiting{}
	now := reviewNow().UTC()

	var changes []AutomationReviewPolicyChange
	if err := api.RDB.DB(ctx).Where("state = ? AND proposed_by <> ? AND (effective_at IS NULL OR effective_at > ?)", "PENDING", person.Principal, now).
		Order("id DESC").Limit(waitingRowLimit + 1).Find(&changes).Error; err != nil {
		return nil, err
	}
	var reviews []AutomationReview
	if auth.Authorize(ctx, auth.EventRead) == nil {
		// The result and the envelopes can be large and are not part of a list.
		if err := api.RDB.DB(ctx).Select("id", "created_at", "tenant_id", "token", "device_profile_id", "kind", "rule_token",
			"baseline_activation_id", "draft_digest", "draft_authors", "outcome", "state", "approvals", "created_by").
			Where("state = ? AND outcome IN ?", ReviewStateRan, []string{ReviewOutcomePassed, ReviewOutcomeNoAutomationChange}).
			Order("id DESC").Limit(waitingRowLimit + 1).Find(&reviews).Error; err != nil {
			return nil, err
		}
	}
	out.Limited = len(changes) > waitingRowLimit || len(reviews) > waitingRowLimit
	changes, reviews = changes[:min(len(changes), waitingRowLimit)], reviews[:min(len(reviews), waitingRowLimit)]

	profiles, err := api.waitingProfiles(ctx, changes, reviews)
	if err != nil {
		return nil, err
	}
	for _, change := range changes {
		p := profiles[change.DeviceProfileId]
		// Only the newest pending change of a profile can be approved, and only over the policy it was proposed on.
		if p == nil || p.view.Pending == nil || p.view.Pending.ID != change.ID || p.view.Stored == nil || p.view.Stored.Revision != change.BaseRevision {
			continue
		}
		out.PolicyChanges = append(out.PolicyChanges, AutomationPolicyChangeWaiting{Change: change, ProfileToken: p.token})
	}
	var candidates []AutomationReviewWaiting
	var drafts []uint
	incarnation := ""
	for _, review := range reviews {
		p := profiles[review.DeviceProfileId]
		if p == nil {
			continue
		}
		var authors []string
		var approvals []ReviewApproval
		if err := json.Unmarshal(review.DraftAuthors, &authors); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(review.Approvals, &approvals); err != nil {
			return nil, err
		}
		if ownReview(p.view.Effective, review.CreatedBy, authors, person.Principal) {
			continue
		}
		standing := len(approvals)
		if i := voteOf(approvals, person.Principal); i >= 0 {
			// Only a sign-in under this email can say whether the vote was this identity's, so
			// user-management is asked, once per answer, and only when there is such a vote.
			if incarnation == "" {
				if incarnation, err = api.approverIncarnation(ctx, person); err != nil {
					out.Limited = true
					incarnation = unknownIncarnation
				}
			}
			if incarnation == unknownIncarnation || approvals[i].castBy(incarnation) {
				continue
			}
			standing--
		}
		if !slices.Contains(drafts, review.DeviceProfileId) {
			if len(drafts) == waitingProfileLimit {
				out.Limited = true
				continue
			}
			drafts = append(drafts, review.DeviceProfileId)
		}
		candidates = append(candidates, AutomationReviewWaiting{Review: review, ProfileToken: p.token,
			Approvals: standing, RequiredApprovals: p.view.Effective.RequiredApprovals})
	}
	if len(candidates) == 0 {
		return out, nil
	}
	digests, err := api.draftDigests(ctx, drafts)
	if err != nil {
		return nil, err
	}
	activations, err := api.latestActivationIds(ctx, drafts)
	if err != nil {
		return nil, err
	}
	for _, c := range candidates {
		id := c.Review.DeviceProfileId
		if digest, ok := digests[id]; ok && digest == c.Review.DraftDigest && activations[id] != 0 && activations[id] == c.Review.BaselineActivationId {
			out.Reviews = append(out.Reviews, c)
		}
	}
	return out, nil
}

// waitingProfiles reads the profiles and their policies in three statements, however many there are.
func (api *Api) waitingProfiles(ctx context.Context, changes []AutomationReviewPolicyChange, reviews []AutomationReview) (map[uint]*waitingProfile, error) {
	ids := make([]uint, 0, len(changes)+len(reviews))
	for _, c := range changes {
		ids = append(ids, c.DeviceProfileId)
	}
	for _, r := range reviews {
		ids = append(ids, r.DeviceProfileId)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	out := make(map[uint]*waitingProfile, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	db := api.RDB.DB(ctx)
	rows, err := rdb.FindByIds[DeviceProfile](db.Select("id", "token"), ids)
	if err != nil {
		return nil, err
	}
	var policies []*AutomationReviewPolicy
	if err := rdb.FindByKeys(db, &policies, "device_profile_id", ids); err != nil {
		return nil, err
	}
	var pending []*AutomationReviewPolicyChange
	if err := rdb.FindByKeys(db.Where("state = ?", "PENDING").Order("id"), &pending, "device_profile_id", ids); err != nil {
		return nil, err
	}
	stored := make(map[uint]*AutomationReviewPolicy, len(policies))
	for _, p := range policies {
		stored[p.DeviceProfileId] = p
	}
	// In id order, so the newest pending change of a profile is the one kept.
	newest := make(map[uint]*AutomationReviewPolicyChange, len(pending))
	for _, c := range pending {
		newest[c.DeviceProfileId] = c
	}
	now := reviewNow().UTC()
	for _, row := range rows {
		p, c := stored[row.ID], newest[row.ID]
		out[row.ID] = &waitingProfile{token: row.Token, view: &AutomationReviewPolicyView{Stored: p, Pending: c, Effective: effectivePolicy(p, c, now)}}
	}
	return out, nil
}

func (api *Api) latestActivationIds(ctx context.Context, profiles []uint) (map[uint]uint, error) {
	var rows []struct{ DeviceProfileId, Latest uint }
	if err := rdb.FindByKeys(api.RDB.DB(ctx).Model(&DeviceProfileActivation{}).Select("device_profile_id", "MAX(id) AS latest").
		Group("device_profile_id"), &rows, "device_profile_id", profiles); err != nil {
		return nil, err
	}
	out := make(map[uint]uint, len(rows))
	for _, row := range rows {
		out[row.DeviceProfileId] = row.Latest
	}
	return out, nil
}
