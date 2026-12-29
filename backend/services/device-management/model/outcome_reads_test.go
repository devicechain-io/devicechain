// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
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

func TestOutcomeDeliveryMissingStamp(t *testing.T) {
	e, rev, _ := pendingHandoff(t)
	e.api.DeviceDesiredPublisher = desiredPublishFunc(func(context.Context) DesiredPublishOutcome {
		return DesiredPublishUnknown
	})
	require.NoError(t, e.api.sendDesiredConfiguration(e.ctx, "dev", rev))
	require.NoError(t, e.api.StopOutcomeExecution(e.ctx, e.offer.ReviewDigest))
	require.Equal(t, new("UNKNOWN"), readHistory(t, e)[0].DeliveryStatus)
}

func TestOutcomeDeliveryHandoff(t *testing.T) {
	e, rev, _ := pendingHandoff(t)
	require.NoError(t, e.api.sendDesiredConfiguration(e.ctx, "dev", rev))
	require.NoError(t, e.api.StopOutcomeExecution(e.ctx, e.offer.ReviewDigest))
	require.Equal(t, new("HANDED"), readHistory(t, e)[0].DeliveryStatus)
	e.report(t, ConfigurationApplied)
	require.Equal(t, new("APPLIED"), readHistory(t, e)[0].DeliveryStatus)
}

func TestOutcomeDeliveryReport(t *testing.T) {
	e, _, _ := pendingHandoff(t)
	e.report(t, ConfigurationReceived)
	require.Equal(t, new("REPORTED"), readHistory(t, e)[0].DeliveryStatus)
}

func TestOutcomeDeliveryCarried(t *testing.T) {
	e, rev, _ := pendingHandoff(t)
	e.api.DeviceDesiredPublisher = nil
	setShared(t, e.api, e.ctx, "dev", "other", AttributeValueLong, "9")
	next := desiredOf(t, e.api, e.ctx, "dev")
	require.Greater(t, next.Revision, rev.Revision)
	require.Equal(t, rev.OutcomeSources, next.OutcomeSources)
	e.report(t, ConfigurationApplied)
	require.Equal(t, new("APPLIED"), readHistory(t, e)[0].DeliveryStatus)
	setShared(t, e.api, e.ctx, "dev", "k", AttributeValueLong, "22")
	e.report(t, ConfigurationReceived)
	require.Equal(t, new("APPLIED"), readHistory(t, e)[0].DeliveryStatus, "retained report")
}

func TestConfigurationChangeWithoutApprovedProfilesReadsOutcomesOnce(t *testing.T) {
	e, _, _ := pendingHandoff(t)
	e.api.DeviceDesiredPublisher = nil
	reads := outcomeReads(t, e.api.RDB.Database)
	e.api.OutcomeProfiles = nil
	setShared(t, e.api, e.ctx, "dev", "other", AttributeValueLong, "9")
	require.NotZero(t, *reads, "a source already carried is still checked")
	require.Len(t, desiredOf(t, e.api, e.ctx, "dev").OutcomeSources, 1)
	setShared(t, e.api, e.ctx, "dev", "k", AttributeValueLong, "22")
	require.Empty(t, desiredOf(t, e.api, e.ctx, "dev").OutcomeSources)
	*reads = 0
	setShared(t, e.api, e.ctx, "dev", "other", AttributeValueLong, "10")
	require.Equal(t, 1, *reads, "a new document looks once for an earlier post")
	setShared(t, e.api, e.ctx, "dev", "other", AttributeValueLong, "10")
	_, err := e.api.SyncDeviceConfiguration(e.ctx, "dev", 0)
	require.NoError(t, err)
	require.Equal(t, 1, *reads, "an unchanged document reads nothing")
}

func TestOutcomeDeliverySettlement(t *testing.T) {
	e, rev, _ := pendingHandoff(t)
	line := e.db.Model(&FleetOperationLine{}).Where("id = ?", rev.OutcomeSources[0].LineId)
	require.NoError(t, line.Update("settlement", ledger.SettlementSuperseded).Error)
	require.Equal(t, new("UNKNOWN"), readHistory(t, e)[0].DeliveryStatus)
	require.NoError(t, line.Update("settlement", ledger.SettlementConfirmed).Error)
	require.Equal(t, new("APPLIED"), readHistory(t, e)[0].DeliveryStatus)
}

func TestOutcomeDeliveryTenant(t *testing.T) {
	e, rev, _ := pendingHandoff(t)
	other := e.api.RDB.DB(core.WithTenant(e.ctx, "other"))
	require.NoError(t, other.Create(&DeviceConfigurationReport{DeviceId: rev.DeviceId, Revision: rev.Revision,
		Digest: rev.Digest, Status: string(ConfigurationApplied), Source: "REPORT"}).Error)
	require.Equal(t, new("UNKNOWN"), readHistory(t, e)[0].DeliveryStatus)
}

func TestOutcomeDeliveryPageQueries(t *testing.T) {
	e, _, _ := pendingHandoff(t)
	stmts := countQueries(t, e.api)
	require.Len(t, readHistory(t, e), 1)
	one := len(stmts.taken())
	review, err := outcome.ParseReview([]byte(e.offer.Review), e.offer.ReviewDigest)
	require.NoError(t, err)
	var post OutcomePost
	require.NoError(t, e.db.Take(&post).Error)
	for range 4 {
		review.Version++
		doc, digest, err := review.Freeze(review.Rule())
		require.NoError(t, err)
		post.PermitId++
		post.LineId++
		post.DecisionDigest = digest
		require.NoError(t, e.db.Create(&OutcomeOffer{Token: e.offer.Token, Version: review.Version,
			ExpiresAt: e.offer.ExpiresAt, Review: string(doc), ReviewDigest: digest, PermitId: &post.PermitId}).Error)
		require.NoError(t, e.db.Create(&post).Error)
	}
	stmts.reset()
	require.Len(t, readHistory(t, e), 5)
	require.Len(t, stmts.taken(), one)
}
