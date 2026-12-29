// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/core"
	o "github.com/devicechain-io/dc-microservice/outcome"
	"gorm.io/gorm"
)

// OutcomeApprovalsWaiting runs only for the separate, nullable inbox selection.
func (api *Api) OutcomeApprovalsWaiting(ctx context.Context) (WaitingPromotions, error) {
	if !api.OutcomePreview {
		return WaitingPromotions{}, nil
	}
	if core.IsSystemContext(ctx) {
		return WaitingPromotions{}, ErrSeamUnserved
	}
	return api.waitingPromotions(ctx, true)
}

func (api *Api) waitingOutcomes(ctx context.Context, tx *gorm.DB, tenant, person string, now time.Time, out *WaitingPromotions) error {
	s, err := readTrialState(ctx, tx, tenant)
	if err != nil {
		return err
	}
	var rows []OutcomeApproval
	if err := openReviewRounds(tx, tenant, now).Limit(promotionScanLimit + 1).Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) > promotionScanLimit {
		rows, out.Limited = rows[:promotionScanLimit], true
	}
	// At most four current publications. Check each once, even if several
	// requests froze different windows on the same publication.
	current := make(map[string]o.Binding)
	for _, row := range rows {
		r, rounds, err := decodeOutcomeReview(row, tenant)
		if err != nil {
			return err
		}
		if !independentReviewer(outcomeSubject(r), rounds, person) || s.index(r.Token, r.Version) < 0 {
			continue
		}
		b, checked := current[r.Token]
		if !checked {
			b, _, err = api.outcomeBinding(tx, s, tenant, r.Token, r.Version, "", nil)
			if err != nil {
				if CodeOf(err) == "" {
					return err
				}
				// A retired, reset or temporarily stale trial cannot take votes.
				b = o.Binding{}
			}
			current[r.Token] = b
		}
		if b != r.Binding {
			continue
		}
		receipt := outcomeReceipt(row, r, rounds, now)
		if receipt.State == string(approval.StateRequested) {
			receipt.ReviewedEvidence = reviewedOutcome(r)
			out.Reviews = append(out.Reviews, receipt)
		}
	}
	return nil
}
