// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

// PromotionStanding is the read-only user-management client for human review.
type PromotionStanding struct {
	q   Querier
	url string
}

func NewPromotionStanding(seam svcclient.Seam) *PromotionStanding {
	return NewPromotionStandingWith(seam.Client, seam.URL)
}

// NewPromotionStandingWith sends the standing query through the supplied transport.
func NewPromotionStandingWith(q Querier, url string) *PromotionStanding {
	return &PromotionStanding{q: q, url: url}
}

const reviewStandingQuery = `query IntentReviewStanding($sessions: [PrincipalSessionInput!]!) {
	intentReviewStanding(sessions: $sessions) { principal sid qualifies incarnation }
}`

func (c *PromotionStanding) CheckIntentReviewers(ctx context.Context, sessions []model.PromotionSession) ([]model.PromotionReviewer, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, core.ErrNoTenant
	}
	var answer struct {
		Standing []struct {
			model.PromotionSession
			Qualifies   bool   `json:"qualifies"`
			Incarnation string `json:"incarnation"`
		} `json:"intentReviewStanding"`
	}
	if err := c.q.Query(ctx, c.url, tenant, reviewStandingQuery, map[string]any{"sessions": sessions}, &answer); err != nil {
		return nil, err
	}
	pending := make(map[model.PromotionSession]bool, len(sessions))
	for _, s := range sessions {
		pending[s] = true
	}
	reviewers := make([]model.PromotionReviewer, 0, len(sessions))
	for _, row := range answer.Standing {
		if !row.Qualifies || !pending[row.PromotionSession] {
			return nil, errors.New("user-management did not confirm reviewer standing")
		}
		delete(pending, row.PromotionSession)
		reviewers = append(reviewers, model.PromotionReviewer{Principal: row.Principal, Incarnation: row.Incarnation})
	}
	if len(pending) != 0 {
		return nil, errors.New("user-management did not answer for every reviewer")
	}
	return reviewers, nil
}
