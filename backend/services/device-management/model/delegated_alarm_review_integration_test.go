// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/clause"
)

// DC_IT_PGHOST=127.0.0.1. Probe the actual locks from a different pool
// while the first replica is waiting for the final live verdict.
func TestDelegatedAlarmReviewPostgres(t *testing.T) {
	r, proposer := newDelegatedAlarmPGRig(t)
	grant := &r.api.DelegatedAlarmAuthority.(*delegatedAlarmAuthorityStub).grant
	grant.ProposerProof = submissionProof
	grant.Review.Authorities = []string{string(auth.AlarmDelegatedAckReview)}
	ctx := auth.WithClaims(r.operator, &auth.Claims{
		Tenant: r.tenant, TokenType: auth.TokenTypeAccess, Username: "reviewer", SessionID: "review-login",
		ScopeAnchors: []string{"customer:acme"},
		Authorities:  []string{string(auth.AlarmDelegatedAckReview), string(auth.AlarmRead)},
	})
	at := time.Now().UTC().Truncate(time.Microsecond)
	r.raiseWithToken(t, "acme-pump", "hot", "hot", at)
	r.raiseWithToken(t, "acme-pump", "low", "low", at)
	submit := func(id string) *DelegatedAlarmProposal {
		req := DelegatedAlarmACKRequest{Customer: "acme", AlarmTokens: []string{"low", "hot"}}
		preview, err := r.api.PreviewDelegatedAlarmACK(proposer, req)
		require.NoError(t, err)
		row, err := r.api.SubmitDelegatedAlarmACK(proposer, req, id, preview.Digest)
		require.NoError(t, err)
		return row
	}
	db := r.api.RDB.DB(r.operator)
	events := func() int64 {
		var count int64
		require.NoError(t, db.Model(&PendingAlarmEvent{}).Count(&count).Error)
		return count
	}
	stale := submit("first")
	r.resolve(t, "acme-pump", "hot", at.Add(time.Second))
	// A delayed raise from a different rule starts a new cycle at the old time.
	require.NoError(t, r.api.ApplyAlarmContributorEdge(core.WithTenant(context.Background(), r.tenant),
		r.devices["acme-pump"], "hot", "temp", "other-rule", AlarmEdgeRaised, string(AlarmSeverityMajor), nil, at, new(bool)))
	require.True(t, at.Equal(r.alarm(t, "hot").RaisedTime))
	before := events()
	other := NewApi(newPostgresRdbManager(t))
	other.DelegatedAlarmReviewAuthority = reviewAuthorityFunc(func(context.Context, *DelegatedAlarmProposal) error { return nil })
	_, err := other.ApproveDelegatedAlarmACK(ctx, "acme", stale.Token, stale.Digest)
	require.ErrorIs(t, err, errDelegatedAlarmDigest)
	require.False(t, r.alarm(t, "hot").Acknowledged)
	require.False(t, r.alarm(t, "low").Acknowledged)
	require.Equal(t, before, events())

	row := submit("second")
	probed := false
	r.api.DelegatedAlarmReviewAuthority = reviewAuthorityFunc(func(check context.Context, stored *DelegatedAlarmProposal) error {
		if _, final := check.Deadline(); !final {
			return nil
		}
		for _, probe := range []struct {
			model any
			token string
		}{
			{&DelegatedAlarmProposal{}, row.Token},
			{&Device{}, "acme-pump"},
			{&EntityRelationship{}, "acme-pump-to-acme"},
			{&EntityRelationshipType{}, AssignmentRelationshipType},
			{&Alarm{}, "low"},
		} {
			err := other.RDB.DB(r.operator).Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
				Where("token = ?", probe.token).Take(probe.model).Error
			var pg *pgconn.PgError
			require.ErrorAs(t, err, &pg)
			require.Equal(t, "55P03", pg.Code, "unlocked %T", probe.model)
		}
		probed = true
		return nil
	})
	_, err = r.api.ApproveDelegatedAlarmACK(ctx, "acme", row.Token, row.Digest)
	require.NoError(t, err)
	require.True(t, probed)
	require.Equal(t, before+2, events())
	require.True(t, r.alarm(t, "hot").Acknowledged)
	require.True(t, r.alarm(t, "low").Acknowledged)
	_, err = other.ApproveDelegatedAlarmACK(ctx, "acme", row.Token, row.Digest)
	require.ErrorIs(t, err, actiongate.ErrNotPending)
	require.Equal(t, before+2, events())
}
