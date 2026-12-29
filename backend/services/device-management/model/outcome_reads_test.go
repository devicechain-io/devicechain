// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func readHistory(t *testing.T, e *outcomeRun) []OutcomeExecution {
	t.Helper()
	rows, _, err := e.api.OutcomeExecutions(e.ctx, nil, nil, rdb.KeysetPage{})
	require.NoError(t, err)
	return rows
}

func TestOutcomeHistoryTenant(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	other := core.WithTenant(e.ctx, "other")
	row := e.offer
	row.TenantId = "other"
	require.NoError(t, e.api.RDB.DB(other).Create(&row).Error)
	require.Len(t, readHistory(t, e), 1)
}

func TestOutcomeClosedHistory(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	require.NoError(t, e.pass())
	require.NoError(t, e.api.StopOutcomeExecution(e.ctx, e.offer.ReviewDigest))
	rows := readHistory(t, e)
	require.Len(t, rows, 1)
	require.Equal(t, "CLOSED", rows[0].State)
	require.Equal(t, IntentExecutionUserStop, *rows[0].StopCode)
	require.Equal(t, e.firstStep(t).Token, *rows[0].LastBulkChange)
	require.True(t, rows[0].PendingDelivery)
}

func TestOutcomeExpiredOffer(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	require.NoError(t, e.db.Model(&OutcomeOffer{}).Where("review_digest = ?", e.offer.ReviewDigest).
		Updates(map[string]any{"permit_id": nil, "lease_until": nil, "started_at": nil}).Error)
	require.Equal(t, "OFFERED", readHistory(t, e)[0].State)
	e.now = e.offer.ExpiresAt
	require.Equal(t, "EXPIRED", readHistory(t, e)[0].State)
}

func TestOutcomeWithdrawalUsesTimestamp(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	require.NoError(t, e.db.Model(&OutcomeOffer{}).Where("review_digest = ?", e.offer.ReviewDigest).Update("token", "withdrawn").Error)
	require.Len(t, readHistory(t, e), 1)
	require.NoError(t, e.db.Create(&OutcomeOffer{Token: "withdrawn", ReviewDigest: "early", RevokedAt: &e.now}).Error)
	require.Len(t, readHistory(t, e), 1)
}

// The original and a second review have identical creation times.
func TestOutcomePageBoundary(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	review, err := outcome.ParseReview([]byte(e.offer.Review), e.offer.ReviewDigest)
	require.NoError(t, err)
	review.Version++
	doc, digest, err := review.Freeze(review.Rule())
	require.NoError(t, err)
	require.NoError(t, e.db.Create(&OutcomeOffer{Token: e.offer.Token, Version: review.Version,
		CreatedAt: e.offer.CreatedAt, ExpiresAt: e.offer.ExpiresAt, Review: string(doc), ReviewDigest: digest}).Error)
	page := rdb.KeysetPage{PageSize: 1}
	a, next, err := e.api.OutcomeExecutions(e.ctx, nil, nil, page)
	require.NoError(t, err)
	require.NotNil(t, next)
	page.After = *next
	b, end, err := e.api.OutcomeExecutions(e.ctx, nil, nil, page)
	require.NoError(t, err)
	require.Nil(t, end)
	require.Len(t, a, 1)
	require.Len(t, b, 1)
	require.ElementsMatch(t, []string{digest, e.offer.ReviewDigest}, []string{a[0].ReviewDigest, b[0].ReviewDigest})
}
