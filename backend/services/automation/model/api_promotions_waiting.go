// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// promotionScanLimit bounds the unrevoked review rows one list reads. A row is written only when a
// person opens a review, and a review collects votes for a day.
const promotionScanLimit = 1000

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

// IntentApprovalsWaiting lists the open reviews that wait for THIS person's vote. It votes on
// nothing: ApproveIntentActivation checks the subject, the round and the standing again.
func (api *Api) IntentApprovalsWaiting(ctx context.Context) (WaitingPromotions, error) {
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
	err = api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{StatementTimeout: 2500 * time.Millisecond}, func(_ context.Context, tx *gorm.DB) error {
		out = WaitingPromotions{}
		policy, err := api.currentActuationPolicy(tx, tenant)
		if err != nil || !policy.Enabled {
			return err
		}
		now, err := api.dbNow(tx)
		if err != nil {
			return err
		}
		// The evidence is large, so it is read only for the rounds still open.
		var rows []promotionRow
		if err := tx.Select("digest", "reviews").Where("tenant_id = ? AND revoked_at IS NULL", tenant).
			Order("digest").Limit(promotionScanLimit + 1).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) > promotionScanLimit {
			rows, out.Limited = rows[:promotionScanLimit], true
		}
		for _, row := range rows {
			var rounds []promotionRound
			if err := json.Unmarshal([]byte(row.Reviews), &rounds); err != nil || len(rounds) == 0 {
				return refuse(CodeStaleEvidence, "stored review history is invalid")
			}
			if last := rounds[len(rounds)-1]; last.ExpiresAt != nil || !now.Before(last.ReviewBy) {
				continue
			}
			full, evidence, rounds, err := loadPromotionRow(tx, tenant, row.Digest)
			if err != nil {
				return err
			}
			if !independentReviewer(evidence.Subject, rounds, claims.Username) {
				continue
			}
			current, err := api.promotionStillCurrent(tx, evidence.Subject)
			if err != nil {
				return err
			}
			if receipt := promotionReceipt(full, evidence, rounds, now, current); receipt.State == string(approval.StateRequested) {
				out.Reviews = append(out.Reviews, receipt)
			}
		}
		slices.SortFunc(out.Reviews, func(a, b IntentPromotion) int { return a.ReviewBy.Compare(b.ReviewBy) })
		return nil
	})
	return out, err
}
