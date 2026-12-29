// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// promotionScanLimit bounds the open rounds one list reads, the soonest deadline first. A round collects
// votes for a day, and the evidence of each is read with it.
const promotionScanLimit = 200

// WaitingPromotions are the open reviews one person may vote in, soonest deadline first.
type WaitingPromotions struct {
	Reviews []IntentPromotion
	Limited bool
}

// independentReviewer reports whether this person may vote in the latest round: not a requester,
// the owner, the publisher, a draft author, or somebody who voted in it already. A publication
// with an unknown author history has no independent reviewer.
func independentReviewer(subject PromotionSubject, rounds []promotionRound, person string) bool {
	if subject.Authors == nil || person == subject.Owner || person == subject.Publisher || slices.Contains(subject.Authors, person) {
		return false
	}
	return !slices.ContainsFunc(rounds, func(r promotionRound) bool { return r.RequestedBy == person }) &&
		!slices.ContainsFunc(rounds[len(rounds)-1].Votes, func(v promotionVote) bool { return v.Principal == person })
}

// openPromotions selects the reviews whose latest round still collects votes at now and whose subject is
// still the intent's current one (subjectPublished, subjectPlanned and the policy generation), soonest
// deadline first. The database filters them, so finished and superseded reviews never use up the limit.
// The rounds are a JSON array, and the last one is the current one.
func openPromotions(tx *gorm.DB, tenant string, now time.Time, generation int64) *gorm.DB {
	subject := func(field string) string {
		if isPostgres(tx) {
			return "evidence::jsonb -> 'Subject' ->> '" + field + "'"
		}
		return "json_extract(evidence, '$.Subject." + field + "')"
	}
	number := func(field string) string { return "CAST(" + subject(field) + " AS bigint)" }
	planned := tx.Model(&IntentRuntime{}).Select("1").
		Where("intent_runtime.tenant_id = ? AND intent_runtime.intent_id = intents.id", tenant).
		Where("intent_runtime.last_plan_id = " + number("PlanID"))
	current := tx.Model(&Intent{}).Select("1").
		Where("intents.tenant_id = ? AND intents.lifecycle = ?", tenant, string(intent.LifecycleShadow)).
		Where("intents.id = "+number("IntentID")+" AND intents.token = "+subject("Token")).
		Where("intents.published_version = "+number("Version")+" AND intents.epoch = "+number("Epoch")).
		Where("EXISTS (?)", planned)
	tx = tx.Where(number("PolicyGeneration")+" = ?", generation).Where("EXISTS (?)", current)
	return openReviewRounds(tx, tenant, now)
}

func openReviewRounds(tx *gorm.DB, tenant string, now time.Time) *gorm.DB {
	expires, reviewBy, at := "reviews::jsonb -> -1 ->> 'ExpiresAt'", "(reviews::jsonb -> -1 ->> 'ReviewBy')::timestamptz", "?"
	var clock any = now
	if !isPostgres(tx) {
		expires, reviewBy, at = "json_extract(reviews, '$[#-1].ExpiresAt')", "julianday(json_extract(reviews, '$[#-1].ReviewBy'))", "julianday(?)"
		clock = now.UTC().Format(time.RFC3339Nano)
	}
	return tx.Where("tenant_id = ? AND revoked_at IS NULL", tenant).
		Where("("+expires+") IS NULL").Where(reviewBy+" > "+at, clock).Order(reviewBy).Order("digest")
}

// IntentApprovalsWaiting lists the open reviews that wait for THIS person's vote. It votes on
// nothing: ApproveIntentActivation checks the subject, the round and the standing again.
func (api *Api) IntentApprovalsWaiting(ctx context.Context) (WaitingPromotions, error) {
	return api.waitingPromotions(ctx, false)
}

func (api *Api) waitingPromotions(ctx context.Context, outcomes bool) (WaitingPromotions, error) {
	var out WaitingPromotions
	tenant, err := tenantOf(ctx)
	if err != nil {
		return out, err
	}
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok || claims == nil || claims.Tenant != tenant || auth.IsAgentOrigin(claims) {
		return out, auth.ErrForbidden
	}
	if err := checkActor(claims.Username); err != nil {
		return out, err
	}
	err = api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{StatementTimeout: 2500 * time.Millisecond}, func(ctx context.Context, tx *gorm.DB) error {
		out = WaitingPromotions{}
		policy, err := api.currentActuationPolicy(tx, tenant)
		if err != nil || !policy.Enabled {
			return err
		}
		now, err := api.dbNow(tx)
		if err != nil {
			return err
		}
		if outcomes {
			return api.waitingOutcomes(ctx, tx, tenant, claims.Username, now, policy.Generation, &out)
		}
		var rows []promotionRow
		if err := openPromotions(tx, tenant, now, policy.Generation).Limit(promotionScanLimit + 1).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) > promotionScanLimit {
			rows, out.Limited = rows[:promotionScanLimit], true
		}
		type candidate struct {
			row      promotionRow
			evidence PromotionEvidence
			rounds   []promotionRound
		}
		var candidates []candidate
		var ids []uint
		for _, row := range rows {
			evidence, rounds, err := decodePromotion(row)
			if err != nil {
				return err
			}
			if independentReviewer(evidence.Subject, rounds, claims.Username) && evidence.Subject.PolicyGeneration == policy.Generation {
				candidates = append(candidates, candidate{row, evidence, rounds})
				ids = append(ids, evidence.Subject.IntentID)
			}
		}
		if len(candidates) == 0 {
			return nil
		}
		// What promotionStillCurrent asks of one review, read once for all of them.
		intents, err := rdb.FindByIds[Intent](tx.Where("tenant_id = ?", tenant), ids)
		if err != nil {
			return err
		}
		var runtimes []IntentRuntime
		if err := rdb.FindByKeys(tx.Select("intent_id", "last_plan_id").Where("tenant_id = ?", tenant), &runtimes, "intent_id", ids); err != nil {
			return err
		}
		published, planned := make(map[uint]*Intent, len(intents)), make(map[uint]IntentRuntime, len(runtimes))
		for _, in := range intents {
			published[in.ID] = in
		}
		for _, rt := range runtimes {
			planned[uint(rt.IntentId)] = rt
		}
		for _, c := range candidates {
			subject := c.evidence.Subject
			in := published[subject.IntentID]
			current := in != nil && subjectPublished(subject, in) && subjectPlanned(subject, planned[subject.IntentID])
			if receipt := promotionReceipt(c.row, c.evidence, c.rounds, now, current); receipt.State == string(approval.StateRequested) {
				out.Reviews = append(out.Reviews, receipt)
			}
		}
		slices.SortFunc(out.Reviews, func(a, b IntentPromotion) int { return a.ReviewBy.Compare(b.ReviewBy) })
		return nil
	})
	return out, err
}
