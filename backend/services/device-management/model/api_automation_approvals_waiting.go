// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/devicechain-io/dc-microservice/auth"
)

// One read looks at no more than this many of the newest pending rows, and builds the live draft of
// no more than this many profiles. Past either bound the answer says Limited.
const (
	waitingRowLimit     = 200
	waitingProfileLimit = 50
)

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
	token       string
	view        *AutomationReviewPolicyView
	draftDigest string
	activation  uint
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
	drafts := 0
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
		if slices.ContainsFunc(approvals, func(a ReviewApproval) bool { return a.Sub == person.Principal }) ||
			!p.view.Effective.AllowSelfApproval && (review.CreatedBy == person.Principal || slices.Contains(authors, person.Principal)) {
			continue
		}
		if p.draftDigest == "" {
			if drafts == waitingProfileLimit {
				out.Limited = true
				continue
			}
			drafts++
			if err := api.readWaitingDraft(ctx, review.DeviceProfileId, p); err != nil {
				return nil, err
			}
		}
		if p.draftDigest != review.DraftDigest || p.activation != review.BaselineActivationId {
			continue
		}
		out.Reviews = append(out.Reviews, AutomationReviewWaiting{Review: review, ProfileToken: p.token,
			Approvals: len(approvals), RequiredApprovals: p.view.Effective.RequiredApprovals})
	}
	return out, nil
}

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
	var rows []DeviceProfile
	// At most 2*waitingRowLimit ids, far below the parameter limit.
	if err := api.RDB.DB(ctx).Select("id", "token").Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	now := reviewNow().UTC()
	for _, row := range rows {
		view, err := reviewPolicyView(api.RDB.DB(ctx), row.ID, now)
		if err != nil {
			return nil, err
		}
		out[row.ID] = &waitingProfile{token: row.Token, view: view}
	}
	return out, nil
}

func (api *Api) readWaitingDraft(ctx context.Context, id uint, p *waitingProfile) error {
	digest, err := api.CurrentDraftDigest(ctx, id)
	if err != nil {
		return err
	}
	activation, err := api.latestReviewActivation(ctx, id)
	if err != nil {
		return err
	}
	p.draftDigest = digest
	if activation != nil {
		p.activation = activation.ID
	}
	return nil
}
